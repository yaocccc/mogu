// Package contextdata defines recorded context estimates and filters private text.
package contextdata

import (
	"regexp"
	"strings"
)

// ContextBreakdown is a read-only estimate from the recorded model context,
// not a provider token count or a description of the current live process.
type ContextBreakdown struct {
	Categories map[string]int `json:"categories"`
	Tools      []ContextTool  `json:"tools,omitempty"`
	Partial    bool           `json:"partial,omitempty"`
}

// ContextTool describes a declaration, never an invocation or its arguments.
type ContextTool struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Tokens      int    `json:"tokens"`
}

// PrivateText reports whether a tool name, model ID or description shown to
// plugins contains an obvious credential, URL, e-mail or network address, or
// a control character. It is a best-effort filter, not a secret scanner;
// callers apply their own length, character set and path rules.
func PrivateText(s string) bool {
	if privateText.MatchString(s) || networkAddress.MatchString(s) {
		return true
	}
	// Long runs are hidden when a separated segment looks like an encoded
	// value, not when they join short words (mcp__server__tool, model names).
	for _, run := range longRun.FindAllString(s, -1) {
		for seg := range strings.FieldsFuncSeq(run, func(r rune) bool { return strings.ContainsRune("-_=+", r) }) {
			if len(seg) >= 32 || len(seg) >= 16 && strings.ContainsAny(seg, "0123456789") {
				return true
			}
		}
	}
	return false
}

var privateText = regexp.MustCompile(`(?i)[\pC\p{Zl}\p{Zp}]|--(?:pass|auth|token|cookie)\b|password|passwd|passphrase|credential|api[ _-]?key|private[ _-]?key|secret|authorization|bearer|\bbasic\s+[\w+=-]{8,}|(?:token|key|pwd|auth|cookie)\s*["']?\s*[:=]|(?:access|refresh)[ _-]?token|ssh-(?:rsa|ed25519)|seed phrase|mnemonic|-----BEGIN|(?:\b|__)(?:sk-|gh[pousr]_|github_pat_|AKIA|xox[baprs]-)[\w-]{6,}|密码|密钥|口令|助记词|凭据|www\.|\b(?:mailto|data|file|https?|wss?|ftp|ssh):|\S@\S`)

var longRun = regexp.MustCompile(`[\w=+-]{32,}`)

// IPv4, host:port (with a dotted host or localhost), bracketed IPv6 and
// unbracketed IPv6 in compressed or full form. Version numbers such as 1.2.3,
// v1.2.3.4 and model tags such as qwen2.5:7b are not addresses.
var networkAddress = regexp.MustCompile(`(?i)\b(?:\d{1,3}\.){3}\d{1,3}\b` +
	`|\b(?:localhost|[\w-]+(?:\.[\w-]+)+):\d{1,5}\b` +
	`|\[[0-9a-f.]*:[0-9a-f.]*:[0-9a-f:.%\w]*\]` +
	`|(?:^|[^\w:.])(?:[0-9a-f]{1,4}(?::[0-9a-f]{1,4})*::(?:[0-9a-f]{1,4}(?::[0-9a-f]{1,4})*)?|::[0-9a-f]{1,4}(?::[0-9a-f]{1,4})*)(?:[^\w:]|$)` +
	`|\b[0-9a-f]{1,4}(?::[0-9a-f]{1,4}){7}\b`)
