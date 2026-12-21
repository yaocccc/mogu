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
	err = run(ctx, []string{"--reset-index"}, io.Discard, io.Discard)
	require.Thatf(t, err != nil && strings.Contains(err.Error(), fmt.Sprint(e.PID)), "reset did not respect daemon lock: %v", err)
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
		{"--pi", "old"}, {"--agent-dir", "/old"}, {"--"}, {"--", "--no-extensions"},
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
