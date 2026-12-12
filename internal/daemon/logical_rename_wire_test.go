//go:build linux

package daemon_test

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
)

func TestMultiBackendColdPiRenameWire(t *testing.T) {
	root := t.TempDir()
	agent := filepath.Join(root, "agent")
	t.Setenv("HOME", root)
	t.Setenv("PI_CODING_AGENT_DIR", agent)
	t.Setenv("MOGU_TEST_DIR", root)
	file := filepath.Join(agent, "sessions", "proj", "original.jsonl")
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	raw := []byte(fmt.Sprintf("{\"type\":\"session\",\"version\":3,\"id\":\"native\",\"cwd\":%q}\n", root))
	raw = append(raw, []byte(`{"type":"message","id":"u1","parentId":null,"message":{"role":"user","content":"seed"}}`+"\n")...)
	if err := os.WriteFile(file, raw, 0600); err != nil {
		t.Fatal(err)
	}
	bin, err := filepath.Abs("../../tests/fake_rpc.py")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "wire.jsonl"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	cfg := daemon.Config{Token: "secret", Cwd: root, AgentDir: agent, StateDir: filepath.Join(root, "state"), Pi: bin, NoPlanUsage: true}
	f, stop := recoveryDaemon(t, cfg)
	w := recoveryPeer(t, f)
	list := func(id string) proto.SessionSummary {
		t.Helper()
		until := time.Now().Add(4 * time.Second)
		for time.Now().Before(until) {
			var r proto.SessionsListResult
			w.call(proto.MethodSessionsList, proto.SessionsListParams{Cwd: root}, &r)
			for _, s := range r.Sessions {
				if s.File == file && (id == "" || s.LogicalID == id) {
					return s
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("missing indexed fixture")
		return proto.SessionSummary{}
	}
	id := list("").LogicalID
	const name = "Renamed fork"
	w.call(proto.MethodSessionsRename, proto.SessionsRenameParams{LogicalID: id, Name: " Renamed\nfork "}, nil)
	for i := 0; i < 2; i++ {
		if i != 0 {
			stop()
			f, stop = recoveryDaemon(t, cfg)
			w = recoveryPeer(t, f)
		}
		if got := list(id); got.Name != name || got.Session != "" {
			t.Fatalf("list before opening: %+v", got)
		}
		var opened proto.SessionOpened
		w.call(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: id}, &opened)
		if opened.Session.Name != name || opened.Session.Phase != proto.PhaseCold || opened.Session.NativeID != "native" {
			t.Fatal(opened)
		}
	}
	stop()
	f, _ = recoveryDaemon(t, cfg)
	w = recoveryPeer(t, f)
	if list(id).Name != name {
		t.Fatal("name changed on discovery")
	}
	// No actor retains an open-file identity after restart.
	// The replacement has the same path, CWD, native header ID and bytes.
	// It is not the selected native resource, even before discovery runs.
	before, err := os.ReadFile(file)
	if err != nil || bytes.Count(before, []byte(`"type":"session_info"`)) != 1 {
		t.Fatalf("native rename record: %q, %v", before, err)
	}
	if err := os.Rename(file, file+".away"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, before, 0600); err != nil {
		t.Fatal(err)
	}
	w.fails(proto.CodeUnavailable, proto.MethodSessionsRename, proto.SessionsRenameParams{LogicalID: id, Name: "wrong owner"})
	after, err := os.ReadFile(file)
	if err != nil || !bytes.Equal(after, before) || list(id).Name != name || starts(t, root) != 0 {
		t.Fatal("stale selection mutated history, catalog, or started a writer", err)
	}
}
