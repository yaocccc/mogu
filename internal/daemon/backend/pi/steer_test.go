//go:build unix

package pi

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPiNativeSteer(t *testing.T) {
	t.Setenv("MOGU_TEST_RPC_OVERRIDES", "1")
	f := setup(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	b := f.resume(t, ctx)
	defer b.Close()
	r, err := b.Send(ctx, driver.Input{OperationID: "start", Text: "/controller-hold"})
	require.That(t, err == nil && r.State == driver.Accepted && r.Disposition == driver.Started, r, err)

	in := driver.Input{OperationID: "inject", Intent: "steer", Text: "adjust", Provider: "test", Model: "fixture-model", Thinking: "medium",
		Images: []driver.Image{{MIMEType: "image/png", Data: "eA=="}},
		ConfirmSettings: func(context.Context, string) error {
			t.Fatal("steering must not confirm settings")
			return nil
		},
	}
	blocked := func(input driver.Input, want error) {
		t.Helper()
		r, err := b.Send(ctx, input)
		require.That(t, r.State == driver.NotWritten && errors.Is(err, want), r, err)
	}
	other := in
	other.Speed = "fast"
	blocked(other, driver.ErrUnavailable)
	other = in
	other.Images = []driver.Image{{MIMEType: "image/png", Data: "!"}}
	blocked(other, driver.ErrUnavailable)
	other = in
	other.Intent = "next"
	blocked(other, driver.ErrBusy)
	proxy := filepath.Join(f.root, "proxy.json")
	for _, state := range []map[string]any{
		{"model": map[string]string{"provider": "test", "id": "fixture-second"}},
		{"model": map[string]string{"provider": "other", "id": "fixture-model"}},
		{"thinkingLevel": "high"}, {"thinkingLevel": nil},
	} {
		write(t, proxy, map[string]any{"state": state})
		blocked(in, driver.ErrSettingsUnconfirmed)
	}
	for _, state := range []map[string]any{{"isCompacting": true}, {"isStreaming": false}} {
		write(t, proxy, map[string]any{"state": state})
		blocked(in, driver.ErrBusy)
	}
	write(t, proxy, map[string]any{"state": map[string]any{"isStreaming": nil}})
	blocked(in, driver.ErrUnavailable)
	require.NoError(t, os.Remove(proxy))

	first, err := b.Send(ctx, in)
	require.That(t, err == nil && first.State == driver.Accepted && first.Disposition == driver.Handled && first.AckID != "" && first.TurnID == "", first, err)
	// Pi may already have pending input, and a default route pins no explicit settings.
	write(t, proxy, map[string]any{"state": map[string]any{"pendingMessageCount": 1}})
	second, err := b.Send(ctx, driver.Input{OperationID: "again", Intent: "steer", Text: "more"})
	require.That(t, err == nil && second.State == driver.Accepted && second.Disposition == driver.Handled && second.AckID != first.AckID, second, err)
	require.NoError(t, os.Remove(proxy))
	idle, err := b.(driver.IdleChecker).ConfirmIdle(ctx)
	require.That(t, !idle && err == nil, idle, err)

	write(t, proxy, map[string]any{"state": map[string]any{"sessionId": "different"}})
	blocked(in, driver.ErrHistory)
	raw, err := os.ReadFile(filepath.Join(f.root, "wire.jsonl"))
	require.NoError(t, err)
	type command struct {
		Type, ID, Message, StreamingBehavior string
		Images                               []struct{ Type, Data, MIMEType string }
	}
	var prompts []command
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var entry struct {
			Command command
			Event   struct{ Type string }
		}
		require.NoError(t, json.Unmarshal([]byte(line), &entry))
		switch c := entry.Command; c.Type {
		case "set_model", "set_thinking_level":
			t.Fatal("unexpected setter", c.Type)
		case "prompt":
			prompts = append(prompts, c)
		}
		require.That(t, entry.Event.Type != "agent_settled", line)
	}
	require.That(t, len(prompts) == 3 && prompts[0].StreamingBehavior == "", prompts)
	require.That(t, prompts[1].ID == first.AckID && prompts[1].StreamingBehavior == "steer" && prompts[1].Message == "adjust", prompts)
	require.That(t, len(prompts[1].Images) == 1 && prompts[1].Images[0].Data == "eA==" && prompts[1].Images[0].Type == "image", prompts)
	require.That(t, prompts[2].ID == second.AckID && prompts[2].StreamingBehavior == "steer" && prompts[2].Message == "more", prompts)
}

func TestPiSteerBlockedByEvent(t *testing.T) {
	for _, event := range []map[string]string{
		{"type": "extension_ui_request", "method": "confirm", "id": "pending", "title": "Continue?"},
		{"type": "compaction_start"},
	} {
		t.Run(event["type"], func(t *testing.T) {
			f := setup(t)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			b := f.resume(t, ctx)
			defer b.Close()
			_, err := b.Send(ctx, driver.Input{OperationID: "start", Text: "/controller-hold"})
			require.NoError(t, err)
			paths, err := filepath.Glob(filepath.Join(f.root, "control-*.jsonl"))
			require.That(t, err == nil && len(paths) == 1, paths, err)
			// get_state still reports a normal stream; the pump must veto it.
			write(t, paths[0], event)
			for {
				e := nextEvent(t, ctx, b)
				if e.Kind == driver.ApprovalRequested || e.State != nil && e.State.Compacting != nil && *e.State.Compacting {
					break
				}
			}
			r, err := b.Send(ctx, driver.Input{OperationID: "inject", Text: "more", Intent: "steer"})
			require.That(t, r.State == driver.NotWritten && errors.Is(err, driver.ErrBusy), r, err)
		})
	}
}
