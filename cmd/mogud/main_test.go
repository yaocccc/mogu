//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/endpoint"
	"github.com/yaocccc/mogu/internal/proto"
)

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
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if e.Token == "" || e.AgentDir != filepath.Join(home, ".pi", "agent") || e.Socket != filepath.Join(state, proto.LocalSocketFile) {
		t.Fatalf("invalid discovery identity, missing token or socket")
	}
	for _, n := range []string{proto.TokenFile, proto.EndpointFile} {
		st, err := os.Stat(filepath.Join(state, n))
		if err != nil || st.Mode().Perm() != 0600 {
			t.Fatalf("unsafe %s permissions", n)
		}
	}
	token, err := loadToken(filepath.Join(state, proto.TokenFile))
	if err != nil || token != e.Token {
		t.Fatal("token not reused")
	}
	err = run(ctx, []string{"--listen", "127.0.0.1:0"}, io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), fmt.Sprint(e.PID)) {
		t.Fatalf("missing existing PID: %v", err)
	}
	resp, err := http.Get("http" + strings.TrimSuffix(strings.TrimPrefix(e.URL, "ws"), proto.WSPath) + proto.HealthPath)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var health struct {
		OK       bool
		Protocol int
	}
	if json.NewDecoder(resp.Body).Decode(&health) != nil || !health.OK || health.Protocol != proto.Version {
		t.Fatal("invalid health endpoint")
	}
	cancel()
	err = <-finished
	stopped = true
	if err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(state, proto.EndpointFile)); !os.IsNotExist(err) {
		t.Fatal("stale endpoint after exit")
	}
	if _, err = os.Lstat(e.Socket); !os.IsNotExist(err) {
		t.Fatal("private socket left after exit")
	}
	if strings.Contains(out.String(), token) {
		t.Fatal("daemon printed token")
	}
}
func TestPiArgumentBoundary(t *testing.T) {
	for _, arg := range []string{"--mode", "--session=x", "--resume", "--no-session", "--continue", "positional prompt"} {
		if _, err := PiArgs([]string{arg}, "Pi"); err == nil {
			t.Fatalf("accepted %q", arg)
		}
	}
	if _, err := PiArgs([]string{"--model", "test/model", "--no-extensions"}, "Pi"); err != nil {
		t.Fatal(err)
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
		if strings.Contains(all, sentinel) {
			t.Fatalf("%v leaked the token: %q", args, all)
		}
		if args[0] == "--help" && !strings.Contains(all, "-token") {
			t.Fatalf("usage not printed: %q", all)
		}
	}
}
