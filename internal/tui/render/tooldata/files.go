package tooldata

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/view"
)

// Older daemons only supplied path and diff. An absent kind is a patch with
// unknown operation, never proof of an add or a deletion.
type FileChange struct {
	Path string
	Diff string
	Kind struct {
		Type     string
		MovePath string `json:"move_path"`
	}
}

func FileChanges(raw json.RawMessage) []FileChange {
	var files []FileChange
	if json.Unmarshal(raw, &files) != nil {
		return nil
	}
	return files
}

func (c FileChange) Name(lang i18n.Language) string {
	path := strings.Join(strings.Fields(c.Path), " ")
	if path == "" {
		path = lang.Text("(unknown path)", "（路径未知）")
	}
	switch c.Kind.Type {
	case "add":
		return lang.Text("Add", "新增") + " · " + path
	case "delete":
		return lang.Text("Delete", "删除") + " · " + path
	case "update":
		if dest := strings.Join(strings.Fields(c.Kind.MovePath), " "); dest != "" {
			return lang.Text("Move", "移动") + " · " + path + " → " + dest
		}
		return lang.Text("Update", "修改") + " · " + path
	}
	return path
}

// Codex supplies whole file contents for adds and deletes. A leading plus,
// minus or number in those files belongs to the source. Only updates and
// older kind-less entries are interpreted as patch text.
func (c FileChange) Patch() (diff string, added, removed int) {
	diff = strings.TrimSuffix(strings.ReplaceAll(c.Diff, "\r\n", "\n"), "\n")
	if c.Diff == "" {
		return "", 0, 0
	}
	switch c.Kind.Type {
	case "add":
		return "+" + strings.ReplaceAll(diff, "\n", "\n+"), SourceLineCount(c.Diff), 0
	case "delete":
		return "-" + strings.ReplaceAll(diff, "\n", "\n-"), 0, SourceLineCount(c.Diff)
	case "update":
		if c.Kind.MovePath != "" {
			diff = strings.TrimSuffix(diff, "\n\nMoved to: "+c.Kind.MovePath)
		}
	}
	added, removed = DiffCounts(diff)
	return
}

func DiffCounts(diff string) (added, removed int) {
	for kind := range DiffLines(diff) {
		switch kind {
		case '+':
			added++
		case '-':
			removed++
		}
	}
	return
}

func (c FileChange) Heading(lang i18n.Language) (heading, diff string) {
	diff, added, removed := c.Patch()
	heading = c.Name(lang)
	if added+removed != 0 {
		heading += fmt.Sprintf("  +%d −%d", added, removed)
	}
	return
}

func FileStatus(item view.Item, details map[string]any, lang i18n.Language) string {
	switch {
	case item.Error:
		switch details["status"] {
		case "declined":
			return lang.Text("Declined · proposed changes", "已拒绝 · 拟议变更")
		case "interrupted":
			return lang.Text("Interrupted · completion not confirmed", "已中断 · 未确认完成")
		}
		return lang.Text("Failed · completion not confirmed", "执行失败 · 未确认完成")
	case item.Running:
		return lang.Text("In progress · preview", "进行中 · 预览")
	case !item.HasResult:
		return lang.Text("Completion not confirmed", "未确认完成")
	default:
		return lang.Text("Changes applied", "已应用变更")
	}
}
