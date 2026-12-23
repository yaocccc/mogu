package codex

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// Called under mu, both on admission and immediately before the native write.
func (b *binding) unnamedLocked() bool {
	return !b.closed && !b.unknown && b.name == "" && (b.hasAlias == nil || !b.hasAlias())
}

// The turn's ACK context expires immediately. Tie the job to the writer
// instead, and copy only a bounded prefix, never the rest of the input.
func (b *binding) startTitleLocked(provider, model, text string) {
	if !b.unnamedLocked() {
		return
	}
	n := min(len(text), 960)
	for n > 0 && n < len(text) && !utf8.RuneStart(text[n]) {
		n--
	}
	text = strings.Clone(strings.TrimSpace(text[:n]))
	if text == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	b.cancelTitle = cancel
	b.titleJob.Go(func() {
		defer cancel()
		name := b.d.generateTitle(ctx, b.cwd, provider, model, text)
		if name == "" || ctx.Err() != nil {
			return
		}
		h, err := b.owned(ctx)
		if err != nil || b.drain(ctx) != nil || b.d.scope.Check(b.src.Key) != nil {
			return
		}
		b.mu.Lock()
		ok := b.unnamedLocked()
		if ok && h.Name == "" {
			// A matching notification can reach the pump before the RPC reply.
			b.pendingTitle = name
		}
		b.mu.Unlock()
		if !ok {
			return
		}
		if h.Name != "" {
			name = h.Name
		} else {
			params := map[string]string{"threadId": b.src.Key.ID, "name": name}
			if _, err := b.c.Call(ctx, "thread/name/set", params, &struct{}{}); err != nil {
				b.mu.Lock()
				b.pendingTitle = ""
				b.mu.Unlock()
				return // a missing reply does not authorize another write
			}
		}
		// Invalidate even if the writer closes before the pump sees the ACK.
		b.d.titles.Forget(b.src.Key)
		b.savedTitle <- name // one job, one buffered result
	})
}

// Only the event pump mutates the live name. A late ACK cannot supersede
// a native notification received while the request was in flight.
func (b *binding) updateName(name string, fallback bool) bool {
	name = driver.DisplayTitle(name, "").Name
	b.mu.Lock()
	// Only a matching echo or the ACK consumes the pending title. Other
	// native renames can arrive in between and must stay authoritative.
	automatic := fallback || name != "" && name == b.pendingTitle
	if automatic {
		b.pendingTitle = ""
	}
	if name == "" || name == b.name || fallback && b.name != "" {
		b.mu.Unlock()
		return true
	}
	b.name = name
	b.mu.Unlock()
	if !fallback {
		b.d.titles.Forget(b.src.Key)
	}
	return b.publish(driver.Event{Kind: driver.NameUpdated, Text: name, FallbackName: automatic})
}
