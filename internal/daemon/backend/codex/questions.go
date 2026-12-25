package codex

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex/native"
	"github.com/yaocccc/mogu/internal/daemon/backend/questionnaire"
)

// A native request is converted to one exact, explicitly scoped decision. Ignore
// no security-relevant payload we do not understand: refuse that request.
var unsupported = errors.New("unsupported Codex interaction")

type userInputSpec struct {
	ids   []string
	items []questionnaire.Item
}

func (u *userInputSpec) newForm() *questionnaire.Form {
	return questionnaire.NewForm(u.items, u.validateAnswers)
}

func (u *userInputSpec) validateAnswers(answers [][]string) error {
	if len(answers) != len(u.ids) {
		return fmt.Errorf("expected %d answers", len(u.ids))
	}
	for i, vals := range answers {
		if len(vals) != 1 || strings.TrimSpace(vals[0]) == "" {
			return fmt.Errorf("question %d requires an answer", i+1)
		}
		if len(vals[0]) > 8192 {
			return fmt.Errorf("answer %d exceeds 8192 bytes", i+1)
		}
	}
	data, err := json.Marshal(u.encodeAnswers(answers))
	if err != nil || len(data) > 64<<10 {
		return errors.New("answers exceed 65536 bytes")
	}
	return nil
}

func (u *userInputSpec) encodeAnswers(answers [][]string) map[string]any {
	out := make(map[string]any, len(u.ids))
	for i, id := range u.ids {
		if i < len(answers) && len(answers[i]) > 0 {
			out[id] = map[string]any{"answers": slices.Clone(answers[i])}
		}
	}
	return out
}

type asyncQuestion struct {
	Title   string
	Options []string
}

type asyncInputSpec struct {
	titles []string
	items  []questionnaire.Item
}

func (a *asyncInputSpec) newForm() *questionnaire.Form {
	return questionnaire.NewForm(a.items, a.validateAnswers)
}

func (a *asyncInputSpec) newFormWithDraft(draft []string) *questionnaire.Form {
	items := slices.Clone(a.items)
	if len(items) == 1 && len(draft) > 0 {
		items[0].Default = slices.Clone(draft)
	}
	return questionnaire.NewForm(items, a.validateAnswers)
}

func (a *asyncInputSpec) validateAnswers(answers [][]string) error {
	if len(answers) != len(a.titles) {
		return fmt.Errorf("expected %d answers", len(a.titles))
	}
	for i, vals := range answers {
		if len(vals) != 1 || strings.TrimSpace(vals[0]) == "" {
			return fmt.Errorf("question %d requires an answer", i+1)
		}
		if len(vals[0]) > 8192 {
			return fmt.Errorf("answer %d exceeds 8192 bytes", i+1)
		}
	}
	if len(a.formatAnswers(answers)) > 64<<10 {
		return errors.New("answers exceed 65536 bytes")
	}
	return nil
}

func (a *asyncInputSpec) formatAnswers(answers [][]string) string {
	var parts []string
	for i, title := range a.titles {
		if i >= len(answers) || len(answers[i]) == 0 {
			continue
		}
		prompt := title
		if len(a.titles) > 1 {
			prompt = fmt.Sprintf("%d. %s", i+1, title)
		}
		parts = append(parts, quoteQuestion(prompt)+"\n\n"+answers[i][0])
	}
	return strings.Join(parts, "\n\n")
}

func quoteQuestion(q string) string {
	lines := strings.Split(q, "\n")
	for i, line := range lines {
		if line == "" {
			lines[i] = ">"
		} else {
			lines[i] = "> " + line
		}
	}
	return strings.Join(lines, "\n")
}

func parseAsyncQuestions(raw []asyncQuestion) (*asyncInputSpec, error) {
	if len(raw) == 0 || len(raw) > 16 {
		return nil, unsupported
	}
	spec := &asyncInputSpec{
		titles: make([]string, 0, len(raw)),
		items:  make([]questionnaire.Item, 0, len(raw)),
	}
	for _, x := range raw {
		if strings.TrimSpace(x.Title) == "" || !validQuestionText(x.Title, 4096, true) || len(x.Options) > 16 {
			return nil, unsupported
		}
		title := strings.TrimSpace(questionnaire.QuestionText(x.Title))
		if title == "" {
			return nil, unsupported
		}
		item := questionnaire.Item{Text: title}
		seenOpt := make(map[string]struct{}, len(x.Options))
		for _, opt := range x.Options {
			if strings.TrimSpace(opt) == "" || !validQuestionText(opt, 1024, false) {
				return nil, unsupported
			}
			disp := questionnaire.AnswerLabel(opt)
			if disp == "" {
				return nil, unsupported
			}
			if _, dup := seenOpt[disp]; dup {
				return nil, unsupported
			}
			seenOpt[disp] = struct{}{}
			item.Options = append(item.Options, questionnaire.Option{
				Value: opt,
				Label: opt,
			})
		}
		spec.titles = append(spec.titles, title)
		spec.items = append(spec.items, item)
	}
	return spec, nil
}

type question struct {
	method, title, message string
	deny                   string // native command denial
	options                []string
	permission             any
	mcp                    *mcpCall
	userInput              *userInputSpec
}
type params struct {
	ThreadID, TurnID, ItemID, Command, Cwd, GrantRoot, Reason, EnvironmentID string
	Kind, NetworkApprovalContext                                             json.RawMessage
	Permissions, AvailableDecisions                                          json.RawMessage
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

func visible(s string) bool {
	return len(s) <= 4096 && !sensitive.MatchString(s) && strings.IndexFunc(s, func(c rune) bool { return unicode.IsControl(c) || unicode.In(c, unicode.Cf) }) < 0
}

func validQuestionText(s string, limit int, multiline bool) bool {
	if len(s) > limit || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if multiline && (r == '\n' || r == '\r' || r == '\t') {
			continue
		}
		if unicode.IsControl(r) || r >= '\u202a' && r <= '\u202e' || r >= '\u2066' && r <= '\u2069' {
			return false
		}
	}
	return true
}
func safePath(s string) bool { return visiblePath(s) && filepath.IsAbs(s) && filepath.Clean(s) == s }

// Check path components separately: a deep directory is not one long token.
func visiblePath(s string) bool {
	if len(s) > 4096 {
		return false
	}
	for part := range strings.SplitSeq(s, "/") {
		if !visible(part) {
			return false
		}
	}
	return true
}

// A session grant is never inferred from an amendment or a legacy request.
// Without both a one-time approval and a safe denial we cannot prompt.
func commandDecisions(raw json.RawMessage) (deny string, session bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return "decline", false
	}
	var list []any
	if json.Unmarshal(raw, &list) != nil {
		return "", false
	}
	var accept bool
	for _, decision := range list {
		switch d := decision.(type) {
		case string:
			switch d {
			case "accept":
				accept = true
			case "acceptForSession":
				session = true
			case "decline", "cancel":
				if deny != "decline" {
					deny = d
				}
			}
		case map[string]any: // policy amendments
		default:
			return "", false
		}
	}
	if !accept || deny == "" {
		return "", false
	}
	return deny, session
}

var hostLabel = regexp.MustCompile(`^[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)

// Show only a bare IP or ASCII DNS name, never a URL, wildcard, scoped
// address, internationalized label or ambiguous numeric address.
func approvalHost(host string) bool {
	if host == "" || len(host) > 253 || !visible(host) {
		return false
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.Zone() == ""
	}
	var last string
	for label := range strings.SplitSeq(host, ".") {
		if !hostLabel.MatchString(label) || strings.HasPrefix(strings.ToLower(label), "xn--") {
			return false
		}
		last = label
	}
	return last[0] < '0' || last[0] > '9'
}

func (q *question) commandApproval(p params) error {
	if len(p.Kind) > 0 && string(p.Kind) != "null" && string(p.Kind) != `"command"` {
		return unsupported
	}
	deny, session := commandDecisions(p.AvailableDecisions)
	if deny == "" {
		return unsupported
	}
	q.deny = deny
	scope := "command"
	if raw := p.NetworkApprovalContext; len(raw) > 0 && string(raw) != "null" {
		var network map[string]string
		// Host approvals need an explicit native accept and safe denial;
		// acceptForSession is optional (absent: one-time confirm only).
		if len(p.AvailableDecisions) == 0 || string(p.AvailableDecisions) == "null" || p.Command != "" || p.Cwd != "" || json.Unmarshal(raw, &network) != nil || len(network) != 2 ||
			!approvalHost(network["host"]) || !slices.Contains([]string{"http", "https", "socks5Tcp", "socks5Udp"}, network["protocol"]) {
			return unsupported
		}
		scope = "host"
		q.title = "Allow network access?"
		q.message = "Host: " + network["host"] + "\nProtocol: " + network["protocol"]
	} else {
		if p.Command == "" || !visible(p.Command) || !safePath(p.Cwd) {
			return unsupported
		}
		q.title = "Run command once"
		q.message = p.Cwd + "\n" + p.Command
		if session {
			q.title = "Run command?"
		}
	}
	if session {
		label := "Decline"
		if deny == "cancel" {
			label = "Cancel turn"
		}
		q.method = "select"
		q.options = []string{label, "Allow once", "Allow this " + scope + " for this session"}
	}
	return nil
}

type fileChange = native.FileChange

func fileSummary(changes []fileChange, cwd string) string {
	if len(changes) == 0 || len(changes) > 16 {
		return ""
	}
	var rows []string
	path := func(s string) string {
		if s == "" || !visiblePath(s) || filepath.Clean(s) != s {
			return ""
		}
		if !filepath.IsAbs(s) {
			s = filepath.Join(cwd, s)
		}
		return s
	}
	for _, c := range changes {
		p := path(c.Path)
		if p == "" || !slices.Contains([]string{"add", "delete", "update"}, c.Kind.Type) {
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
	if !valid(p.ThreadID) || !valid(p.TurnID) || !valid(p.ItemID) || !visible(p.Reason) || p.EnvironmentID != "" && p.EnvironmentID != "local" {
		return q, unsupported
	}
	switch method {
	case "item/commandExecution/requestApproval":
		if err := q.commandApproval(p); err != nil {
			return q, err
		}
	case "item/fileChange/requestApproval":
		// Native grantRoot may authorize writes for the remainder of the session.
		if files == "" || p.GrantRoot != "" {
			return q, unsupported
		}
		q.title = "Allow this file change"
		q.message = files
	case "item/permissions/requestApproval":
		var perms permission
		if !decodeStrict(p.Permissions, &perms) || !safePath(p.Cwd) || perms.Network == nil && perms.FileSystem == nil {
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
			labels := map[string]string{"read": "Read: ", "write": "Write: ", "deny": "Deny: "}
			for _, entry := range f.Entries {
				label := labels[entry.Access]
				if label == "" || entry.Path.Type != "path" || !safePath(entry.Path.Path) {
					return q, unsupported
				}
				scope = append(scope, label+entry.Path.Path)
			}
			for _, access := range []struct {
				label string
				paths []string
			}{{labels["read"], f.Read}, {labels["write"], f.Write}} {
				for _, path := range access.paths {
					if !safePath(path) {
						return q, unsupported
					}
					scope = append(scope, access.label+path)
				}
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
		spec := &userInputSpec{
			ids:   make([]string, 0, len(p.Questions)),
			items: make([]questionnaire.Item, 0, len(p.Questions)),
		}
		seenID := make(map[string]struct{}, len(p.Questions))
		for _, x := range p.Questions {
			if x.IsSecret || !valid(x.ID) || !validQuestionText(x.Header, 128, false) ||
				strings.TrimSpace(x.Question) == "" || !validQuestionText(x.Question, 4096, true) || len(x.Options) > 16 {
				return q, unsupported
			}
			if _, dup := seenID[x.ID]; dup {
				return q, unsupported
			}
			seenID[x.ID] = struct{}{}
			item := questionnaire.Item{
				Text:     strings.TrimSpace(questionnaire.QuestionText(x.Question)),
				Label:    strings.TrimSpace(questionnaire.QuestionText(x.Header)),
				NoCustom: len(x.Options) > 0 && !x.IsOther,
			}
			seenOpt := make(map[string]struct{}, len(x.Options))
			for _, opt := range x.Options {
				if strings.TrimSpace(opt.Label) == "" || !validQuestionText(opt.Label, 1024, false) || !validQuestionText(opt.Description, 1024, true) {
					return q, unsupported
				}
				disp := questionnaire.AnswerLabel(opt.Label)
				if disp == "" {
					return q, unsupported
				}
				if _, dup := seenOpt[disp]; dup {
					return q, unsupported
				}
				seenOpt[disp] = struct{}{}
				item.Options = append(item.Options, questionnaire.Option{
					Value:       opt.Label,
					Label:       opt.Label,
					Description: strings.TrimSpace(questionnaire.QuestionText(opt.Description)),
				})
			}
			spec.ids = append(spec.ids, x.ID)
			spec.items = append(spec.items, item)
		}
		q = question{method: "input", userInput: spec}
		return q, nil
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
