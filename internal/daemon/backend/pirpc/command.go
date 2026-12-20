// Package pirpc encodes native Pi commands for the direct and controller
// writers. It owns the native wire shapes, not admission, writer ownership or
// asynchronous reply ordering; those belong to the session actor.
package pirpc

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/driver"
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

func (c Command) IsAbort() bool  { return c.payload["type"] == "abort" }
func (c Command) IsRename() bool { return c.payload["type"] == "set_session_name" }

// Prompt leaves streamingBehavior unset for next, so a racing run cannot
// silently convert the prompt to steering.
func Prompt(text string, images []view.Image, intent string) Command {
	c := simple("prompt")
	c.payload["message"] = text
	if intent != "next" {
		c.payload["streamingBehavior"] = cmp.Or(intent, "steer")
	}
	if len(images) > 0 {
		type attachment struct {
			view.Image
			Type string `json:"type"`
		}
		parts := make([]attachment, len(images))
		for i, img := range images {
			parts[i] = attachment{img, "image"}
		}
		c.payload["images"] = parts
	}
	return c
}

// PromptReceipt decodes a correlated success. An unknown disposition
// cannot establish acceptance or authorize a retry.
func PromptReceipt(raw json.RawMessage, id string) driver.Receipt {
	var ack struct {
		Disposition rpc.ReplyScalar[driver.Disposition]
	}
	if json.Unmarshal(raw, &ack) == nil {
		switch disposition := ack.Disposition.Value; disposition {
		case driver.Started, driver.Queued, driver.Handled:
			return driver.Receipt{State: driver.Accepted, Disposition: disposition, AckID: id}
		}
	}
	return driver.Receipt{State: driver.Unknown, AckID: id}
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
