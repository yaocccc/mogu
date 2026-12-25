// Package notify provides the standard event payload and an asynchronous
// JSON POST transport. The Lua plugin controls filtering and formatting.
package notify

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"
)

// Version is the notification event schema version.
const Version = 1

// Event is one notification. Optional fields are omitted when the backend
// cannot provide them.
type Event struct {
	Version   int        `json:"version"`
	ID        string     `json:"id"`
	Event     string     `json:"event"`
	Timestamp int64      `json:"timestamp"` // Unix milliseconds
	Source    Source     `json:"source"`
	Backend   string     `json:"backend,omitempty"`
	Session   Session    `json:"session"`
	Model     *Model     `json:"model,omitempty"`
	Turn      *Turn      `json:"turn,omitempty"`
	Questions []Question `json:"questions,omitempty"`
	Approval  *Approval  `json:"approval,omitempty"`
	Error     *Error     `json:"error,omitempty"`
}

type Source struct {
	Name string `json:"name"`
}

type Session struct {
	LogicalID string `json:"logicalId,omitempty"`
	Title     string `json:"title,omitempty"`
	Project   string `json:"project,omitempty"`
	CWD       string `json:"cwd,omitempty"`
}

type Model struct {
	Provider string `json:"provider,omitempty"`
	ID       string `json:"id,omitempty"`
	Thinking string `json:"thinking,omitempty"`
}

type Turn struct {
	Input      string `json:"input,omitempty"`
	Output     string `json:"output,omitempty"`
	DurationMs int64  `json:"durationMs,omitempty"`
}

type Question struct {
	Question    string   `json:"question"`
	Options     []string `json:"options,omitempty"`
	MultiSelect bool     `json:"multiSelect,omitempty"`
}

type Approval struct {
	Type        string `json:"type,omitempty"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
}

type Error struct {
	Type    string `json:"type,omitempty"`
	Message string `json:"message,omitempty"`
}

const (
	// MaxField bounds one text field (user input, final reply, ...).
	MaxField = 32 << 10
	// MaxBody bounds one encoded event or HTTP request body.
	MaxBody = 256 << 10
)

const ellipsis = "…"

// Clip limits s to MaxField bytes of valid UTF-8, marking a cut with an
// ellipsis. A clipped result never shares memory with s.
func Clip(s string) string { return clip(s, MaxField) }

func clip(s string, n int) string {
	if s == "" {
		return ""
	}
	prefix, cut := clipPrefix(s, n)
	if cut {
		return prefix + ellipsis
	}
	return prefix
}

// Inspect only complete runes through the limit. A valid prefix that
// already fills the field cannot be shortened by repairing the suffix.
func clipPrefix(s string, n int) (string, bool) {
	end := min(n, len(s))
	for end < min(len(s), n+utf8.UTFMax-1) && !utf8.RuneStart(s[end]) {
		end++
	}
	if !utf8.ValidString(s[:end]) {
		s = strings.ToValidUTF8(s, "\uFFFD")
	}
	if len(s) <= n {
		return s, false
	}
	cut := max(n-len(ellipsis), 0)
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut], true
}

// Payload creates the standard event delivered to Lua callbacks. It does not
// queue a request: the plugin chooses whether, where and what to post.
func Payload(e Event, hostname string) ([]byte, error) {
	e.Version = Version
	e.ID = newID()
	e.Timestamp = time.Now().UnixMilli()
	e.Source = Source{Name: hostname}
	return encode(e)
}

func newID() string {
	var b [16]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// encode returns e as JSON no larger than MaxBody, shrinking the largest free
// text fields first and dropping trailing questions only as a last resort.
func encode(e Event) ([]byte, error) {
	for n := MaxField; ; {
		if questionsFit(e.Questions, n) {
			candidate := e
			shrink(&candidate, n)
			b, err := json.Marshal(candidate)
			if err != nil || len(b) <= MaxBody {
				return b, err
			}
		}
		switch {
		case n > 128:
			n /= 4
		case len(e.Questions) > 1:
			e.Questions = e.Questions[:len(e.Questions)/2]
		default:
			// One question alone can have an oversized option list.
			if len(e.Questions) == 1 {
				q := e.Questions[0]
				q.Options = nil
				e.Questions = []Question{q}
			}
			shrink(&e, n)
			return json.Marshal(e)
		}
	}
}

// Count a lower bound before copying slices or encoding. JSON escaping,
// punctuation and ellipses can increase it, so the final check is exact.
func questionsFit(qs []Question, n int) bool {
	if len(qs) == 0 {
		return true
	}
	const minimum = len(`{"question":""}`)
	if len(qs) > MaxBody/(minimum+1) {
		return false
	}
	left := MaxBody - len(qs)*minimum - (len(qs) - 1)
	optMax := min(n, 1<<10)
	for _, q := range qs {
		if q.MultiSelect {
			left -= len(`,"multiSelect":true`)
		}
		if left < 0 {
			return false
		}
		capQ := min(n, left+len(ellipsis)+1)
		text, cut := clipPrefix(q.Question, capQ)
		left -= len(text)
		if cut {
			left -= len(ellipsis)
		}
		if left < 0 {
			return false
		}
		if len(q.Options) > 0 {
			left -= len(`,"options":[]`)
			// Two quotes and a comma between options.
			if left < 0 || len(q.Options) > (left+1)/3 {
				return false
			}
			left -= len(q.Options)*3 - 1
			for _, s := range q.Options {
				capO := min(optMax, left+len(ellipsis)+1)
				opt, optCut := clipPrefix(s, capO)
				left -= len(opt)
				if optCut {
					left -= len(ellipsis)
				}
				if left < 0 {
					return false
				}
			}
		}
	}
	return true
}

func shrink(e *Event, n int) {
	small := min(n, 1<<10) // identifiers and titles are never large
	e.ID, e.Event, e.Backend = clip(e.ID, small), clip(e.Event, small), clip(e.Backend, small)
	e.Source.Name = clip(e.Source.Name, small)
	s := &e.Session
	s.LogicalID, s.Title, s.Project, s.CWD = clip(s.LogicalID, small), clip(s.Title, small), clip(s.Project, small), clip(s.CWD, small)
	if m := e.Model; m != nil {
		e.Model = &Model{Provider: clip(m.Provider, small), ID: clip(m.ID, small), Thinking: clip(m.Thinking, small)}
	}
	if t := e.Turn; t != nil {
		e.Turn = &Turn{Input: clip(t.Input, n), Output: clip(t.Output, n), DurationMs: t.DurationMs}
	}
	if a := e.Approval; a != nil {
		e.Approval = &Approval{Type: clip(a.Type, small), Title: clip(a.Title, small), Description: clip(a.Description, n)}
	}
	if x := e.Error; x != nil {
		e.Error = &Error{Type: clip(x.Type, small), Message: clip(x.Message, n)}
	}
	if len(e.Questions) > 0 {
		qs := make([]Question, len(e.Questions))
		for i, q := range e.Questions {
			qs[i] = Question{Question: clip(q.Question, n), MultiSelect: q.MultiSelect}
			if len(q.Options) > 0 {
				qs[i].Options = make([]string, len(q.Options))
				for j, o := range q.Options {
					qs[i].Options[j] = clip(o, small)
				}
			}
		}
		e.Questions = qs
	}
}
