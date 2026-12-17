package daemon

import (
	"context"
	"strconv"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

type streamBenchDriver struct {
	*drivertest.Fake
	binding driver.Binding
}

func (d *streamBenchDriver) Open(ctx context.Context, req driver.OpenRequest) (driver.Binding, error) {
	w, err := d.Fake.Open(ctx, req)
	d.binding = w
	return w, err
}

func BenchmarkRouteStream10000(b *testing.B) {
	for _, name := range []string{"DisplayUpdate", "Replay256", "MessageUpdated"} {
		b.Run(name, func(b *testing.B) {
			d := &streamBenchDriver{Fake: drivertest.New(drivertest.Config{Kind: "codex", Namespace: "test"})}
			reg, err := driver.NewRegistry(driver.Instance{ID: "cx", Kind: "codex", Driver: d, Health: driver.Ready})
			if err != nil {
				b.Fatal(err)
			}
			h := newHandle(&Server{ctx: b.Context(), backends: reg}, "", b.TempDir())
			w, err := h.routes.controller.Open(b.Context(), reg, "cx", driver.OpenRequest{Epoch: 1, CWD: h.state.Cwd})
			if err != nil {
				b.Fatal(err)
			}
			b.Cleanup(func() {
				close(h.done)
				_ = w.Close()
				h.ops.Wait()
			})
			h.routes.writer, h.routes.epoch = w, 1
			h.routes.turns = map[string][]catalog.Operation{"turn": {{ID: "op"}}}
			h.routes.stableN = 10000
			for i := range h.routes.stableN {
				h.state.Items = append(h.state.Items, session.Item{ID: strconv.Itoa(i), Role: "assistant", Text: "history", MessageIndex: i + 1})
			}
			n := 1
			if name == "Replay256" {
				n = 256
			}
			if name == "MessageUpdated" {
				h.watchRoute(w)
				(<-h.jobs)() // IdentityReady
			}
			s := &h.routes.stream
			s.source, s.turn = w.Source(), "turn"
			for i := range n {
				id := "live" + strconv.Itoa(i)
				h.state.Items = append(h.state.Items, session.Item{ID: id, Role: "assistant"})
				s.rows = append(s.rows, driver.Event{Source: w.Source(), Kind: driver.MessageUpdated, TurnID: s.turn, ItemID: id, Display: &driver.DisplayUpdate{}})
			}
			h.publish()
			rev := h.snapshot.Revision
			ev := s.rows[0]
			if name == "MessageUpdated" {
				ev.Display = nil
			}
			b.ReportAllocs()
			for b.Loop() {
				ev.Text = []string{"preview", "preview!"}[(h.snapshot.Revision-rev)%2]
				switch name {
				case "DisplayUpdate":
					h.displayUpdate(w, ev)
				case "Replay256":
					for i := range s.rows {
						s.rows[i].Text = ev.Text
					}
					h.replayDisplay()
					h.publish()
				case "MessageUpdated":
					if err := d.Emit(d.binding, ev); err != nil {
						b.Fatal(err)
					}
					(<-h.jobs)()
				}
			}
			if int(h.snapshot.Revision-rev) != b.N || h.snapshot.Items[10000+n-1].Text != ev.Text {
				b.Fatal("missing publication")
			}
		})
	}
}
