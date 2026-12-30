package agy

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

func BenchmarkACPStreamChunks500(b *testing.B) {
	const initCfg = `{"configOptions":[{"id":"model","currentValue":"gemini-4-neon","options":[{"value":"gemini-4-neon","name":"Neon"}]},{"id":"thought_level","currentValue":"high","options":[{"value":"high","name":"High"}]}]}`
	frames := make([][]byte, 0, 550)
	for i := range 500 {
		msg := map[string]any{
			"jsonrpc": "2.0",
			"method":  "session/update",
			"params": map[string]any{
				"sessionId": "s",
				"update": map[string]any{
					"sessionUpdate": "agent_message_chunk",
					"content":       map[string]string{"type": "text", "text": fmt.Sprintf("token-%d ", i)},
				},
			},
		}
		raw, _ := json.Marshal(msg)
		frames = append(frames, raw)
	}
	for i := range 25 {
		callID := fmt.Sprintf("call-%d", i)
		startRaw, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"method":  "session/update",
			"params": map[string]any{
				"sessionId": "s",
				"update": map[string]any{
					"sessionUpdate": "tool_call",
					"toolCallId":    callID,
					"title":         "read_file",
					"kind":          "read",
					"status":        "in_progress",
					"rawInput":      map[string]any{"Path": "/work/file.go", "StartLine": 1, "EndLine": 100},
				},
			},
		})
		endRaw, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"method":  "session/update",
			"params": map[string]any{
				"sessionId": "s",
				"update": map[string]any{
					"sessionUpdate": "tool_call_update",
					"toolCallId":    callID,
					"title":         "read_file",
					"status":        "completed",
					"rawOutput":     strings.Repeat("output line\n", 100),
				},
			},
		})
		frames = append(frames, startRaw, endRaw)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		c := newQueueClient(0)
		bnd := newBinding(nil, c, driver.Source{Epoch: 1}, "s")
		bnd.config.applySessionResult([]byte(initCfg), 0)
		bnd.proj = newTurnProjector("op-bench", "benchmark prompt", nil)
		emitted := 0
		for _, f := range frames {
			if err := c.handleFrame(f); err != nil {
				b.Fatal(err)
			}
			c.mu.Lock()
			ev := c.dequeueLocked()
			c.mu.Unlock()
			bnd.handleRPCEvent(ev)
			for {
				select {
				case <-bnd.events:
					emitted++
				default:
					goto drained
				}
			}
		drained:
		}
		if emitted == 0 {
			b.Fatal("expected emitted live events")
		}
	}
}

func BenchmarkACPStreamBurstCoalesced500(b *testing.B) {
	const initCfg = `{"configOptions":[{"id":"model","currentValue":"gemini-4-neon","options":[{"value":"gemini-4-neon","name":"Neon"}]},{"id":"thought_level","currentValue":"high","options":[{"value":"high","name":"High"}]}]}`
	frames := make([][]byte, 0, 500)
	for i := range 500 {
		raw, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"method":  "session/update",
			"params": map[string]any{
				"sessionId": "s",
				"update": map[string]any{
					"sessionUpdate": "agent_message_chunk",
					"content":       map[string]string{"type": "text", "text": fmt.Sprintf("token-%d ", i)},
				},
			},
		})
		frames = append(frames, raw)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		c := newQueueClient(64)
		bnd := newBinding(nil, c, driver.Source{Epoch: 1}, "s")
		bnd.config.applySessionResult([]byte(initCfg), 0)
		bnd.proj = newTurnProjector("op-bench", "benchmark prompt", nil)
		// Feed bursts of 25 chunks into c.events before letting pumpLoop drain.
		bnd.start("")
		<-bnd.Events() // IdentityReady

		var lastText string
		emitted := 0
		for start := 0; start < len(frames); start += 25 {
			end := min(start+25, len(frames))
			for _, f := range frames[start:end] {
				if err := c.handleFrame(f); err != nil {
					b.Fatal(err)
				}
				c.mu.Lock()
				ev := c.dequeueLocked()
				c.mu.Unlock()
				c.events <- ev
			}
			bnd.waitHandled(uint64(end))
			for {
				select {
				case ev := <-bnd.Events():
					emitted++
					if ev.Live != nil && len(ev.Live.Items) > 0 {
						lastText = ev.Live.Items[len(ev.Live.Items)-1].Text
					}
				default:
					goto burstDone
				}
			}
		burstDone:
		}
		close(c.events)
		<-bnd.pumpDone
		if emitted == 0 || !strings.HasSuffix(lastText, "token-499 ") {
			b.Fatalf("emitted=%d lastText len=%d", emitted, len(lastText))
		}
	}
}

func BenchmarkDriverModelsWarmCache(b *testing.B) {
	base := b.TempDir()
	root := filepath.Join(base, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(root, 0o700); err != nil {
		b.Fatal(err)
	}
	bin := filepath.Join(base, "fake-models")
	script := "#!/usr/bin/env python3\nimport sys\nsys.stdout.write('gemini-4-neon-low   Gemini 4 Neon (Low)\\ngemini-4-neon-high  Gemini 4 Neon (High)\\n')\n"
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		b.Fatal(err)
	}
	d, err := New(Config{Bin: bin, Root: root})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = d.Close() })
	if _, err := d.Models(b.Context(), ""); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		rows, err := d.Models(b.Context(), "")
		if err != nil || len(rows) == 0 {
			b.Fatalf("Models: %v %+v", err, rows)
		}
	}
}
