package tui

import (
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
)

type resumeSearch struct{ version uint64 }

func resumeEdited(m *Model, p *popup) tea.Cmd {
	if !m.logical || p.resumeLegacy {
		return nil
	}
	// Invalidate the previous query immediately, not when the timer fires.
	m.popupVersion++
	p.version = m.popupVersion
	p.resumePages, p.nextPage = nil, ""
	p.resumeBusy, p.resumeDirty, p.resumeRestart = true, false, false
	p.options = []option{{label: m.tr("Searching…", "搜索中…"), disabled: true}}
	p.help = m.resumeHint(p)
	msg := resumeSearch{p.version}
	return tea.Tick(180*time.Millisecond, func(time.Time) tea.Msg { return msg })
}

// resumeAhead is how close to the last loaded row downward navigation
// must come before the next page is requested.
const resumeAhead = 3

// resumeScrolled fetches the next page after moving down near the end of the
// loaded rows. A request in flight absorbs further scrolling; nothing is
// queued, so repeated wheel events cannot chain several pages.
func (m *Model) resumeScrolled(p *popup, delta int) tea.Cmd {
	if delta <= 0 || p == nil || p.tag != "resume" || p.nextPage == "" || p.resumeBusy || p.selected < len(p.visible())-resumeAhead {
		return nil
	}
	if n := len(p.resumePages); n > 0 && p.resumePages[n-1].waiting {
		return nil
	}
	p.resumeScanned, p.resumeRestart = nil, false
	return m.resumePage(p, p.nextPage)
}

// A change event can be a title update for a different client. Revalidate
// the last cursor rather than losing the user's place or replaying every
// page. A changed membership invalidates that cursor (list_changed).
func (m *Model) refreshChangedResume() tea.Cmd {
	p := m.findPopup("resume")
	if p == nil || !p.resumeDirty || p.resumeBusy {
		return nil
	}
	p.resumeDirty = false
	if len(p.resumePages) == 0 {
		return m.refreshResume()
	}
	m.popupVersion++
	p.version = m.popupVersion
	return m.resumePage(p, p.resumePages[len(p.resumePages)-1].cursor)
}

// Replace a refreshed page in place. Only revisit earlier pages that still
// lack titles; a query's pending flag covers its entire search scope.
func (p *popup) mergeResumePage(cursor string, v proto.SessionsListResult, options []option) int {
	at := slices.IndexFunc(p.resumePages, func(page sessionPage) bool { return page.cursor == cursor })
	waiting := waitingForTitles(v)
	if waiting {
		// Keep the cursor so sessions.changed can retry it, but expose
		// neither the incomplete options nor a route to a further page.
		options, v.Next = nil, cursor
	}
	if at < 0 {
		if cursor == "" {
			p.options = nil
		}
		p.resumePages = append(p.resumePages, sessionPage{cursor: cursor, start: len(p.options), pending: v.TitlesPending, waiting: waiting})
		p.options = append(p.options, options...)
		p.nextPage = v.Next
		return -1
	}
	page := &p.resumePages[at]
	page.pending, page.waiting = v.TitlesPending, waiting
	end := page.start + len(options)
	if at+1 < len(p.resumePages) && p.resumePages[at+1].cursor == v.Next && p.resumePages[at+1].start == end {
		copy(p.options[page.start:end], options)
	} else {
		p.resumePages = p.resumePages[:at+1]
		p.options = append(p.options[:page.start], options...)
		p.nextPage = v.Next
	}
	if !v.TitlesPending || strings.TrimSpace(p.edit.Value()) == "" {
		for i := at - 1; i >= 0; i-- {
			if p.resumePages[i].pending {
				return i
			}
		}
	}
	return -1
}
