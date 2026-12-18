package tui

import (
	"strings"
	"testing"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/require"
)

// The caret may sit anywhere, including right before an @token ("a |@b"),
// which used to slice out of range.
func TestMentionAtEveryCaret(t *testing.T) {
	for _, text := range []string{"", "@", "@a", "a @b", "a @", "x\n@file y", "中 @文 @", "@@"} {
		n := len([]rune(text))
		for cursor := -1; cursor <= n+1; cursor++ {
			start, query, ok := mention(text, cursor)
			require.Thatf(t, !(ok && (start < 0 || start >= n || []rune(text)[start] != '@' || len([]rune(query)) > n)), "mention(%q, %d) = %d, %q", text, cursor, start, query)
		}
	}
	if _, _, ok := mention("a @b", 2); ok {
		t.Fatal("caret before the token is not inside it")
	}
	if start, query, ok := mention("a @bc", 4); !ok || start != 2 || query != "b" {
		t.Fatal(start, query, ok)
	}
}

func TestHoldingRightAcrossMention(t *testing.T) {
	m, d := modelFixture(t)
	focusLive(t, m, d, "a")
	typeText(t, m, "see @file now")
	for range 20 {
		m.update(key(tea.KeyLeft))
	}
	for range 20 {
		m.update(key(tea.KeyRight))
	}
	got := m.cur.editor.Value()
	require.That(t, got == "see @file now", got)
}

func BenchmarkMentionLongDraft(b *testing.B) {
	text := strings.Repeat("背景 🌱\n", 10000) + "see @src/main.go"
	cursor := utf8.RuneCountInString(text)
	for b.Loop() {
		if _, q, ok := mention(text, cursor); !ok || q != "src/main.go" {
			b.Fatal(q)
		}
	}
}
