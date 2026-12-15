package driver

import (
	"cmp"
	"container/list"
	"context"
	"strings"
	"sync"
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

// CachedTitleReader answers from memory only. The request's Modified is the
// catalog activity; a miss means ReadTitles must verify the native version.
type CachedTitleReader interface {
	TitleReader
	CachedTitle(TitleRequest) (Title, bool)
}

const titleCacheLimit = 16384

// TitleCache keeps one verified version per native session in memory, with
// least-recently-used eviction. The native adapter supplies the identity and
// exact version; it is never persisted.
type TitleCache struct {
	mu      sync.Mutex
	limit   int
	entries map[NativeKey]*list.Element
	order   list.List
}
type titleEntry struct {
	key           NativeKey
	cwd           string
	version, size int64 // exact native version
	indexed       int64 // catalog activity last verified against it
	title         Title
}

// Get returns a title cached for the exact native version and records the
// request's catalog activity as verified against that version.
func (c *TitleCache) Get(req TitleRequest, version, size int64) (Title, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.entries[req.Key]
	if !ok {
		return Title{}, false
	}
	e := el.Value.(*titleEntry)
	if e.cwd != req.CWD || e.version != version || e.size != size {
		return Title{}, false
	}
	e.indexed = req.Modified
	c.order.MoveToFront(el)
	return e.title, true
}

// Cached matches only the catalog activity, without native I/O.
func (c *TitleCache) Cached(req TitleRequest) (Title, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.entries[req.Key]
	if !ok {
		return Title{}, false
	}
	e := el.Value.(*titleEntry)
	if e.cwd != req.CWD || e.indexed != req.Modified {
		return Title{}, false
	}
	c.order.MoveToFront(el)
	return e.title, true
}

// Forget drops a session's cached title, e.g. after a rename or file change.
func (c *TitleCache) Forget(key NativeKey) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.entries[key]; ok {
		c.order.Remove(el)
		delete(c.entries, key)
	}
}

// Put replaces any older version of the session and evicts the least
// recently used sessions beyond the limit.
func (c *TitleCache) Put(req TitleRequest, version, size int64, t Title) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := &titleEntry{req.Key, req.CWD, version, size, req.Modified, t}
	if el, ok := c.entries[req.Key]; ok {
		el.Value = e
		c.order.MoveToFront(el)
		return
	}
	if c.entries == nil {
		c.entries = make(map[NativeKey]*list.Element)
	}
	c.entries[req.Key] = c.order.PushFront(e)
	limit := cmp.Or(c.limit, titleCacheLimit)
	for len(c.entries) > limit {
		old := c.order.Back()
		c.order.Remove(old)
		delete(c.entries, old.Value.(*titleEntry).key)
	}
}
