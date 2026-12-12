//go:build linux

package daemon_test

import (
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/proto"
)

func TestMultiBackendCreateRecoveryBeforeDiscovery(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	agent, state := filepath.Join(root, "agent"), filepath.Join(root, "state")
	pending, other := filepath.Join(root, "pending"), filepath.Join(root, "unrelated")
	ns := filepath.Join(agent, "sessions")
	file := func(name, cwd string) string {
		t.Helper()
		dir := filepath.Join(ns, name)
		for _, p := range []string{dir, cwd} {
			if err := os.MkdirAll(p, 0700); err != nil {
				t.Fatal(err)
			}
		}
		path := filepath.Join(dir, name+".jsonl")
		if err := os.WriteFile(path, []byte(fmt.Sprintf("{\"type\":\"session\",\"id\":%q,\"cwd\":%q}\n{\"type\":\"message\",\"id\":\"u\",\"message\":{\"role\":\"user\",\"content\":\"fixture\"}}\n", name, cwd)), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	uncertain := file("unknown", pending)
	otherFile := file("independent", other)
	index, err := catalog.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	_, err = index.BeginCreate(t.Context(), catalog.Intent{OperationID: "unfinished", Instance: "pi", Kind: "pi", Namespace: ns, CWD: pending})
	if e := index.Close(); e != nil {
		t.Fatal(e)
	}
	if err != nil {
		t.Fatal(err)
	}
	bin, err := filepath.Abs("../../tests/fake_rpc.py")
	if err != nil {
		t.Fatal(err)
	}
	s, err := daemon.New(daemon.Config{Pi: bin, Token: "secret", AgentDir: agent, Cwd: root, StateDir: state, NoPlanUsage: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if e := s.Close(); e != nil {
			t.Error(e)
		}
	})
	srv := httptest.NewServer(s.LocalHandler())
	t.Cleanup(srv.Close)
	f := fixture{s: s, url: "ws" + strings.TrimPrefix(srv.URL, "http") + proto.WSPath}
	legacy, newClient := f.connect(t), f.connect(t)
	enableLogical(newClient)
	var list proto.SessionsListResult
	for {
		list = proto.SessionsListResult{}
		newClient.call(proto.MethodSessionsList, nil, &list)
		if len(list.Discovery) == 1 && list.Discovery[0].Complete {
			break
		}
		for !hasEvent(newClient.events, proto.EventSessionsChanged) {
			newClient.read()
		}
		newClient.events = nil
	}
	if len(list.Sessions) != 1 || list.Sessions[0].File != otherFile {
		t.Fatalf("recovery promoted ambiguous candidate or blocked unrelated cwd: %+v", list)
	}
	legacy.fails(proto.CodeUnavailable, proto.MethodSessionsRename, proto.SessionsRenameParams{File: uncertain, Name: "must not write"})
	legacy.fails(proto.CodeUnavailable, proto.MethodSessionsDelete, proto.SessionsDeleteParams{File: uncertain, Force: true})
	legacy.fails(proto.CodeUnavailable, proto.MethodSessionOpen, proto.SessionOpenParams{File: uncertain})
	var live proto.SessionsLive
	newClient.call(proto.MethodSessionsLive, nil, &live)
	if len(live.Sessions) != 0 {
		t.Fatal("recovery started an execution session")
	}
}
