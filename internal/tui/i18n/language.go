// Package i18n selects Mogu-owned UI copy. Callers supply the two literals
// before formatting in names, paths or other external content.
package i18n

import "strings"

type Language string

const (
	English Language = "en"
	Chinese Language = "zh"
)

func (l Language) Valid() bool { return l == English || l == Chinese }

// Text selects English or simplified Chinese for a UI label.
func (l Language) Text(en, zh string) string {
	if l == Chinese {
		return zh
	}
	return en
}

// Detect follows POSIX message-locale precedence on the client machine.
func Detect(getenv func(string) string) Language {
	for _, k := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if v := strings.ToLower(getenv(k)); v != "" {
			if i := strings.IndexAny(v, "_-.@"); i >= 0 {
				v = v[:i]
			}
			if v == "zh" {
				return Chinese
			}
			return English
		}
	}
	return English
}
