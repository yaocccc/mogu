package native

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"regexp"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

// A tag is a small identifier, never a path, URL or arbitrary payload.
var displayItemType = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]{0,63}$`)

// Decode only display fields. Do not reflect raw native envelopes, hidden
// reasoning, hook prompts, opaque MCP metadata or unknown future variants.
type wireItem struct {
	CollabFields
	singleText                                  bool // exact user input shape, independent of the display projection
	ID, Type, Name, Status, Tool, Server, Query string
	Text, Command, AggregatedOutput             *string
	Content, Arguments, Changes, Output         json.RawMessage
	Summary                                     []string
	Questions                                   []struct {
		Title   string
		Options []string
	}
	Result       *json.RawMessage
	Error        *struct{ Message string }
	ContentItems []struct{ Type, Text string }
}
type inputPart struct {
	Type string
	Text *string
	URL  string
}

// ValidImage is shared by the native history reader and prompt writer.
func ValidImage(mime, data string) bool {
	switch mime {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return len(data) <= 16<<20 && driver.ValidImageData(data, base64.StdEncoding.Strict())
	}
	return false
}

func imageURL(url string) (session.Image, bool) {
	body, ok := strings.CutPrefix(url, "data:")
	mime, data, _ := strings.Cut(body, ";base64,")
	if !ok || data == "" || !ValidImage(mime, data) {
		return session.Image{}, false
	}
	return session.Image{MimeType: mime, Data: data}, true
}

// LiveUser uses the same display whitelist as the durable projection.
// The caller must exclude handoff turns before forwarding any native input.
func LiveUser(content json.RawMessage) (session.Item, error) {
	v, _, _, err := project(wireItem{Type: "userMessage", Content: content}, "")
	return v, err
}

func project(i wireItem, id string) (session.Item, string, string, error) { return i.project(id) }
func (i *wireItem) project(id string) (v session.Item, role, text string, err error) {
	v = session.Item{ID: id, Role: "custom"}
	role = "other"
	bad := func() (session.Item, string, string, error) { return session.Item{}, "", "", driver.ErrHistory }
	tool := func(name string) {
		v.Role = "tool"
		v.ToolID = id
		v.ToolName = name
		switch i.Status {
		case "inProgress":
			v.Running = true
		case "completed":
			v.HasResult = true
		case "failed", "declined", "interrupted":
			v.HasResult = true
			v.Error = true
		}
		role = "tool"
	}
	switch i.Type {
	case "userMessage":
		var blocks []inputPart
		if json.Unmarshal(i.Content, &blocks) != nil || blocks == nil {
			return bad()
		}
		var plain, display []string
		for _, b := range blocks {
			switch b.Type {
			case "text":
				if b.Text == nil {
					return bad()
				}
				plain = append(plain, *b.Text)
				display = append(display, *b.Text)
			case "image":
				if im, ok := imageURL(b.URL); ok {
					v.Images = append(v.Images, im)
				} else {
					display = append(display, "[image unavailable]")
				}
			case "localImage":
				display = append(display, "[local image]")
			default:
				display = append(display, "[unsupported input]")
			}
		}
		i.singleText = len(blocks) == 1 && blocks[0].Type == "text"
		v.Role = "user"
		v.Text = strings.Join(display, "\n")
		role = "user"
		text = strings.Join(plain, "\n")
	case "agentMessage", "plan":
		if i.Text == nil {
			return bad()
		}
		v.Text = *i.Text
		if i.Type == "agentMessage" {
			v.Role = "assistant"
			role, text = "assistant", *i.Text
			for _, q := range i.Questions {
				v.Text += "\n" + q.Title
				for _, option := range q.Options {
					v.Text += "\n- " + option
				}
			}
		} else {
			role = "plan"
		}
	case "reasoning":
		v.Role = "thinking"
		v.Thinking = cmp.Or(strings.Join(i.Summary, "\n"), "[reasoning]")
		role = "thinking"
	case "commandExecution":
		if i.Command == nil || i.Status == "" {
			return bad()
		}
		tool("bash")
		v.Arguments, _ = json.Marshal(map[string]string{"command": *i.Command})
		if i.AggregatedOutput != nil {
			v.Text = *i.AggregatedOutput
		}
	case "collabAgentToolCall":
		d := i.WorkerDisplay(i.Tool, i.Status, false)
		v.Role, role = "tool", "tool"
		v.ToolName, v.Arguments, v.Details = d.ToolName, d.Arguments, d.Details
		v.HasResult, v.Error = i.Status == "completed" || d.Failed, d.Failed
	case "fileChange":
		if i.Changes == nil || i.Status == "" {
			return bad()
		}
		tool("fileChange")
		changes := savedFileChanges(i.Changes)
		if changes == nil {
			return bad()
		}
		v.Arguments, v.Details, v.Text = FileResult(changes, i.Status, "", 0)
	case "mcpToolCall", "dynamicToolCall":
		if !token(i.Tool) || i.Arguments == nil || i.Status == "" {
			return bad()
		}
		name := i.Tool
		if i.Type == "mcpToolCall" {
			if !token(i.Server) {
				return bad()
			}
			name = i.Server + "/" + i.Tool
		}
		tool(name)
		v.Arguments = i.Arguments
		var out []string
		if i.Result != nil {
			var res struct{ Content []struct{ Type, Text string } }
			if json.Unmarshal(*i.Result, &res) != nil {
				return bad()
			}
			for _, c := range res.Content {
				if c.Type == "text" {
					out = append(out, c.Text)
				}
			}
		}
		for _, c := range i.ContentItems {
			if c.Type == "inputText" {
				out = append(out, c.Text)
			}
		}
		if i.Error != nil {
			v.Error = true
			out = append(out, "MCP tool failed")
		}
		v.Text = strings.Join(out, "\n")
	case "functionCallOutput":
		if i.Output == nil || !token(i.Name) {
			return bad()
		}
		tool(i.Name)
		v.HasResult = true
		if json.Unmarshal(i.Output, &v.Text) != nil {
			var out []struct{ Type, Text string }
			if json.Unmarshal(i.Output, &out) != nil || out == nil {
				return bad()
			}
			var data []string
			for _, x := range out {
				if x.Type == "input_text" {
					data = append(data, x.Text)
				} else {
					data = append(data, "[tool output]")
				}
			}
			v.Text = strings.Join(data, "\n")
		}
	case "webSearch":
		tool("webSearch")
		v.Text = i.Query
	case "contextCompaction":
		v.Role = "compaction"
		v.Text = "[context compacted]"
		role = "compaction"
	default:
		v.Text = "[unsupported Codex item]"
		if displayItemType.MatchString(i.Type) {
			v.Text += " · " + i.Type
		}
	}
	return
}
