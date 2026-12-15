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
	return c.callExtension(ctx, extensionCommand, method, params)
}

// Match the plugin manifest ID grammar before constructing a slash command.
var pluginIDPattern = regexp.MustCompile(`^[a-z][a-zA-Z0-9_-]{0,31}$`)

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
	raw, err := c.callExtension(ctx, "mogu-data-"+pluginID, "snapshot", nil)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, errors.New("missing plugin snapshot result")
	}
	return raw, nil
}

func (c *Client) callExtension(ctx context.Context, name, method string, params any) (json.RawMessage, error) {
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
	if !slices.Contains(*catalog.Commands, command{name, "extension"}) {
		return nil, ErrExtensionUnavailable
	}
	// A shadowing prompt template could turn a data read into a model
	// prompt. Fail closed for providers without changing bridge discovery.
	if name != extensionCommand && slices.ContainsFunc(*catalog.Commands, func(cmd command) bool {
		return cmd.Name == name && cmd.Source != "extension"
	}) {
		return nil, errors.New("ambiguous plugin provider command")
	}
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
	_, err = c.Call(ctx, map[string]any{"type": "prompt", "message": "/" + name + " " + string(body)})
	return c.awaitReply(ctx, ch, err)
}

// Consume only our correlated protocol envelopes. Other extension notifications
// continue through the ordinary event stream unchanged.
func (c *Client) extensionReply(raw json.RawMessage) bool {
	var event struct{ Type, Method, Message string }
	if json.Unmarshal(raw, &event) != nil || event.Type != "extension_ui_request" || event.Method != "notify" || !strings.HasPrefix(event.Message, extensionReplyPrefix) {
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
	if ch != nil {
		result := reply{data: response.Result}
		if response.Error != nil {
			result.err = response.Error
		}
		select {
		case ch <- result:
		default:
		}
	}
	// Late responses for cancelled calls are ours too, not user notifications.
	return true
}
