package tui

import (
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/view"
)

// ---- UI language ----
//
// The language is a per-Model client preference. m.language is authoritative;
// m.opts.Theme.Language carries it to the renderers, whose caches key on the
// theme, so a change reflows every tab on its next render.

// tr picks the English or Chinese form of Mogu's own UI copy.
func (m *Model) tr(en, zh string) string { return m.opts.Theme.Language.Text(en, zh) }

// setTheme installs a theme (preview, save or restore) without changing the
// UI language.
func (m *Model) setTheme(th config.Theme, name string) {
	th.Language = m.language
	th.MessageStyle = m.opts.Theme.MessageStyle // a client preference, not part of the palette
	m.opts.Theme, m.opts.ThemeName = th, name
	m.invalidateViews()
}

// setLanguage switches the UI language at once; the caller persists it.
func (m *Model) setLanguage(l i18n.Language) {
	if !l.Valid() {
		return
	}
	m.language, m.opts.Theme.Language = l, l
	m.invalidateViews()
}

// setMessageStyle switches the message list style at once; the caller
// persists it. Renderer caches key on the theme, so every tab reflows.
func (m *Model) setMessageStyle(style string) {
	m.opts.Theme.MessageStyle = style
	m.invalidateViews()
}

// syncLanguage restores the instance language on the theme after any code
// replaced the theme wholesale (a theme loaded from disk has none).
func (m *Model) syncLanguage() {
	if m.opts.Theme.Language != m.language {
		m.opts.Theme.Language = m.language
		m.invalidateViews()
	}
}

// invalidateViews makes every tab, open or in the background, render
// again; the tool inspector rebuilds from its theme-keyed cache.
func (m *Model) invalidateViews() {
	for _, t := range m.tabs {
		t.dirty = true
	}
}

// languageName names a language in itself, so either is recognizable.
func languageName(l i18n.Language) string {
	return l.Text("English", "简体中文")
}

// localizedNotice shows a known notice code in the client's language. Plain
// notices, unknown codes and older daemons (no code) keep Message unchanged.
func localizedNotice(v proto.Notify, lang i18n.Language) string {
	if v.Code == "" {
		return v.Message
	}
	var params view.NoticeParams
	if v.Params != nil {
		params = *v.Params
	}
	if text, ok := view.NoticeText(v.Code, params, string(lang)); ok {
		return text
	}
	return v.Message
}
