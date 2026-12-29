package pi

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	rpc "github.com/yaocccc/mogu/internal/daemon/backend/pi/runtime"
	"github.com/yaocccc/mogu/internal/daemon/backend/pi/session"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	shared "github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

// rpcCommand encodes a Pi RPC request without exposing wire shapes outside pi.
type rpcCommand struct {
	payload   map[string]any
	operation string // local write boundary only
}

func rpcSimple(typ string) rpcCommand { return rpcCommand{payload: map[string]any{"type": typ}} }

func (c rpcCommand) Write(ctx context.Context, client *rpc.Client) (json.RawMessage, error) {
	return client.Call(ctx, c.payload)
}

// WriteNotified releases controller admission after the write attempt,
// retaining the RPC correlation ID until the response arrives.
func (c rpcCommand) WriteNotified(ctx context.Context, client *rpc.Client, notify func()) (json.RawMessage, string, error) {
	return client.CallNotified(ctx, c.payload, notify, c.operation)
}

// Only an intentional injection opts into native queuing.
func rpcPrompt(text string, images []view.Image, steer bool) rpcCommand {
	c := rpcSimple("prompt")
	if steer {
		c.payload["streamingBehavior"] = "steer"
	}
	c.payload["message"] = text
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

// rpcPromptReceipt decodes a correlated success. An unknown disposition
// cannot establish acceptance or authorize a retry.
func rpcPromptReceipt(raw json.RawMessage, id string, steer bool) driver.Receipt {
	disposition := driver.Disposition(rpc.PromptDisposition(raw))
	if steer && disposition == "queued" {
		// Steering acknowledges delivery without starting another unkeyed turn.
		disposition = driver.Handled
	}
	if disposition == driver.Started || disposition == driver.Handled {
		return driver.Receipt{State: driver.Accepted, Disposition: disposition, AckID: id}
	}
	return driver.Receipt{State: driver.Unknown, AckID: id}
}

func rpcAbort() rpcCommand { return rpcSimple("abort") }

func rpcClearQueue() rpcCommand { return rpcSimple("clear_queue") }

// Only the correlated reply identifies what was actually withdrawn. A
// queue_update event can be stale or include text already consumed by Pi.
func clearedDraft(raw json.RawMessage, slots []string, exclude map[string]bool) (string, error) {
	var queue struct {
		Steering, FollowUp draftField[[]string]
	}
	if json.Unmarshal(raw, &queue) != nil || queue.Steering.value == nil || queue.FollowUp.value == nil {
		return "", driver.ErrDeliveryUnknown
	}
	steering := queue.Steering.value
	if len(exclude) > 0 && len(steering) == len(slots) {
		kept := steering[:0]
		for i, text := range steering {
			if !exclude[slots[i]] {
				kept = append(kept, text)
			}
		}
		steering = kept
	}
	return strings.Join(append(steering, queue.FollowUp.value...), "\n\n"), nil
}

func rpcCompact(instructions string) rpcCommand {
	c := rpcSimple("compact")
	if instructions != "" {
		c.payload["customInstructions"] = instructions
	}
	return c
}

func rpcModels() rpcCommand { return rpcSimple("get_available_models") }

func rpcSetModel(provider, id string) rpcCommand {
	return rpcCommand{payload: map[string]any{"type": "set_model", "provider": provider, "modelId": id}}
}

func rpcThinkingLevels() rpcCommand { return rpcSimple("get_available_thinking_levels") }

func rpcSetThinking(level string) rpcCommand {
	return rpcCommand{payload: map[string]any{"type": "set_thinking_level", "level": level}}
}

func rpcCommands() rpcCommand { return rpcSimple("get_commands") }

type rpcCaller interface {
	Call(context.Context, map[string]any) (json.RawMessage, error)
}

func rpcState(ctx context.Context, c rpcCaller) (json.RawMessage, error) {
	return c.Call(ctx, map[string]any{"type": "get_state"})
}

func rpcEntries(ctx context.Context, c rpcCaller) (json.RawMessage, error) {
	return c.Call(ctx, map[string]any{"type": "get_entries"})
}

func rpcStats(ctx context.Context, c rpcCaller) (json.RawMessage, error) {
	return c.Call(ctx, map[string]any{"type": "get_session_stats"})
}

func rpcApplyContextStats(s *session.Stats, raw json.RawMessage) bool {
	var usage struct {
		ContextUsage *struct {
			Tokens        *int
			Percent       *float64
			ContextWindow int
		}
	}
	// Absent usage is unknown, not zero; an explicit null token count is
	// Pi's own "unknown until the next response" and is kept as such.
	if json.Unmarshal(raw, &usage) == nil && usage.ContextUsage != nil {
		s.ContextTokens, s.ContextPercent = usage.ContextUsage.Tokens, usage.ContextUsage.Percent
		if usage.ContextUsage.ContextWindow > 0 {
			s.ContextWindow = usage.ContextUsage.ContextWindow
		}
		return true
	}
	return false
}

// rpcDialogReply is a one-way message, not a command awaiting an RPC reply.
type rpcDialogReply struct{ payload map[string]any }

func (r rpcDialogReply) Send(ctx context.Context, c *rpc.Client, claim func() error) error {
	return c.SendChecked(ctx, r.payload, claim)
}

func rpcAnswer(d proto.Dialog, v proto.DialogResponse) (rpcDialogReply, error) {
	cmd := map[string]any{"type": "extension_ui_response", "id": d.ID}
	switch {
	case v.Cancelled && v.Value == nil && v.Confirmed == nil:
		cmd["cancelled"] = true
	case !v.Cancelled && d.Method == "confirm" && v.Confirmed != nil && v.Value == nil:
		cmd["confirmed"] = *v.Confirmed
	case !v.Cancelled && d.Method != "confirm" && v.Value != nil && v.Confirmed == nil:
		if d.Method == "select" && !slices.Contains(d.Options, *v.Value) {
			return rpcDialogReply{}, errors.New("invalid selection")
		}
		cmd["value"] = *v.Value
	default:
		return rpcDialogReply{}, errors.New("invalid dialog response")
	}
	return rpcDialogReply{cmd}, nil
}

// Versioned machine envelopes are not ordinary notifications or approvals.
// Never interpret the private protocol of an installed extension.
var machineEnvelope = regexp.MustCompile(`^[a-zA-Z0-9._-]+:[a-zA-Z0-9._-]+:v[0-9]+(:|$)`)

func rpcInternalDialog(title string) bool {
	return machineEnvelope.MatchString(title)
}

// rpcDialogDisplay retains public fields including explicit empty values,
// never the native reply key or extension-private data.
func rpcDialogDisplay(raw json.RawMessage) json.RawMessage {
	var display struct {
		Type        json.RawMessage `json:"type,omitempty"`
		Method      json.RawMessage `json:"method,omitempty"`
		Title       json.RawMessage `json:"title,omitempty"`
		Message     json.RawMessage `json:"message,omitempty"`
		Options     json.RawMessage `json:"options,omitempty"`
		Placeholder json.RawMessage `json:"placeholder,omitempty"`
		Prefill     json.RawMessage `json:"prefill,omitempty"`
		Timeout     json.RawMessage `json:"timeout,omitempty"`
	}
	if json.Unmarshal(raw, &display) != nil {
		return nil
	}
	data, _ := json.Marshal(display)
	return data
}

// rpcStartFresh is only for ordinary reserved Pi drafts. A lease identifies the
// descriptor created here, never a file found later at the reserved path.
func rpcStartFresh(ctx context.Context, cfg rpc.Config, singleLink func(os.FileInfo) bool, recordLease func(os.FileInfo) error) (*rpc.Client, os.FileInfo, error) {
	var selected os.FileInfo
	cfg.CreateSession = func(created os.FileInfo) error {
		selected = created
		if !created.Mode().IsRegular() || created.Size() != 0 || !singleLink(created) {
			return driver.ErrHistory
		}
		check := func() error {
			if err := ctx.Err(); err != nil {
				return err
			}
			dir := filepath.Dir(cfg.SessionFile)
			resolved, err := filepath.EvalSymlinks(dir)
			if err != nil || resolved != dir {
				return driver.ErrHistory
			}
			st, err := os.Lstat(cfg.SessionFile)
			if err != nil || !st.Mode().IsRegular() || !singleLink(st) || !shared.SameFileVersion(created, st) {
				return driver.ErrHistory
			}
			return nil
		}
		if err := check(); err != nil {
			return err
		}
		if err := recordLease(created); err != nil {
			return err
		}
		return check()
	}
	c, err := rpc.Start(cfg)
	return c, selected, err
}
