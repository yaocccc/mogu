//go:build linux

package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pirpc"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/proto"
)

// Drive the actor mailbox by hand until both native results are available.
// A fast process exit must not make either order probabilistic.
func TestPiCloseCompletionOrderR5(t *testing.T) {
	for _, order := range []string{"probe-first", "force-first"} {
		t.Run(order, func(t *testing.T) {
			root := t.TempDir()
			agent := filepath.Join(root, "agent")
			t.Setenv("HOME", root)
			t.Setenv("MOGU_TEST_DIR", root)
			t.Setenv("MOGU_STATE_DIR", filepath.Join(root, "state"))
			bin, err := filepath.Abs("../../tests/fake_rpc.py")
			if err != nil {
				t.Fatal(err)
			}
			s, err := New(Config{Token: "test", Cwd: root, AgentDir: agent, Pi: bin})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			file := filepath.Join(agent, "sessions", "project", "watched.jsonl")
			if err = os.MkdirAll(filepath.Dir(file), 0700); err != nil {
				t.Fatal(err)
			}
			h := newHandle(s, file, root)
			h.client, h.selected, err = pirpc.Start(bin, root, agent, file, "", nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer h.client.Close()
			h.phase, h.routes.epoch = proto.PhaseLive, 1
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			p := &peer{s: s, ctx: ctx, cancel: cancel, out: make(chan outgoing, 128)}
			h.subs[p] = nil
			request := func(id uint64, method string, v any) {
				h.request(p, proto.Frame{ID: id, Method: method, Params: marshal(v)})
			}
			callback := func() func() {
				t.Helper()
				select {
				case f := <-h.jobs:
					return f
				case <-ctx.Done():
					t.Fatal("no close callback", ctx.Err())
					return nil
				}
			}
			reply := func(id uint64, reason string) {
				t.Helper()
				for {
					select {
					case msg := <-p.out:
						var f proto.Frame
						if err := json.Unmarshal(msg.data, &f); err != nil {
							t.Fatal(err)
						}
						if f.Event != "" {
							continue
						}
						if f.ID != id || (f.Error == nil) != (reason == "") || f.Error != nil && f.Error.Reason != reason {
							t.Fatalf("request %d: %+v", id, f)
						}
						return
					case <-ctx.Done():
						t.Fatal("no reply", id, ctx.Err())
					}
				}
			}
			request(1, proto.MethodSessionClose, proto.SessionCloseParams{Session: h.id})
			probe := callback()
			request(2, proto.MethodSessionClose, proto.SessionCloseParams{Session: h.id, Force: true})
			force := callback()
			if order == "probe-first" {
				probe()
				reply(1, "stale_binding")
				force()
				reply(2, "")
			} else {
				force()
				reply(2, "")
				probe()
				reply(1, "stale_binding")
			}
			if h.retired || h.phase != proto.PhaseCold || h.client != nil {
				t.Fatal("watched session not cold", h.phase)
			}
			// Resume normal actor scheduling. A prompt must open a fresh process
			// on this very handle, not bypass the barrier via another session.
			s.wg.Add(1)
			go h.loop()
			h.post(func() { request(3, proto.MethodSessionPrompt, proto.PromptParams{Session: h.id, Text: "r5-reopened"}) })
			reply(3, "")
			body, err := os.ReadFile(file)
			if err != nil || !bytes.Contains(body, []byte("r5-reopened")) {
				t.Fatal("missing reopened input", err)
			}
		})
	}
}

func TestCloseRespectsControllerAndNativeMutationR5(t *testing.T) {
	w := new(execution.Session)
	h := &handle{}
	check := func(want string) {
		t.Helper()
		for _, force := range []bool{false, true} {
			err := h.stopFrameTarget(proto.Frame{Method: proto.MethodSessionClose, Params: marshal(proto.SessionCloseParams{Force: force})})
			if (err == nil) != (want == "") || err != nil && wireErr(err).Reason != want {
				t.Fatal(force, err)
			}
		}
	}
	h.routes.writer, h.routes.closing = w, w // ordinary ConfirmIdle in flight
	check("binding_closing")
	h.routes.releasing = w // releaseClosedRoute owns Close
	check("binding_closing")
	h.routes.legacySetting = true // logical rename/delete retains admission until commit
	h.routes.transition.Store(true)
	h.routes.writer, h.routes.closing, h.routes.releasing = nil, nil, nil
	check("binding_closing")
	h.routes.transition.Store(false)
	h.routes.legacySetting = false
	check("")
}
