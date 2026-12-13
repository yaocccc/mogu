package driver

import (
	"context"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

// Titles are optional, read-only display metadata for the requested page.
// They must never be persisted in the logical catalog.
type TitleRequest struct {
	Key      NativeKey
	CWD      string
	Modified int64
}
type Title struct{ Name, FirstMessage string }
type TitleReader interface {
	ReadTitles(context.Context, []TitleRequest) map[NativeKey]Title
}

func titleLine(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, ansi.Strip(s))
	s = strings.Join(strings.Fields(s), " ")
	n := 0
	for i := range s {
		if n == 160 {
			return strings.Clone(s[:i])
		}
		n++
	}
	return strings.Clone(s)
}
func DisplayTitle(name, first string) Title { return Title{titleLine(name), titleLine(first)} }

// The native adapter supplies a verified identity and version. Expire even
// inactive entries so a forgotten prompt doesn't live for the daemon lifetime.
type TitleCache struct {
	mu      sync.Mutex
	entries map[TitleRequest]titleEntry
}
type titleEntry struct {
	size  int64
	title Title
}

func (c *TitleCache) Get(k TitleRequest, size int64) (Title, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[k]
	return e.title, ok && e.size == size
}

// Forget drops all cached versions of a thread after a native rename.
func (c *TitleCache) Forget(key NativeKey) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for req := range c.entries {
		if req.Key == key {
			delete(c.entries, req)
		}
	}
}

func (c *TitleCache) Put(k TitleRequest, size int64, t Title) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[TitleRequest]titleEntry)
		time.AfterFunc(time.Minute, func() { c.mu.Lock(); c.entries = nil; c.mu.Unlock() })
	}
	if len(c.entries) >= 2048 {
		clear(c.entries)
	}
	c.entries[k] = titleEntry{size, t}
}
