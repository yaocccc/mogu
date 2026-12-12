package handoff

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Reason is a body-free machine code, not a claim to recognize arbitrary secrets.
type Reason string

func (r Reason) Error() string { return string(r) }

const (
	UnsafeCredentials Reason = "handoff_credential_material"
	UnsafeText        Reason = "handoff_unextractable_text"
)

// Redact only an unambiguous standalone literal. Fail closed on quoting,
// expansion, compound shell syntax, keys and opaque material.
var flag = regexp.MustCompile(`(?:^|[[:space:]])-(?:p|a)(?:[[:space:]]+|=)`)
var literal = regexp.MustCompile(`^[A-Za-z0-9_.-]+(?:[[:space:]]|$)`)
var curlCommand = regexp.MustCompile(`\bcurl(?:\.exe)?['"]?(?:[ \t]|\\\r?\n)`)

// Only skip curl short options which take no operand. For example -Auser
// supplies a user-agent, whereas -sSu supplies credentials.
var basicFlag = regexp.MustCompile(`^(?:--user(?:=|$)|-[012346aBfgGIijkJlLMnNOpqRsSvVZ:#]*u)`)
var optionQuotes = strings.NewReplacer("'", "", `"`, "", `\`, "")
var basicPair = regexp.MustCompile(`^[A-Za-z0-9_.-]+:([A-Za-z0-9_.-]+)$`)
var urlAuthority = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)[^/[:space:]?#]+`)
var urlUser = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9+.-]*://)[A-Za-z0-9_.-]+:([A-Za-z0-9_.-]+)@([A-Za-z0-9.-]+(?::[0-9]+)?)$`)

// A copied Mogu receipt contains a 128-bit operation ID. Remove it only in
// the UI's labelled position. An unlabelled opaque value still blocks export.
var receiptID = regexp.MustCompile(`(?m)(·[ \t]+)[0-9a-f]{32}([ \t]+(?:查询回执|Check receipt)[ \t]*\r?$)`)

// The literal error code can itself occur in a bug report. Recognize only
// a standalone diagnostic, never a longer identifier or an assignment.
var credentialDiagnostic = regexp.MustCompile("(?m)(^|[ \\t：:`（(])" + string(UnsafeCredentials) + "($|[ \\t\\r`。！？，,.;）)])")

var sensitive = regexp.MustCompile(`(?i)(--(?:pass|auth|token|cookie)\b|password|passphrase|passwd|credential|api[ _-]?key|private[ _-]?key|secret|authorization|bearer|\b(?:[\w-]*[_-])?(?:token|key|pwd|auth)\s*[:=]|access[ _-]?token|refresh[ _-]?token|session[ _-]?cookie|ssh-(?:rsa|ed25519)|seed phrase|mnemonic|-----BEGIN|://[^\s/]+@|[A-Za-z0-9+/=_-]{32,}|\b(?:sk-|gh[pousr]_|xox[baprs]-)|(?:^|\s)-(?:p|a)[^\s=]+|密码|密钥|口令|助记词|凭据)`)

// Bound one shell argument without evaluating it. In particular the colon
// in a later, unrelated URL is not evidence that a quoted username is a
// password. A compound user:password argument still fails basicPair.
func argEnd(s string) int {
	var quote rune
	escape := false
	for i, c := range s {
		switch {
		case escape:
			escape = false
		case c == '\\' && quote != '\'':
			escape = true
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
		case strings.ContainsRune(" \t\r\n;&|", c):
			return i
		}
	}
	return len(s)
}

func curlSpace(s string, pos int) int {
	for {
		pos += len(s[pos:]) - len(strings.TrimLeft(s[pos:], " \t"))
		switch {
		case strings.HasPrefix(s[pos:], "\\\n"):
			pos += 2
		case strings.HasPrefix(s[pos:], "\\\r\n"):
			pos += 3
		default:
			return pos
		}
	}
}

// Inspect curl arguments, stopping at command boundaries. Never execute or
// expand history. A quoted option or compound credential is not a literal.
func redactCurl(s string, removed *[]string) (string, error) {
	var b strings.Builder
	copied := 0
	for pos := 0; pos < len(s); {
		loc := curlCommand.FindStringIndex(s[pos:])
		if loc == nil {
			break
		}
		pos += loc[1]
		for pos < len(s) {
			pos = curlSpace(s, pos)
			n := argEnd(s[pos:])
			if n == 0 {
				break
			}
			word := s[pos : pos+n]
			flag := basicFlag.FindStringIndex(word)
			if flag == nil {
				if strings.ContainsAny(word, `'"\`) && basicFlag.MatchString(optionQuotes.Replace(word)) {
					return "", UnsafeCredentials
				}
				pos += n
				continue
			}
			pos = curlSpace(s, pos+flag[1])
			n = argEnd(s[pos:])
			arg := s[pos : pos+n]
			if n == 0 || strings.ContainsAny(arg, "\\$`") || basicFlag.MatchString(arg) {
				return "", UnsafeCredentials
			}
			if strings.Contains(arg, ":") {
				m := basicPair.FindStringSubmatch(arg)
				if m == nil || len(*removed) >= 32 || pos+n < len(s) && strings.ContainsRune(";&|", rune(s[pos+n])) {
					return "", UnsafeCredentials
				}
				*removed = append(*removed, m[1])
				b.WriteString(s[copied:pos])
				b.WriteString("[redacted]")
				copied = pos + n
			}
			pos += n
		}
	}
	if copied == 0 {
		return s, nil
	}
	b.WriteString(s[copied:])
	return b.String(), nil
}

// ExportText classifies verified message text, independent of the byte budget.
// Both adapters use this policy; Build applies it again at serialization time
// so a redactable value never appears in a serialized historical record.
func ExportText(role, value string) (text string, allowed, required bool, err error) {
	if role != "user" && role != "assistant" {
		return "", false, false, nil
	}
	// A failed disclosure check forbids exporting this record. It does
	// not make an otherwise optional assistant reply a required constraint.
	required = role == "user"
	// Omit verbose assistant logs and fenced code in full before inspecting
	// export candidates. Nothing from these records enters the prefix.
	if !required && (strings.Contains(value, "```") || strings.Count(value, "\n") >= 8) {
		return "", false, false, nil
	}
	if strings.TrimSpace(value) == "" || !utf8.ValidString(value) || strings.ContainsFunc(value, func(c rune) bool {
		return unicode.Is(unicode.Cf, c) || unicode.IsControl(c) && c != '\n' && c != '\r' && c != '\t'
	}) {
		return "", false, required, UnsafeText
	}
	var removed []string
	// Only redact complete plain literals. Do not interpret shell quoting,
	// expansions or compounds; their password boundary is not authenticated.
	if strings.Contains(value, "://") {
		value = urlAuthority.ReplaceAllStringFunc(value, func(s string) string {
			m := urlUser.FindStringSubmatch(s)
			if m == nil || len(removed) >= 32 {
				return s
			} // sensitive rejects residual userinfo
			removed = append(removed, m[2])
			return m[1] + m[3]
		})
	}
	value, err = redactCurl(value, &removed)
	if err != nil {
		return "", false, required, err
	}
	if strings.Contains(value, "查询回执") || strings.Contains(value, "Check receipt") {
		value = receiptID.ReplaceAllString(value, "${1}[redacted]${2}")
	}
	check := value
	if strings.Contains(check, string(UnsafeCredentials)) {
		check = credentialDiagnostic.ReplaceAllString(check, "${1}handoff_error${2}")
	}
	if sensitive.MatchString(check) {
		return "", false, required, UnsafeCredentials
	}
	var b strings.Builder
	rest := value
	for {
		idx := flag.FindStringIndex(rest)
		if idx == nil {
			break
		}
		end := literal.FindStringIndex(rest[idx[1]:])
		if end == nil {
			return "", false, required, UnsafeCredentials
		}
		n := len(strings.TrimSpace(rest[idx[1] : idx[1]+end[1]]))
		secret := rest[idx[1] : idx[1]+n]
		if strings.HasPrefix(secret, "-") || len(removed) >= 32 {
			return "", false, required, UnsafeCredentials
		}
		removed = append(removed, secret)
		b.WriteString(rest[:idx[1]])
		b.WriteString("[redacted]")
		rest = rest[idx[1]+n:]
	}
	if b.Len() == 0 && len(removed) == 0 {
		return value, true, required, nil
	}
	b.WriteString(rest)
	safe := b.String()
	for _, v := range removed {
		if strings.Contains(safe, v) {
			return "", false, required, UnsafeCredentials
		}
	}
	return safe, true, required, nil
}
