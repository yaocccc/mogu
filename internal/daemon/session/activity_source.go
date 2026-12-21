package session

import (
	"context"
	"crypto/sha256"
	"io"
	"os"
	"time"
)

// ActivitySource exposes a read-only store. Walk visits stable, regular files
// with store-local keys, rechecking identity after the visitor returns. Read
// decodes only the opened version on a cache miss, without retaining content.
type ActivitySource interface {
	Walk(context.Context, func(string, *os.File, os.FileInfo) error) error
	Read(context.Context, string, io.Reader, ActivityRange) (ActivityFile, error)
}

// ToolActivitySource opts in to delegated work under the native reader's
// tool kind. Other sources neither receive a projection nor replay for it.
type ToolActivitySource interface {
	ActivitySource
	ToolActivityKind() string
}

// ActivityRange is fixed for the whole scan, including the tool projection.
type ActivityRange struct {
	Zone         *time.Location
	Start, Today int // inclusive local calendar days
	ToolActivity ToolActivityReader
}

// ActivityKey identifies an event across copies. Legacy keys use a content digest.
type ActivityKey struct {
	Stamp  time.Time // UTC
	Digest [sha256.Size]byte
	Legacy bool
}

type ActivitySample struct {
	Key     ActivityKey
	Day     int
	Content [sha256.Size]byte // optional fallback for copies of ID-less events
	Turn    [sha256.Size]byte // optional stable turn fingerprint across copies
}

type ActivityMessage struct {
	ActivitySample
	Calls          int
	Assistant      bool
	DelegatedTurns *int // nil for an ordinary session message
	Model          string
	Usage          *ActivityUsage
}

// ActivityFile carries only metadata for aggregation. A source must initialize
// FutureDay to math.MaxInt before checking records with InWindow.
type ActivityFile struct {
	Info        os.FileInfo
	ID, CWD     string
	LedgerScope string // optional namespace for durable keys, not the in-memory copy identity
	ParentPath  string // local key only, never opened
	ParentID    string // owner of potentially inherited turns
	Messages    []ActivityMessage
	Prompts     []ActivitySample
	FutureDay   int // earliest omitted future day, or math.MaxInt
}

func ActivityDay(t time.Time) int {
	y, m, d := t.Date()
	return int(time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Unix() / 86400)
}

func (f *ActivityFile) InWindow(day, start, today int) bool {
	if day > today {
		f.FutureDay = min(f.FutureDay, day)
	}
	return day >= start && day <= today
}

func (m ActivityMessage) Keep(start, today int) bool {
	if m.DelegatedTurns != nil {
		return m.Day >= start
	}
	if !m.Assistant {
		return m.Day == today
	}
	return m.Day >= start+(ActivityWeeks-DashboardWeeks)*7
}
