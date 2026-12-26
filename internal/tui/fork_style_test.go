package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
)

// styledBubble returns the screen row of a user bubble's title and the
// screen column where the bubble (including painted padding) starts.
func styledBubble(t *testing.T, m *Model, tb *tab, id string) (x, y int) {
	t.Helper()
	screen(m)
	for _, b := range tb.doc.Blocks {
		if b.ID != id {
			continue
		}
		raw := tb.doc.Line(b.Start)
		x = m.lay.mainX + len(raw) - len(strings.TrimLeft(raw, " "))
		return x, b.Start - tb.offset + m.lay.bodyTop
	}
	t.Fatalf("no block %q", id)
	return 0, 0
}

func TestForkButtonStyle2Placement(t *testing.T) {
	t.Parallel()
	label := "[Fork from here]"
	for _, tc := range []struct {
		name  string
		width int
		long  bool
	}{{"wide short", 160, false}, {"narrow short", 70, false}, {"narrow long", 70, true}} {
		t.Run(tc.name, func(t *testing.T) {
			m, d, tb := forkFixture(t, i18n.English)
			m.update(tea.WindowSizeMsg{Width: tc.width, Height: 40})
			m.setMessageStyle(config.MessageStyle2)
			if tc.long {
				tb.snapshot.Items[0].Text = "┌" + strings.Repeat("x", 300) // body glyphs are not frame corners
				tb.dirty = true
			}
			tb.offset, tb.follow = 0, false
			bx, y := styledBubble(t, m, tb, "u1/0")
			m.update(tea.MouseMotionMsg{X: bx + 2, Y: y + 1})
			id, rect, ok := m.forkTarget(bx+2, y+1)
			require.Thatf(t, ok && id == "u1/0" && rect.y == y && rect.w == ansi.StringWidth(label), "target %q %+v %v", id, rect, ok)
			row := strings.Split(screen(m), "\n")[y]
			if got := ansi.Cut(row, rect.x, rect.x+rect.w); got != label {
				t.Fatalf("drawn %q at %d in %q", got, rect.x, ansi.Strip(row))
			}
			if tc.long != (rect.x+rect.w >= bx) {
				t.Fatalf("long=%v but button %+v vs bubble at %d\n%s", tc.long, rect, bx, ansi.Strip(screen(m)))
			}
			if rect.x+rect.w < bx {
				// Outside: at least one unpainted cell before the bubble.
				if rect.x < m.lay.mainX {
					t.Fatalf("button %+v left of the pane %d", rect, m.lay.mainX)
				}
			} else {
				// Inside the title row: after the title, before the edge.
				plain := ansi.Strip(row)
				title := strings.Index(plain, "You")
				end := ansi.StringWidth(plain[:title]) + 3
				right := bx + ansi.StringWidth(ansi.Strip(tb.doc.Line(y-m.lay.bodyTop+tb.offset))) - (bx - m.lay.mainX)
				require.Thatf(t, tc.long && rect.x > end && rect.x+rect.w < right, "button %+v covers the title (%d) or edge (%d): %q", rect, end, right, plain)
			}
			if tc.long {
				// Over the painted title row the label keeps the bubble background.
				rows := tb.doc.Range(tb.offset, min(tb.doc.LineCount(), tb.offset+m.lay.bodyHeight))
				m.overlayFork(rows)
				raw := rows[y-m.lay.bodyTop]
				at := strings.Index(raw, label)
				require.Thatf(t, at >= 0, "label not drawn: %q", raw)
				before := raw[:at]
				bg := strings.LastIndex(before, "\x1b[48;")
				require.Thatf(t, bg >= 0 && bg >= strings.LastIndex(before, "\x1b[49m") && bg >= strings.LastIndex(before, "\x1b[m"), "label lost the bubble background: %q", raw)
			}
			cmd := m.update(tea.MouseClickMsg{X: rect.x, Y: rect.y, Button: tea.MouseLeft})
			require.That(t, tb.forking, "click did not fork")
			d.on(proto.MethodSessionFork, func(proto.Frame) (any, *proto.Error) {
				return proto.SessionForked{File: "/sessions/f.jsonl", NativeID: "nf", Name: "f", Cwd: "/project", ParentFile: "/sessions/a.jsonl", Turn: 1}, nil
			})
			drain(t, m, cmd)
			var p proto.SessionForkParams
			expect(t, d, proto.MethodSessionFork, &p)
			require.That(t, p.Entry == "u1/0", p)
		})
	}
}
