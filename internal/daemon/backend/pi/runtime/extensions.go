package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/yaocccc/mogu/internal/maputil"
)

const extensionCommand = "pi-ui-rpc"
const extensionReplyPrefix = "pi-ui:rpc:v1:"

// ErrExtensionUnavailable means the optional bridge or requested capability is absent.
var ErrExtensionUnavailable = errors.New("extension unavailable")

type ExtensionError struct{ Code, Message string }

func (e *ExtensionError) Error() string { return e.Message }
func (e *ExtensionError) Is(target error) bool {
	return target == ErrExtensionUnavailable && e.Code == "unavailable"
}

// CallExtension uses only standard Pi RPC. Discovery is checked before sending
// a slash command, so a user without the optional bridge never prompts the LLM.
// The bridge is generic; this transport knows no extension-specific operations.
func (c *Client) CallExtension(ctx context.Context, method string, params any) (json.RawMessage, error) {
	return c.CallExtensionChecked(ctx, method, params, nil)
}

// CallExtensionChecked revalidates the caller's grant after asynchronous
// discovery, immediately before the bridge prompt is admitted.
func (c *Client) CallExtensionChecked(ctx context.Context, method string, params any, before func(context.Context) error) (json.RawMessage, error) {
	raw, err := c.Call(ctx, map[string]any{"type": "get_commands"})
	if err != nil {
		return nil, err
	}
	// Only a valid command array proves the bridge is absent. A missing,
	// null or malformed catalog is unknown, never ErrExtensionUnavailable.
	type command struct{ Name, Source string }
	var catalog struct{ Commands *[]command }
	if err = json.Unmarshal(raw, &catalog); err != nil {
		return nil, fmt.Errorf("invalid command catalog: %w", err)
	}
	if catalog.Commands == nil {
		return nil, errors.New("invalid command catalog: missing commands array")
	}
	if !slices.Contains(*catalog.Commands, command{extensionCommand, "extension"}) {
		return nil, ErrExtensionUnavailable
	}
	return c.extensionRequest(ctx, method, params, func(body string) error {
		if before != nil {
			if err := before(ctx); err != nil {
				return err
			}
		}
		_, err := c.Call(ctx, map[string]any{"type": "prompt", "message": "/" + extensionCommand + " " + body})
		return err
	})
}

const snapshotTitlePrefix = "mogu:plugin-snapshot:v1:"
const maxSnapshotSlots = 64

var pluginIDPattern = regexp.MustCompile(`^[a-z][a-zA-Z0-9_-]{0,31}$`)

func (c *Client) offerSnapshot(raw json.RawMessage) bool {
	var input struct{ ID, Title string }
	if json.Unmarshal(raw, &input) != nil || input.ID == "" || len(input.ID) > 128 {
		return false
	}
	pluginID, ok := strings.CutPrefix(input.Title, snapshotTitlePrefix)
	if !ok || !pluginIDPattern.MatchString(pluginID) {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	// Reloads replace a stale slot. Never publish reserved inputs, even at capacity.
	if len(c.snapshotSlots) < maxSnapshotSlots || c.snapshotSlots[pluginID] != "" {
		maputil.Put(&c.snapshotSlots, pluginID, input.ID)
	}
	return true
}

// PluginSnapshot reads an opt-in provider on this connection. Neither the
// operation nor its arguments are supplied by the plugin.
func (c *Client) PluginSnapshot(ctx context.Context, pluginID string) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !pluginIDPattern.MatchString(pluginID) {
		return nil, errors.New("invalid plugin ID")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	c.mu.Lock()
	slot := c.snapshotSlots[pluginID]
	delete(c.snapshotSlots, pluginID)
	c.mu.Unlock()
	if slot == "" {
		return nil, ErrExtensionUnavailable
	}
	// A stale input response can time out, but can never become a prompt.
	raw, err := c.extensionRequest(ctx, "snapshot", nil, func(body string) error {
		return c.Send(ctx, map[string]any{"type": "extension_ui_response", "id": slot, "value": body})
	})
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, errors.New("missing plugin snapshot result")
	}
	return raw, nil
}

func (c *Client) extensionRequest(ctx context.Context, method string, params any, send func(string) error) (json.RawMessage, error) {
	id := fmt.Sprintf("goui-ext-%d", c.next.Add(1))
	body, err := json.Marshal(struct {
		ID     string `json:"id"`
		Method string `json:"method"`
		Params any    `json:"params"`
	}{id, method, params})
	if err != nil {
		return nil, err
	}
	ch := make(chan reply, 1)
	c.mu.Lock()
	maputil.Put(&c.extensionPending, id, ch)
	c.mu.Unlock()
	defer func() { c.mu.Lock(); delete(c.extensionPending, id); c.mu.Unlock() }()
	return c.awaitReply(ctx, ch, send(string(body)))
}

// Consume reserved inputs and correlated replies before publishing ordinary UI.
func (c *Client) extensionReply(raw json.RawMessage) bool {
	var event struct{ Type, Method, Message string }
	if json.Unmarshal(raw, &event) != nil || event.Type != "extension_ui_request" {
		return false
	}
	if event.Method == "input" {
		return c.offerSnapshot(raw)
	}
	if event.Method != "notify" || !strings.HasPrefix(event.Message, extensionReplyPrefix) {
		return false
	}
	var response struct {
		ID     string          `json:"id"`
		Result json.RawMessage `json:"result"`
		Error  *ExtensionError `json:"error"`
	}
	if json.Unmarshal([]byte(strings.TrimPrefix(event.Message, extensionReplyPrefix)), &response) != nil || !strings.HasPrefix(response.ID, "goui-ext-") {
		return false
	}
	c.mu.Lock()
	ch := c.extensionPending[response.ID]
	c.mu.Unlock()
	result := reply{data: response.Result}
	if response.Error != nil {
		result.err = response.Error
	}
	tryReply(ch, result)
	// Late responses for cancelled calls are ours too, not user notifications.
	return true
}
