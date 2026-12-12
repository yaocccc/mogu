package tui

import (
	"encoding/json"
	"os"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

func TestMultiBackendTUIClientTrace(t *testing.T) {
	b, err := os.ReadFile("../../tests/multi-backend/trace/mixed.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, loss := range []bool{false, true} {
		name := "continuous"
		if loss {
			name = "one_missing_patch"
		}
		t.Run(name, func(t *testing.T) {
			var tr struct {
				Initial, Final proto.Snapshot
				Patches        []proto.Patch
			}
			if err := json.Unmarshal(b, &tr); err != nil {
				t.Fatal(err)
			}
			m, d := modelFixture(t)
			m.routes, m.logical = true, true
			tb := m.cur
			tb.session = tr.Initial.Meta.Session
			d.on(proto.MethodSessionSubscribe, func(proto.Frame) (any, *proto.Error) { return tr.Initial, nil })
			drain(t, m, m.subscribe(tb))
			expect(t, d, proto.MethodSessionSubscribe, nil)
			draft := "keep [image1]"
			tb.editor.SetValue(draft)
			images := []view.Image{{MimeType: "image/png", Data: "AQID"}}
			tb.images = slices.Clone(images)
			_ = screen(m)
			if tb.doc.LineCount() <= m.lay.bodyHeight {
				t.Fatalf("fixture does not scroll: %d lines", tb.doc.LineCount())
			}
			drain(t, m, m.scrollTranscript(-8))
			_ = screen(m)
			first := tb.snapshot.Items[0].ID
			anchor := func() int {
				t.Helper()
				for _, v := range tb.doc.Blocks {
					if v.ID == first {
						if v.End <= tb.offset || v.Start >= tb.offset+m.lay.bodyHeight {
							t.Fatal("reading anchor is outside viewport")
						}
						return v.Start - tb.offset
					}
				}
				t.Fatal("missing anchor")
				return 0
			}
			before := anchor()
			offset := tb.offset
			if tb.follow || offset == 0 {
				t.Fatalf("not reading above bottom: offset=%d", offset)
			}
			gap := len(tr.Patches) / 2
			var repairs atomic.Int32
			d.on(proto.MethodSessionSubscribe, func(proto.Frame) (any, *proto.Error) {
				repairs.Add(1)
				return tr.Final, nil
			})
			for i, p := range tr.Patches {
				if loss && i == gap {
					continue
				}
				cmd := event(m, proto.EventSessionPatch, p)
				if loss && i > gap {
					if cmd == nil || i != gap+1 {
						t.Fatal("missing or late gap recovery")
					}
					// Deliver the remaining events before the subscription reply.
					for _, late := range tr.Patches[i+1:] {
						if event(m, proto.EventSessionPatch, late) != nil {
							t.Fatal("extra resubscribe while pending")
						}
					}
					drain(t, m, cmd)
					expect(t, d, proto.MethodSessionSubscribe, nil)
					break
				}
				drain(t, m, cmd)
				_ = screen(m)
			}
			// A stale response and an unscoped editor event from the old writer are not allowed to modify this tab.
			m.receive(client.Message{Frame: proto.Frame{Result: raw(proto.CommandsResult{Commands: []proto.Command{{Name: "expired"}}})}, Tag: request{method: proto.MethodSessionCommands, tab: tb.id, session: tb.session, epoch: tr.Initial.Meta.BindingEpoch}})
			event(m, proto.EventSessionEditor, proto.EditorText{Session: tb.session, Text: "expired draft"})
			_ = screen(m)
			var wantRepairs int32
			if loss {
				wantRepairs = 1
			}
			if repairs.Load() != wantRepairs || tb != m.cur || tb.logicalID != tr.Final.Meta.LogicalID || tb.editor.Value() != draft || !slices.Equal(tb.images, images) || tb.follow || tb.offset != offset || anchor() != before || slices.ContainsFunc(tb.commands, func(c proto.Command) bool { return c.Name == "expired" }) {
				t.Fatalf("lost client state: resync=%d offset=%d/%d row=%d/%d", repairs.Load(), tb.offset, offset, anchor(), before)
			}
			if string(raw(tb.snapshot)) != string(raw(tr.Final)) {
				t.Fatal("TUI differs from the independent wire snapshot")
			}
		})
	}
}
