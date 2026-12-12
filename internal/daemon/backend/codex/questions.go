package codex

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// A native request is converted to one exact, turn-scoped decision. Ignore
// no security-relevant payload we do not understand: refuse that request.
var unsupported = errors.New("unsupported Codex interaction")

type question struct {
	form                        driver.Questions
	keys                        []string
	method, title, message, key string
	options                     []string
	permission                  any
}
type params struct {
	ThreadID, TurnID, ItemID, Command, Cwd, GrantRoot, Reason, EnvironmentID string
	Kind, NetworkApprovalContext                                             json.RawMessage
	Permissions                                                              json.RawMessage
	AutoResolutionMS                                                         *uint64 `json:"autoResolutionMs"`
	IsBlocking                                                               bool
	Questions                                                                []struct {
		ID, Header, Question string
		IsSecret, IsOther    bool
		Options              []struct{ Label, Description string }
	}
}
type permission struct {
	Network *struct {
		Enabled bool `json:"enabled"`
	} `json:"network,omitempty"`
	FileSystem *struct {
		Read    []string `json:"read,omitempty"`
		Write   []string `json:"write,omitempty"`
		Entries []struct {
			Access string                      `json:"access"`
			Path   struct{ Type, Path string } `json:"path"`
		} `json:"entries,omitempty"`
		GlobScanMaxDepth *uint `json:"globScanMaxDepth,omitempty"`
	} `json:"fileSystem,omitempty"`
}

func validQuestion(text string, options []string) bool {
	if strings.TrimSpace(text) == "" || !visible(strings.NewReplacer("\n", " ", "\r", " ", "\t", " ").Replace(text)) || len(options) > 16 {
		return false
	}
	for _, opt := range options {
		if !valid(opt) || !visible(opt) {
			return false
		}
	}
	return true
}
func visible(s string) bool {
	return len(s) <= 4096 && !sensitive.MatchString(s) && strings.IndexFunc(s, func(c rune) bool { return unicode.IsControl(c) || unicode.In(c, unicode.Cf) }) < 0
}
func safePath(s string) bool { return visible(s) && filepath.IsAbs(s) && filepath.Clean(s) == s }

type fileChange struct {
	Path string
	Kind struct {
		Type     string
		MovePath string `json:"move_path"`
	}
}

func fileSummary(changes []fileChange, cwd string) string {
	if len(changes) == 0 || len(changes) > 16 {
		return ""
	}
	var rows []string
	path := func(s string) string {
		if s == "" || !visible(s) || filepath.Clean(s) != s {
			return ""
		}
		if !filepath.IsAbs(s) {
			s = filepath.Join(cwd, s)
		}
		return s
	}
	for _, c := range changes {
		p := path(c.Path)
		if p == "" {
			return ""
		}
		switch c.Kind.Type {
		case "add", "delete", "update":
		default:
			return ""
		}
		row := c.Kind.Type + ": " + p
		if c.Kind.MovePath != "" {
			dest := path(c.Kind.MovePath)
			if dest == "" || c.Kind.Type != "update" {
				return ""
			}
			row += " → " + dest
		}
		rows = append(rows, row)
	}
	return strings.Join(rows, "\n")
}
func ask(method string, p params, files string) (question, error) {
	q := question{method: "confirm"}
	if !valid(p.ThreadID) || !valid(p.TurnID) || !valid(p.ItemID) || !visible(p.Reason) || p.EnvironmentID != "" {
		return q, unsupported
	}
	switch method {
	case "item/commandExecution/requestApproval":
		if p.Command == "" || !visible(p.Command) || !safePath(p.Cwd) || len(p.NetworkApprovalContext) > 0 && string(p.NetworkApprovalContext) != "null" || len(p.Kind) > 0 && string(p.Kind) != "null" && string(p.Kind) != `"command"` {
			return q, unsupported
		}
		q.title = "Run command once"
		q.message = p.Cwd + "\n" + p.Command
	case "item/fileChange/requestApproval":
		// Native grantRoot may authorize writes for the remainder of the session.
		if files == "" || p.GrantRoot != "" {
			return q, unsupported
		}
		q.title = "Allow this file change"
		q.message = files
	case "item/permissions/requestApproval":
		var perms permission
		dec := json.NewDecoder(bytes.NewReader(p.Permissions))
		dec.DisallowUnknownFields()
		if dec.Decode(&perms) != nil || !safePath(p.Cwd) || perms.Network == nil && perms.FileSystem == nil {
			return q, unsupported
		}
		var scope []string
		if perms.Network != nil {
			if !perms.Network.Enabled {
				return q, unsupported
			}
			scope = append(scope, "Network access")
		}
		if f := perms.FileSystem; f != nil {
			n := len(f.Read) + len(f.Write) + len(f.Entries)
			if n == 0 || n > 16 || f.GlobScanMaxDepth != nil {
				return q, unsupported
			}
			for _, entry := range f.Entries {
				if entry.Path.Type != "path" || !safePath(entry.Path.Path) {
					return q, unsupported
				}
				switch entry.Access {
				case "read":
					scope = append(scope, "Read: "+entry.Path.Path)
				case "write":
					scope = append(scope, "Write: "+entry.Path.Path)
				case "deny":
					scope = append(scope, "Deny: "+entry.Path.Path)
				default:
					return q, unsupported
				}
			}
			for _, x := range f.Read {
				if !safePath(x) {
					return q, unsupported
				}
				scope = append(scope, "Read: "+x)
			}
			for _, x := range f.Write {
				if !safePath(x) {
					return q, unsupported
				}
				scope = append(scope, "Write: "+x)
			}
		}
		// Return the original validated profile, never synthesize extra grants.
		q.permission = p.Permissions
		q.title = "Allow for this turn only"
		q.message = p.Cwd + "\n" + strings.Join(scope, "\n")
	case "item/tool/requestUserInput":
		if len(p.Questions) == 0 || len(p.Questions) > 16 {
			return q, unsupported
		}
		if !p.IsBlocking || len(p.Questions) > 1 || p.Questions[0].IsOther {
			seen := map[string]bool{}
			for _, x := range p.Questions {
				if !valid(x.ID) || seen[x.ID] || x.IsSecret || !visible(x.Header) || !validQuestion(x.Question, nil) {
					return q, unsupported
				}
				seen[x.ID] = true
				row := driver.Question{Text: x.Question}
				for _, opt := range x.Options {
					if !visible(opt.Description) {
						return q, unsupported
					}
					row.Options = append(row.Options, opt.Label)
					if opt.Description != "" {
						row.Text += "\n" + opt.Label + ": " + opt.Description
					}
				}
				if !validQuestion(row.Text, row.Options) {
					return q, unsupported
				}
				q.keys = append(q.keys, x.ID)
				q.form = append(q.form, row)
			}
			q.method, q.title = "input", driver.QuestionnaireTitle
			if len(q.form.Payload()) > 16<<10 {
				return q, unsupported
			}
			return q, nil
		}
		x := p.Questions[0]
		if !valid(x.ID) || x.IsSecret || x.IsOther || len(x.Options) > 16 || !visible(x.Header) || x.Question == "" || !visible(x.Question) {
			return q, unsupported
		}
		q.key = x.ID
		q.method = "input"
		q.title = x.Header
		q.message = x.Question
		if len(x.Options) > 0 {
			q.method = "select"
			seen := map[string]bool{}
			for _, o := range x.Options {
				if !valid(o.Label) || !visible(o.Label) || !visible(o.Description) || seen[o.Label] {
					return q, unsupported
				}
				seen[o.Label] = true
				q.options = append(q.options, o.Label)
				if o.Description != "" {
					q.message += "\n" + o.Label + ": " + o.Description
				}
			}
		}
	default:
		return q, unsupported
	}
	if p.Reason != "" {
		q.message += "\n" + p.Reason
	}
	if len(q.message) > 8192 {
		return q, unsupported
	}
	return q, nil
}
