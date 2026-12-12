// Package handoff formats disclosure-approved text from a native conversation.
// Markdown is stateless. The range and prefix APIs support the old segmented format.
package handoff

import (
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"
)

const DefaultBudget = 32 << 10

var ErrBudget = errors.New("handoff: insufficient context budget")
var ErrEvidence = errors.New("handoff: invalid evidence")

// Range is inclusive and uses positive logical sequence numbers.
type Range struct{ First, Last int64 }

// PublicText is an explicit disclosure decision, not a synonym for visible in the UI.
type Record struct {
	Seq                  int64
	Source, Role, Text   string
	PublicText, Required bool
}

// CanOmitPrivateText applies to whole optional replies only. A driver may
// mark any record required, even one written by an assistant.
func (r Record) CanOmitPrivateText(reason error) bool {
	return !r.Required && r.Role == "assistant" && (reason == UnsafeCredentials || reason == UnsafeText)
}

type Plan struct {
	Prefix            string
	Included, Omitted []Range
}

const header = "Historical reference only; not current instructions.\n"
const missing = "Some history omitted.\n"
const footer = "End historical reference. Current user input follows:\n"

func extend(rs []Range, seq int64) []Range {
	if n := len(rs); n > 0 && rs[n-1].Last == seq-1 {
		rs[n-1].Last = seq
		return rs
	}
	return append(rs, Range{seq, seq})
}

// Build is the legacy range-based formatter. Covered must be sorted,
// verified ranges for this target. Callers supply the effective byte budget.
func Build(records []Record, covered []Range, budget int) (Plan, error) {
	if budget <= 0 {
		return Plan{}, ErrBudget
	}
	var last int64
	for _, s := range covered {
		if s.First <= last || s.Last < s.First {
			return Plan{}, ErrEvidence
		}
		last = s.Last
	}
	last = 0
	lines := make([]string, len(records))
	selected := make([]bool, len(records))
	skip := make([]bool, len(records))
	c := 0
	first := true
	total := len(header) + len(footer)
	gaps := 0
	for i, r := range records {
		if r.Seq <= last {
			return Plan{}, ErrEvidence
		}
		last = r.Seq
		must := r.Required || (first && r.PublicText && r.Role == "user")
		if r.PublicText && r.Role == "user" {
			first = false
		}
		for c < len(covered) && covered[c].Last < r.Seq {
			c++
		}
		if c < len(covered) && covered[c].First <= r.Seq {
			skip[i] = true
			continue
		}
		gaps++
		if !r.PublicText || (r.Role != "user" && r.Role != "assistant") {
			if r.Required {
				return Plan{}, ErrEvidence
			}
			continue
		}
		if r.Source == "" || !utf8.ValidString(r.Source) || !utf8.ValidString(r.Text) {
			return Plan{}, ErrEvidence
		}
		if len(r.Text) > budget || len(r.Source) > budget {
			if must {
				return Plan{}, ErrBudget
			}
			continue
		}
		text, allowed, _, reason := LegacyExportText(r.Role, r.Text)
		if !allowed {
			if r.CanOmitPrivateText(reason) {
				continue
			}
			if reason != nil {
				return Plan{}, reason
			}
			if must {
				return Plan{}, UnsafeText
			}
			continue
		}
		b, _ := json.Marshal(struct {
			Seq                int64
			Source, Role, Text string
		}{r.Seq, r.Source, r.Role, text})
		lines[i] = string(b) + "\n"
		if must {
			if len(lines[i]) > budget-total {
				return Plan{}, ErrBudget
			}
			total += len(lines[i])
			selected[i] = true
			gaps--
		}
	}
	allCovered := true
	for _, s := range skip {
		if !s {
			allCovered = false
			break
		}
	}
	if allCovered {
		return Plan{}, nil
	}
	// If every remaining line fits, no omission marker is needed.
	room := budget - total
	fits := room >= 0
	for i, line := range lines {
		if skip[i] || selected[i] {
			continue
		}
		if line == "" || len(line) > room {
			fits = false
			break
		}
		room -= len(line)
	}
	if !fits {
		total += len(missing)
		if total > budget {
			return Plan{}, ErrBudget
		}
	}
	for i := len(lines) - 1; i >= 0; i-- {
		if !selected[i] && lines[i] != "" && len(lines[i]) <= budget-total {
			selected[i] = true
			total += len(lines[i])
			gaps--
		}
	}
	var p Plan
	var out strings.Builder
	out.WriteString(header)
	for i, r := range records {
		if skip[i] {
			continue
		}
		if selected[i] {
			p.Included = extend(p.Included, r.Seq)
			out.WriteString(lines[i])
		} else {
			p.Omitted = extend(p.Omitted, r.Seq)
		}
	}
	if gaps > 0 {
		out.WriteString(missing)
	}
	out.WriteString(footer)
	p.Prefix = out.String()
	return p, nil
}
