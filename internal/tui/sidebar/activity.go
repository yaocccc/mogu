package sidebar

import (
	"strings"

	"github.com/yaocccc/mogu/internal/proto"
)

// RunningStatus describes the session itself, even if it is archived.
func RunningStatus(s proto.SessionInfo) string {
	switch {
	case s.Status == proto.StatusWaiting:
		return "input"
	case s.Status == proto.StatusWorking || s.Phase == proto.PhaseStarting:
		return "working"
	}
	return ""
}

// VisibleStatus hides archived work except for a child's pending request.
func VisibleStatus(s proto.SessionInfo) string {
	if s.Hidden && (s.DelegatedBy == "" || s.Status != proto.StatusWaiting) {
		return ""
	}
	return RunningStatus(s)
}

// Activity is a row's effective status, independent of the parent's own
// tab and any connection error displayed over it.
type Activity struct {
	Status       string
	WaitingChild string
}

func (a Activity) Active() bool { return a.Status == "working" || a.Status == "input" }

// AddChild folds visible activity in discovery order. A child contributes
// only a status and the first pending target, never the parent's metadata.
func (a *Activity) AddChild(id, status string) {
	if status == "input" && a.WaitingChild == "" {
		a.WaitingChild = id
	}
	if status != "" && a.Status != "input" {
		a.Status = status
	}
}

// ReplyModified counts a completed assistant reply toward the displayed
// age, not the send order. Stop at a later user message or error.
func ReplyModified(s *proto.Snapshot) int64 {
	meta := &s.Meta
	w := meta.Working
	if w.Active || w.LineOnly || w.Ended.IsZero() || meta.Phase == proto.PhaseFailed ||
		meta.Status == proto.StatusWorking || meta.Status == proto.StatusWaiting || meta.Status == proto.StatusError {
		return meta.Modified
	}
	for j := len(s.Items) - 1; j >= 0; j-- {
		item := &s.Items[j]
		if item.Role == "user" || item.Error {
			break
		}
		if item.Role == "assistant" && (strings.TrimSpace(item.Text) != "" || item.DeferredBytes > 0 || len(item.Images) > 0) {
			return max(meta.Modified, w.Ended.UnixMilli())
		}
	}
	return meta.Modified
}
