// Package pirpc encodes native Pi commands for both legacy and routed
// sessions. It owns the native wire shapes, not admission, writer ownership or
// asynchronous reply ordering; those belong to the session actor.
package pirpc

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"

	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

// Command has no exported wire payload. Only the Pi boundary encodes RPCs.
type Command struct{ payload map[string]any }

func simple(typ string) Command { return Command{map[string]any{"type": typ}} }
func (c Command) Write(ctx context.Context, client *rpc.Client, written chan<- struct{}) (json.RawMessage, error) {
	return client.CallWritten(ctx, c.payload, written)
}

// WriteNotified releases controller admission after the write attempt,
// retaining the RPC correlation ID until the response arrives.
func (c Command) WriteNotified(ctx context.Context, client *rpc.Client, notify func()) (json.RawMessage, string, error) {
	return client.CallNotified(ctx, c.payload, notify)
}

func (c Command) PromptText() string {
	text, _ := c.payload["message"].(string)
	return text
}
func (c Command) IsAbort() bool  { return c.payload["type"] == "abort" }
func (c Command) IsPrompt() bool { return c.payload["type"] == "prompt" }
func (c Command) IsRename() bool { return c.payload["type"] == "set_session_name" }
func Prompt(v proto.PromptParams) Command {
	v.Behavior = cmp.Or(v.Behavior, proto.BehaviorSteer)
	return RoutedPrompt(v)
}

// RoutedPrompt leaves the native busy behavior unset for next.
func RoutedPrompt(v proto.PromptParams) Command {
	c := simple("prompt")
	c.payload["message"] = v.Text
	if v.Behavior != "" {
		c.payload["streamingBehavior"] = v.Behavior
	}
	if len(v.Images) > 0 {
		type attachment struct {
			view.Image
			Type string `json:"type"`
		}
		images := make([]attachment, len(v.Images))
		for i, img := range v.Images {
			images[i] = attachment{img, "image"}
		}
		c.payload["images"] = images
	}
	return c
}
func PromptStarted(raw json.RawMessage) bool {
	return Disposition(raw) == "started"
}
func PromptHandled(raw json.RawMessage) bool { return Disposition(raw) == "handled" }
func Disposition(raw json.RawMessage) string {
	var ack struct{ Disposition string }
	if json.Unmarshal(raw, &ack) != nil {
		return ""
	}
	return ack.Disposition
}
func Abort() Command   { return simple("abort") }
func Dequeue() Command { return simple("clear_queue") }
func Compact(instructions string) Command {
	c := simple("compact")
	if instructions != "" {
		c.payload["customInstructions"] = instructions
	}
	return c
}
func Models() Command { return simple("get_available_models") }
func SetModel(provider, id string) Command {
	return Command{map[string]any{"type": "set_model", "provider": provider, "modelId": id}}
}
func ThinkingLevels() Command { return simple("get_available_thinking_levels") }
func SetThinking(level string) Command {
	return Command{map[string]any{"type": "set_thinking_level", "level": level}}
}
func Commands() Command { return simple("get_commands") }
func Rename(name string) Command {
	return Command{map[string]any{"type": "set_session_name", "name": name}}
}

// DialogReply is a one-way message, not a command awaiting an RPC reply.
type DialogReply struct{ payload map[string]any }

func (r DialogReply) Send(ctx context.Context, c *rpc.Client) error { return c.Send(ctx, r.payload) }
func Answer(d proto.Dialog, v proto.DialogResponse) (DialogReply, error) {
	cmd := map[string]any{"type": "extension_ui_response", "id": d.ID}
	switch {
	case v.Cancelled && v.Value == nil && v.Confirmed == nil:
		cmd["cancelled"] = true
	case !v.Cancelled && d.Method == "confirm" && v.Confirmed != nil && v.Value == nil:
		cmd["confirmed"] = *v.Confirmed
	case !v.Cancelled && d.Method != "confirm" && v.Value != nil && v.Confirmed == nil:
		if d.Method == "select" && !slices.Contains(d.Options, *v.Value) {
			return DialogReply{}, errors.New("invalid selection")
		}
		cmd["value"] = *v.Value
	default:
		return DialogReply{}, errors.New("invalid dialog response")
	}
	return DialogReply{cmd}, nil
}
