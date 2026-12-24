//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/endpoint"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/version"
)

func TestVersionWithoutHomeOrBackend(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv(proto.EnvStateDir, "")

	var out, stderr bytes.Buffer
	err := run(context.Background(), []string{"--version", "--backend-bin", "custom=" + filepath.Join(t.TempDir(), "absent")}, &out, &stderr)
	want := "mogud " + version.Build() + "\n"
	require.Thatf(t, err == nil && out.String() == want && stderr.Len() == 0, "version: stdout=%q, stderr=%q, err=%v; want stdout=%q", out.String(), stderr.String(), err, want)
}

// Idempotent resources can hide a second Close from the shutdown tests.
// Keep a single deferred owner for both startup errors and normal exit.
func TestRunClosesDaemonOnce(t *testing.T) {
	fs := token.NewFileSet()
	file, err := parser.ParseFile(fs, "main.go", nil, parser.SkipObjectResolution)
	require.NoError(t, err)
	var server string
	var calls []int
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "run" {
			continue
		}
		ast.PreorderStack(fn.Body, nil, func(n ast.Node, stack []ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			switch types.ExprString(call.Fun) {
			case "daemon.New":
				assign := stack[len(stack)-1].(*ast.AssignStmt)
				server = types.ExprString(assign.Lhs[0])
			case server + ".Close":
				calls = append(calls, fs.Position(call.Pos()).Line)
				if _, deferred := stack[1].(*ast.DeferStmt); !deferred {
					t.Errorf("daemon Close outside top-level defer at %s", fs.Position(call.Pos()))
				}
			}
			return true
		})
	}
	require.Thatf(t, len(calls) == 1, "want one daemon Close in run, got calls on lines %v", calls)
}

func TestForegroundDiscoveryAndSingleInstance(t *testing.T) {
	home := t.TempDir()
	state := filepath.Join(home, "state")
	t.Setenv("HOME", home)
	t.Setenv(proto.EnvStateDir, state)
	t.Setenv("CODEX_HOME", "")
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv(proto.EnvToken, "")
	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan error, 1)
	var out bytes.Buffer
	stopped := false
	t.Cleanup(func() {
		cancel()
		if !stopped {
			<-finished
		}
	})
	go func() { finished <- run(ctx, []string{"--listen", "127.0.0.1:0", "--cwd", home}, &out, io.Discard) }()
	var e proto.Endpoint
	deadline := time.Now().Add(3 * time.Second)
	for {
		var err error
		e, err = endpoint.Read(state)
		if err == nil {
			break
		}
		require.That(t, !time.Now().After(deadline), err)
		time.Sleep(5 * time.Millisecond)
	}
	require.Thatf(t, e.Token != "" && e.AgentDir == filepath.Join(home, ".pi", "agent") && e.Socket == filepath.Join(state, proto.LocalSocketFile), "invalid discovery identity, missing token or socket")
	for _, n := range []string{proto.TokenFile, proto.EndpointFile} {
		st, err := os.Stat(filepath.Join(state, n))
		require.Thatf(t, err == nil && st.Mode().Perm() == 0600, "unsafe %s permissions", n)
	}
	_, err := os.Lstat(filepath.Join(state, "AGENTS.md"))
	require.Thatf(t, os.IsNotExist(err), "expected no AGENTS.md after startup, got Lstat error: %v", err)
	token, err := loadToken(filepath.Join(state, proto.TokenFile))
	require.That(t, err == nil && token == e.Token, "token not reused")
	err = run(ctx, []string{"--listen", "127.0.0.1:0"}, io.Discard, io.Discard)
	require.Thatf(t, err != nil && strings.Contains(err.Error(), fmt.Sprint(e.PID)), "missing existing PID: %v", err)
	resp, err := http.Get("http" + strings.TrimSuffix(strings.TrimPrefix(e.URL, "ws"), proto.WSPath) + proto.HealthPath)
	require.NoError(t, err)
	defer resp.Body.Close()
	var health struct {
		OK       bool
		Protocol int
	}
	require.That(t, json.NewDecoder(resp.Body).Decode(&health) == nil && health.OK && health.Protocol == proto.Version, "invalid health endpoint")
	cancel()
	err = <-finished
	stopped = true
	require.NoError(t, err)
	_, err = os.Stat(filepath.Join(state, proto.EndpointFile))
	require.That(t, os.IsNotExist(err), "stale endpoint after exit")
	_, err = os.Lstat(e.Socket)
	require.That(t, os.IsNotExist(err), "private socket left after exit")
	require.That(t, !strings.Contains(out.String(), token), "daemon printed token")
}

func TestRejectLegacyAndMalformedOptions(t *testing.T) {
	for _, args := range [][]string{
		{"--reset-index=false"}, {"--pi", "old"}, {"--agent-dir", "/old"}, {"--"}, {"--", "--no-extensions"},
		{"--backend-bin", "no-id"}, {"--backend-root", "=/root"}, {"--backend-arg", "p="},
	} {
		err := run(t.Context(), append([]string{"--version"}, args...), io.Discard, io.Discard)
		require.Thatf(t, err != nil, "accepted %v", args)
	}
}

func TestPiArgumentBoundary(t *testing.T) {
	state := daemonHome(t)
	writeConfigFile(t, state, `{"backends":[{"id":"custom","driver":"pi","enabled":true}]}`)
	ctx, cancel := context.WithCancel(t.Context())
	cancel() // An accidental successful startup must still shut down.
	for _, arg := range []string{"--mode", "--session=x", "--resume", "--no-session", "--continue", "positional prompt"} {
		err := run(ctx, []string{"--listen", "127.0.0.1:0", "--no-plan-usage", "--backend-arg", "custom=" + arg}, io.Discard, io.Discard)
		require.Thatf(t, err != nil && strings.Contains(err.Error(), "startup option"), "native validation for %q: %v", arg, err)
	}
}

// Usage output prints flag defaults; an environment secret must never be one.
func TestUsageNeverPrintsEnvironmentToken(t *testing.T) {
	const sentinel = "SENTINEL-mogu-token-7f3a"
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv(proto.EnvStateDir, filepath.Join(home, "state"))
	t.Setenv(proto.EnvToken, sentinel)
	for _, args := range [][]string{{"--help"}, {"-h"}, {"--no-such-flag"}, {"--listen"}, {"positional"}} {
		var out, errOut bytes.Buffer
		err := run(t.Context(), args, &out, &errOut)
		all := out.String() + errOut.String()
		if err != nil {
			all += err.Error()
		}
		require.Thatf(t, !strings.Contains(all, sentinel), "%v leaked the token: %q", args, all)
		require.Thatf(t, args[0] != "--help" || strings.Contains(all, "-token"), "usage not printed: %q", all)
	}
}

func TestLoadTokenAtomicAndValidation(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0o700))
	path := filepath.Join(dir, proto.TokenFile)

	tok, err := loadToken(path)
	require.NoError(t, err)
	require.That(t, tok != "", "empty generated token")
	st, err := os.Lstat(path)
	require.Thatf(t, err == nil && st.Mode().IsRegular() && st.Mode().Perm() == 0o600, "token stat: %v %v", st, err)
	entries, err := os.ReadDir(dir)
	require.Thatf(t, err == nil && len(entries) == 1 && entries[0].Name() == proto.TokenFile, "leftover temp files: %v %v", entries, err)

	again, err := loadToken(path)
	require.That(t, err == nil && again == tok, "token changed on reload", err)

	// Unsafe permissions rejected.
	require.NoError(t, os.Chmod(path, 0o644))
	_, err = loadToken(path)
	require.That(t, err != nil && !strings.Contains(err.Error(), tok), "permissive token accepted", err)

	// Oversized token file rejected.
	require.NoError(t, os.Chmod(path, 0o600))
	require.NoError(t, os.WriteFile(path, bytes.Repeat([]byte("a"), 4097), 0o600))
	_, err = loadToken(path)
	require.That(t, err != nil, "oversized token accepted")

	// Empty token file rejected.
	require.NoError(t, os.WriteFile(path, nil, 0o600))
	_, err = loadToken(path)
	require.That(t, err != nil, "empty token accepted")

	// Symlink rejected.
	target := filepath.Join(t.TempDir(), "real-token")
	require.NoError(t, os.WriteFile(target, []byte("secret\n"), 0o600))
	require.NoError(t, os.Remove(path))
	require.NoError(t, os.Symlink(target, path))
	_, err = loadToken(path)
	require.That(t, err != nil && !strings.Contains(err.Error(), "secret"), "symlink token accepted", err)
}

func TestListenConflictFailsBeforeDaemonInit(t *testing.T) {
	state := daemonHome(t)
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer busy.Close()

	err = run(t.Context(), []string{"--listen", busy.Addr().String()}, io.Discard, io.Discard)
	require.That(t, err != nil, "expected listen failure")
	_, err = os.Lstat(filepath.Join(state, "sessions"))
	require.Thatf(t, os.IsNotExist(err), "daemon subsystems started despite listen conflict: %v", err)
	_, err = os.Lstat(filepath.Join(state, proto.TokenFile))
	require.Thatf(t, os.IsNotExist(err), "token created despite listen conflict: %v", err)
}

func TestPairArgScanningRespectsFlagValues(t *testing.T) {
	// Flag values equal to --pair or -- must not trigger pair mode or unexpected --.
	for _, args := range [][]string{
		{"--cwd", "--pair", "--version"},
		{"--token", "--pair", "--version"},
		{"--state-dir", "--pair", "--version"},
		{"--token", "--", "--version"},
	} {
		var out, stderr bytes.Buffer
		err := run(t.Context(), args, &out, &stderr)
		require.Thatf(t, err == nil && strings.HasPrefix(out.String(), "mogud "), "%v: stdout=%q stderr=%q err=%v", args, out.String(), stderr.String(), err)
	}
	// Positional argument before --pair stops flag scanning.
	var stderr bytes.Buffer
	err := run(t.Context(), []string{"positional", "--pair"}, io.Discard, &stderr)
	require.Thatf(t, err != nil && strings.Contains(err.Error(), "unexpected positional"), "positional --pair: %v stderr=%q", err, stderr.String())

	// --pair after a value-taking flag still dispatches to pair wait mode.
	for _, args := range [][]string{
		{"--state-dir", "/tmp/dir", "--pair", "--help"},
		{"--public-url", "wss://mogu.example/ws", "--pair", "--help"},
	} {
		stderr.Reset()
		err := run(t.Context(), args, io.Discard, &stderr)
		require.Thatf(t, err == nil && strings.HasPrefix(stderr.String(), pairWaitUsage), "%v: err=%v stderr=%q", args, err, stderr.String())
	}
}
