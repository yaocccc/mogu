package agy

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

func checkProjection(t *testing.T, p *turnProjector, f *driver.LiveFrame, prompt string) {
	t.Helper()
	maxItems := p.limits.items()
	maxTurn := p.limits.turnBytes()
	maxTool := p.limits.toolBytes()
	maxItem := p.limits.itemBytes()
	maxArgs := p.limits.argsBytes()
	if f == nil || len(f.Items) < 2 || len(f.Items) > maxItems || len(f.Items) != len(p.items) {
		t.Fatalf("missing or unbounded frame (projector rows=%d)", len(p.items))
	}
	if f.MessageCount != 2 || f.PromptDigest != sha256.Sum256([]byte(prompt)) || f.Items[0].Role != "user" || f.Items[0].Text != prompt || f.Items[0].MessageIndex != 1 {
		t.Fatal("prompt or shared output ordinal changed")
	}
	seen := map[string]bool{}
	total, tools, lastMsg := 0, 0, -1
	for i, it := range f.Items {
		if seen[it.ID] || it.ID == "" || (i > 0 && it.MessageIndex != 2) {
			t.Fatalf("bad ID or ordinal at row %d: %q / %d", i, it.ID, it.MessageIndex)
		}
		seen[it.ID] = true
		if it.Role == "tool" {
			tools++
			if p.toolIdx[it.ToolID] != i || len(it.Text) > maxTool || len(it.Arguments) > maxArgs {
				t.Fatalf("bad tool index or payload size at row %d", i)
			}
		} else if it.Role == "assistant" {
			lastMsg = i
		}
		for _, s := range []string{it.Text, it.Thinking} {
			if len(s) > maxItem || !utf8.ValidString(s) || strings.ContainsAny(s, "\x1b\x00\u202e") {
				t.Fatalf("invalid live text at row %d (%d bytes)", i, len(s))
			}
		}
		total += len(it.Text) + len(it.Thinking) + len(it.Arguments)
	}
	if len(p.toolIdx) != tools || p.msgIdx != lastMsg || total != p.totalBytes || total > maxTurn {
		t.Fatalf("indexes or budget drift: tools=%d/%d assistant=%d/%d bytes=%d/%d", len(p.toolIdx), tools, p.msgIdx, lastMsg, p.totalBytes, total)
	}
}

func TestTurnProjectorRollsPastFullTools(t *testing.T) {
	t.Parallel()
	for _, budget := range []string{"rows", "bytes"} {
		t.Run(budget, func(t *testing.T) {
			t.Parallel()
			prompt := strings.Repeat("p", 64<<10)
			p := newTurnProjector("op", "\x1b[31m"+prompt+"\x1b[0m", nil)
			if p.frame() != nil || p.appendAssistant("\x00", false) != nil {
				t.Fatal("published prompt without visible output")
			}
			count, output := maxLiveItems-2, "result"
			if budget == "bytes" {
				count, output = 15, strings.Repeat("r", 128<<10)
			}
			for i := range count {
				p.upsertTool(fmt.Sprint(i), "read", nil, output, "completed")
			}
			old := p.upsertTool("active", "shell", nil, strings.Repeat("x", 64<<10), "in_progress")
			checkProjection(t, &p, old, prompt)
			if (budget == "rows" && len(old.Items) != maxLiveItems) || (budget == "bytes" && p.totalBytes != maxLiveTurnBytes) {
				t.Fatal("fixture did not exactly fill budget")
			}
			answer := p.appendAssistant("\x1b[32m唯一答案\x1b[0m", false)
			checkProjection(t, &p, answer, prompt)
			if budget == "bytes" && (!strings.Contains(answer.Items[1].Text, "truncated") || len(answer.Items[p.toolIdx["active"]].Text) != 64<<10) {
				t.Fatal("did not reclaim the oldest completed payload first")
			}
			progress := p.upsertTool("next", "read", nil, "new progress", "in_progress")
			checkProjection(t, &p, progress, prompt)
			if progress.Items[len(progress.Items)-2].Text != "唯一答案" || progress.Items[len(progress.Items)-1].Text != "new progress" {
				t.Fatal("latest answer or progress lost")
			}
			updated := p.upsertTool("active", "", json.RawMessage(`{"x":1}`), "done", "completed")
			checkProjection(t, &p, updated, prompt)
			if it := updated.Items[p.toolIdx["active"]]; !it.HasResult || it.Running || it.Text != "done" || len(updated.Items) != len(progress.Items) {
				t.Fatal("active tool was lost or duplicated")
			}
			if old.Items[1].Text != output || !old.Items[len(old.Items)-1].Running || answer.Items[len(answer.Items)-1].Text != "唯一答案" {
				t.Fatal("later events changed a published frame")
			}
		})
	}
}

func TestTurnProjectorArgumentReplacements(t *testing.T) {
	t.Parallel()
	p := newTurnProjector("op", "prompt", nil)
	out := strings.Repeat("a", 128<<10)
	for i := range 15 {
		p.upsertTool(fmt.Sprint(i), "tool", nil, out, "completed")
	}
	p.upsertTool("active", "tool", nil, out[len("prompt"):], "in_progress")
	args := json.RawMessage(`"` + strings.Repeat("b", (64<<10)-2) + `"`)
	checkProjection(t, &p, p.upsertTool("active", "", args, "", ""), "prompt")
	f := p.upsertTool("active", "", args, out, "")
	checkProjection(t, &p, f, "prompt")
	if p.upsertTool("active", "", args, out, "") != nil {
		t.Fatal("unchanged tool republished")
	}
	short := p.upsertTool("active", "", json.RawMessage(`true`), "ok", "completed")
	checkProjection(t, &p, short, "prompt")
	if it := f.Items[len(f.Items)-1]; it.Text != out || string(it.Arguments) != string(args) || !it.Running {
		t.Fatal("replacement corrupted old frame")
	}
}

func TestTurnProjectorAlternatingRows(t *testing.T) {
	t.Parallel()
	p := newTurnProjector("op", "prompt", nil)
	// A native ID may already occupy the next synthetic slot.
	p.upsertTool("op:tool-1", "shell", nil, "waiting", "in_progress")
	ids := map[string]bool{}
	for i := range 2 * maxLiveItems {
		text := fmt.Sprint(i)
		f := p.appendAssistant(text, false)
		checkProjection(t, &p, f, "prompt")
		f = p.upsertTool("", "read", nil, "result", "completed")
		checkProjection(t, &p, f, "prompt")
		id := f.Items[len(f.Items)-1].ToolID
		if ids[id] || f.Items[len(f.Items)-2].Text != text || !f.Items[p.toolIdx["op:tool-1"]].Running {
			t.Fatalf("bad alternating projection or reused tool ID at %d", i)
		}
		ids[id] = true
	}
}

func TestTurnProjectorActivePressure(t *testing.T) {
	t.Parallel()
	if maxLiveItems != 128 || maxLiveTurnBytes != 2<<20 || maxLiveToolBytes != 128<<10 || maxLiveItemBytes != 512<<10 || maxLiveArgsBytes != 64<<10 {
		t.Fatal("production live turn limits changed")
	}
	p := newTurnProjector("op", "prompt", nil)
	out := strings.Repeat("界", 200) + "\x1b[33m最新\x1b[0m"
	if os.Getenv("MOGU_STRESS") == "1" {
		out = strings.Repeat("界", 48<<10) + "\x1b[33m最新\x1b[0m"
	} else {
		p.limits = projectorLimits{
			maxItems:     12,
			maxTurnBytes: 4 << 10,
			maxToolBytes: 512,
			maxItemBytes: 1 << 10,
			maxArgsBytes: 256,
		}
	}
	maxItems := p.limits.items()
	p.appendAssistant("answer", false)
	for i := range maxItems + 4 {
		f := p.upsertTool(fmt.Sprint(i), "shell", nil, out, "in_progress")
		checkProjection(t, &p, f, "prompt")
		last := f.Items[len(f.Items)-1]
		if f.Items[1].Text != "answer" || !strings.HasSuffix(last.Text, "最新") || !strings.Contains(last.Text, "truncated") || !last.Running {
			t.Fatalf("lost answer or newest tool tail at %d", i)
		}
	}
	if len(p.toolIdx) != maxItems-2 {
		t.Fatal("discarded active tool rows before exhausting row budget")
	}
	f := p.appendAssistant("new answer", false)
	checkProjection(t, &p, f, "prompt")
	if f.Items[len(f.Items)-1].Text != "new answer" || len(p.toolIdx) != maxItems-2 {
		t.Fatal("evicted running tool instead of older answer")
	}
}

func TestTurnProjectorLongAssistant(t *testing.T) {
	t.Parallel()
	p := newTurnProjector("op", "prompt", nil)
	chunk := strings.Repeat("a", 64<<10)
	for range maxLiveItemBytes / len(chunk) {
		p.appendAssistantText(chunk, false)
		p.appendAssistantText(chunk, true)
	}
	old := p.frame()
	checkProjection(t, &p, old, "prompt")
	if old.Items[1].Text != strings.Repeat("a", maxLiveItemBytes) || old.Items[1].Thinking != old.Items[1].Text {
		t.Fatal("clipped before field overflow")
	}
	checkProjection(t, &p, p.appendAssistant("\x1b[34m继续\x1b[0m", false), "prompt")
	checkProjection(t, &p, p.appendAssistant(strings.Repeat("界", maxLiveItemBytes/2)+"\u202e思考", true), "prompt")
	f := p.appendAssistant("完成", false)
	checkProjection(t, &p, f, "prompt")
	it := f.Items[1]
	if !strings.Contains(it.Text, "truncated") || !strings.HasSuffix(it.Text, "继续完成") ||
		!strings.HasPrefix(it.Thinking, "[output truncated]\n界") || !strings.HasSuffix(it.Thinking, "思考") ||
		len(old.Items[1].Text) != maxLiveItemBytes {
		t.Fatal("long assistant stopped rolling or clipped silently")
	}
}
