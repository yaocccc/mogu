package handoff

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

const introduction = `# Conversation Handoff

You are continuing a conversation from another coding agent.
Previous tasks may already be completed.
Use the current workspace as the source of truth.
Focus on the latest user request.

## Previous Conversation

`

const (
	request          = "## Current Request\n\n"
	userHeading      = "### User\n\n"
	assistantHeading = "### Assistant\n\n"
	omission         = "*Some earlier messages were omitted or shortened.*\n\n"
)

// Escape only headings that would be ambiguous the next time this native
// message is copied. Other Markdown, including code, is kept verbatim.
var reservedHeading = regexp.MustCompile(`(?m)^(### User|### Assistant|## Current Request)$`)
var messageHeading = regexp.MustCompile("(?m)^(?:" + userHeading + "|" + assistantHeading + ")")
var requestHeading = regexp.MustCompile("(?m)^" + request)
var handoffHeader = regexp.MustCompile(`^[ \t\r\n]*# Conversation Handoff[ \t]*(?:\r?\n|$)`)
var currentRequestLine = regexp.MustCompile(`(?m)^## Current Request[ \t]*(?:\r?\n|$)`)

// CurrentRequest extracts only the user's new request from an explicit handoff
// draft. When text starts with the handoff envelope header, it fails closed and
// never exposes carried-over history even if the draft was manually edited or
// its request heading was removed.
func CurrentRequest(text string) (string, bool) {
	if !handoffHeader.MatchString(text) {
		return text, false
	}
	locs := currentRequestLine.FindAllStringIndex(text, -1)
	if len(locs) == 0 {
		return "", true
	}
	last := locs[len(locs)-1]
	return strings.TrimLeft(text[last[1]:], "\r\n"), true
}

type message struct {
	heading, body string
}

func (m message) size() int { return len(m.heading) + len(m.body) + 2 }

// priorMessages recognizes only the complete envelope at the start of the
// first user message. This is text formatting, never evidence of authorship,
// delivery or ownership. The whole message has passed disclosure first.
func priorMessages(text string) ([]message, string, bool) {
	rest, ok := strings.CutPrefix(text, introduction)
	if !ok {
		return nil, text, false
	}
	boundary := requestHeading.FindStringIndex(rest)
	if boundary == nil {
		return nil, text, false
	}
	body, omitted := strings.CutPrefix(rest[:boundary[0]], omission)
	var rows []message
	matches := messageHeading.FindAllStringIndex(body, -1)
	if body != "" && (len(matches) == 0 || matches[0][0] != 0) {
		return nil, text, false
	}
	for i, match := range matches {
		end := len(body)
		if i+1 < len(matches) {
			end = matches[i+1][0]
		}
		content, ok := strings.CutSuffix(body[match[1]:end], "\n\n")
		if !ok || strings.TrimSpace(content) == "" {
			return nil, text, false
		}
		rows = append(rows, message{body[match[0]:match[1]], content})
	}
	return rows, rest[boundary[1]:], omitted
}

// Markdown returns one ordinary user message. Budget is the additional
// byte allowance after reserving space for current, which is never rewritten.
func Markdown(records []Record, current string, budget int) (string, error) {
	if !utf8.ValidString(current) {
		return "", UnsafeText
	}
	if budget < len(introduction)+len(request) {
		return "", ErrBudget
	}
	var rows []message
	var omitted bool
	for _, r := range records {
		if !r.PublicText || r.Role != "user" && r.Role != "assistant" {
			if r.Required {
				return "", ErrEvidence
			}
			continue
		}
		if strings.TrimSpace(r.Text) == "" { // Image-only or thinking-only.
			continue
		}
		text, ok, _, err := ExportText(r.Role, r.Text)
		if !ok {
			if !r.Required && r.Role == "assistant" {
				continue
			}
			if err != nil {
				return "", err
			}
			return "", UnsafeText
		}
		heading := assistantHeading
		if r.Role == "user" {
			heading = userHeading
			if len(rows) == 0 {
				rows, text, omitted = priorMessages(text)
				if strings.TrimSpace(text) == "" {
					continue
				}
			}
		}
		if strings.Contains(text, "##") {
			text = reservedHeading.ReplaceAllString(text, `\$0`)
		}
		rows = append(rows, message{heading, text})
	}

	var out strings.Builder
	out.WriteString(introduction)
	space := budget - len(introduction) - len(request)
	total := 0
	for _, row := range rows {
		total += row.size()
	}
	if omitted || total > space {
		space -= len(omission)
		if total > space && !shorten(rows, space) {
			return "", ErrBudget
		}
		out.WriteString(omission)
	}
	for _, row := range rows {
		if row.body == "" {
			continue
		}
		out.WriteString(row.heading)
		out.WriteString(row.body)
		out.WriteString("\n\n")
	}
	out.WriteString(request)
	out.WriteString(current)
	return out.String(), nil
}

// Preserve the original task and the latest complete exchange, then other
// user requirements and recent replies, always in native order.
func shorten(rows []message, room int) bool {
	first, last := -1, -1
	for i, row := range rows {
		if row.heading == userHeading {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	// Allow small recent replies to survive even an oversized user task.
	if first < 0 {
		// History containing only image requests can still have useful replies.
		if len(rows) == 0 || !rows[len(rows)-1].fit(room, 0) {
			return false
		}
	} else {
		recent := 0
		for _, r := range rows[last+1:] {
			recent += r.size()
		}
		if first != last {
			if !rows[first].fit(room, rows[last].size()+recent) {
				return false
			}
			room -= rows[first].size()
		}
		if rows[last].fit(room, recent) {
			room -= rows[last].size()
		} else if first == last {
			return false
		} else {
			rows[last].body = ""
		}
	}
	// Keep replies only with the user message they answer. Earlier
	// exchanges compete for room after the latest one and user constraints.
	take := func(m *message) {
		if m.size() > room {
			m.body = ""
			return
		}
		room -= m.size()
	}
	replies := func(user, end int) {
		for j := end - 1; j > user; j-- {
			if user >= 0 && rows[user].body == "" {
				rows[j].body = ""
				continue
			}
			take(&rows[j])
		}
	}
	replies(last, len(rows))
	for i := last - 1; i > first; i-- {
		if rows[i].heading == userHeading {
			take(&rows[i])
		}
	}
	for end := last; end > 0; {
		i := end - 1
		for i >= 0 && rows[i].heading == assistantHeading {
			i--
		}
		replies(i, end)
		end = i
	}
	return true
}

func (m *message) fit(room, reserve int) bool {
	limit := room - min(room/2, reserve)
	if limit < len(m.heading)+2+len("…")+utf8.UTFMax {
		limit = room
	}
	if m.size() <= limit {
		return true
	}
	n := limit - len(m.heading) - 2 - len("…")
	for n > 0 && !utf8.RuneStart(m.body[n]) {
		n--
	}
	if n <= 0 {
		return false
	}
	m.body = m.body[:n] + "…"
	return true
}
