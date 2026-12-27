// Package inbox projects daemon snapshots into the center column of the Inbox.
package inbox

import (
	"cmp"
	"slices"
	"strings"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/tui/render"
)

// Identity belongs to one daemon and survives a handle being retired.
type Key struct{ Host, ID string }

type Task struct {
	proto.InboxItem
	Key                          Key
	Host, Project, Backend, Icon string
	Root                         string
	Offline                      bool
}

func New(item proto.InboxItem, id, host, project, backend, icon string, offline bool, lang i18n.Language) Task {
	key := Key{id, "logical:" + item.LogicalID}
	if item.LogicalID == "" {
		key.ID = "session:" + item.Session
	}
	item.Title = cmp.Or(render.OneLine(item.Title), lang.Text("Untitled session", "未命名会话"))
	item.Summary = render.OneLine(item.Summary)
	if item.Kind == "working" {
		item.Summary = ""
	}
	return Task{InboxItem: item, Key: key, Host: render.OneLine(host), Project: render.OneLine(project), Backend: render.OneLine(backend), Icon: render.OneLine(icon), Offline: offline}
}

func priority(kind string) int {
	switch kind {
	case "waiting":
		return 0
	case "error":
		return 1
	case "unread":
		return 2
	case "draft":
		return 4
	default:
		return 3
	}
}

func Label(kind string, lang i18n.Language) string {
	switch kind {
	case "waiting":
		return lang.Text("Needs input", "待处理")
	case "error":
		return lang.Text("Errors", "异常")
	case "unread":
		return lang.Text("Needs review", "待查看")
	case "draft":
		return lang.Text("Local drafts", "本地草稿")
	default:
		return lang.Text("In progress", "进行中")
	}
}

const (
	ByStatus = iota
	ByHost
	ByProject
)

type Group struct {
	ID, Title, Kind string
	Count           int
}

// Row is a single terminal line. Summary lines share their task's index.
type Row struct {
	Group   Group
	Index   int // -1 for a heading
	Summary bool
}

type List struct {
	Tasks          []Task
	Rows           []Row
	Host, Query    string
	Mode           int
	Folded         map[string]bool
	Selected       Key
	Cursor, Offset int
}

func (l *List) group(t Task, lang i18n.Language) Group {
	switch l.Mode {
	case ByHost:
		return Group{ID: "host:" + t.Key.Host, Title: t.Host}
	case ByProject:
		return Group{ID: "project:" + t.Key.Host + "\x00" + cmp.Or(t.ProjectCwd, t.Cwd), Title: cmp.Or(t.Root, t.Project, lang.Text("No project", "无项目"))}
	default:
		return Group{ID: t.Kind, Title: Label(t.Kind, lang), Kind: t.Kind}
	}
}

// Replace preserves selection across status and filter changes, and sorts only on
// changes to the lightweight projection (never when a transcript token arrives).
func (l *List) Replace(tasks []Task, lang i18n.Language) {
	term := strings.ToLower(strings.TrimSpace(l.Query))
	l.Tasks = l.Tasks[:0]
	l.Rows = l.Rows[:0]
	seen := make(map[Key]bool)
	for _, t := range tasks {
		if t.Read || t.Key.ID == "session:" || seen[t.Key] || l.Host != "" && t.Key.Host != l.Host {
			continue
		}
		if term != "" && !strings.Contains(strings.ToLower(strings.Join([]string{t.Title, t.Project, t.Cwd, t.Host, t.Backend, t.Summary}, " ")), term) {
			continue
		}
		seen[t.Key] = true
		l.Tasks = append(l.Tasks, t)
	}
	slices.SortFunc(l.Tasks, func(a, b Task) int {
		if l.Mode != ByStatus {
			x, y := l.group(a, lang), l.group(b, lang)
			if x.ID != y.ID {
				return cmp.Or(cmp.Compare(x.Title, y.Title), cmp.Compare(x.ID, y.ID))
			}
		}
		if a.Kind != b.Kind {
			return cmp.Compare(priority(a.Kind), priority(b.Kind))
		}
		order := cmp.Compare(a.At, b.At)
		if a.Kind == "unread" || a.Kind == "error" {
			order = -order
		}
		return cmp.Or(order, cmp.Compare(a.Key.Host, b.Key.Host), cmp.Compare(a.Key.ID, b.Key.ID))
	})
	old := l.Cursor
	l.Cursor = -1
	for i := 0; i < len(l.Tasks); {
		g := l.group(l.Tasks[i], lang)
		end := i + 1
		for end < len(l.Tasks) && l.group(l.Tasks[end], lang).ID == g.ID {
			end++
		}
		g.Count = end - i
		l.Rows = append(l.Rows, Row{Group: g, Index: -1})
		if !l.Folded[g.ID] {
			for j := i; j < end; j++ {
				t := l.Tasks[j]
				if t.Key == l.Selected {
					l.Cursor = len(l.Rows)
				}
				l.Rows = append(l.Rows, Row{Group: g, Index: j})
				if t.Summary != "" {
					l.Rows = append(l.Rows, Row{Group: g, Index: j, Summary: true})
				}
			}
		}
		i = end
	}
	if l.Cursor < 0 {
		l.Selected = Key{}
		for i, r := range l.Rows {
			if r.Index < 0 || r.Summary {
				continue
			}
			l.Select(i)
			if i >= old {
				break
			}
		}
	}
}

func (l *List) Current() *Task {
	if l.Cursor < 0 || l.Cursor >= len(l.Rows) || l.Rows[l.Cursor].Index < 0 {
		return nil
	}
	return &l.Tasks[l.Rows[l.Cursor].Index]
}

func (l *List) Select(i int) {
	if i < 0 || i >= len(l.Rows) || l.Rows[i].Index < 0 {
		return
	}
	if l.Rows[i].Summary {
		i--
	}
	l.Cursor = i
	l.Selected = l.Tasks[l.Rows[i].Index].Key
}

func (t Task) NeedsAttention() bool {
	return t.Kind != "working" && t.Kind != "draft"
}

func (l *List) Move(delta int, attention bool) {
	n := len(l.Rows)
	if n == 0 {
		return
	}
	step := 1
	if delta < 0 {
		step = -1
	}
	for i, d := l.Cursor, 0; d < n; d++ {
		i += step
		if attention {
			i = (i + n) % n
		} else if i < 0 || i >= n {
			return
		}
		r := l.Rows[i]
		if r.Index < 0 || r.Summary || attention && !l.Tasks[r.Index].NeedsAttention() {
			continue
		}
		l.Select(i)
		delta -= step
		if delta == 0 {
			return
		}
	}
}

func (l *List) Reveal(height int) {
	if l.Current() == nil {
		l.Offset = 0
		return
	}
	end := l.Cursor + 1
	if l.Current().Summary != "" {
		end++
	}
	l.Offset = min(l.Cursor, max(0, max(end-height, min(l.Offset, len(l.Rows)-height))))
	if l.Cursor == l.Offset && l.Cursor > 0 && l.Rows[l.Cursor-1].Index < 0 && end-l.Cursor < height {
		l.Offset--
	}
}

func (l *List) Toggle(id string) {
	if l.Folded == nil {
		l.Folded = map[string]bool{}
	}
	if l.Folded[id] {
		delete(l.Folded, id)
	} else {
		l.Folded[id] = true
	}
	l.Cursor = 0
	l.Offset = 0
}
