package handoff

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// Match a value-bearing expression, never an isolated label. Keep the label
// and quotes so examples and configuration remain readable across handoffs.
const credentialName = `(?:\b(?:[\w-]+[_-])?(?:password|passphrase|passwd|pwd|credentials?|(?:api|private|secret|access)[ _-]?key|secret|(?:access[ _-]?|refresh[ _-]?)?token|auth(?:orization)?|(?:session[ _-]?)?cookie|seed phrase|mnemonic)\b|密码|密钥|口令|助记词|凭据|凭证)`

var credentialField = regexp.MustCompile(`(?i)(?:` + credentialName + `["']?[ \t]*(?:[:：=]|(?:是|为|\bis\b)[ \t]*[:：=]?)[ \t]*|--(?:password|passwd|pass|token|auth|cookie|api-key)(?:=|[ \t]+)|\bbearer[ \t]+)`)
var credentialToken = regexp.MustCompile(`\b(?:sk-[a-zA-Z0-9_-]{12,}|gh[pousr]_[a-zA-Z0-9_]{10,}|xox[baprs]-[a-zA-Z0-9-]{10,})`)
var privateBlock = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?(?:-----END [A-Z0-9 ]*PRIVATE KEY-----|\z)`)
var urlWithUser = regexp.MustCompile(`://[^\s/]+@`)
var joinLines = strings.NewReplacer("\\\r\n", "", "\\\n", "")

// Short options are command-specific. For example, ssh -p takes a port.
var passwordCommand = regexp.MustCompile(`(?i)\b(?:mysql|mysqldump|mariadb|sshpass|redis-cli|mongosh|mongodump)\b`)
var shortOption = regexp.MustCompile(`[ \t]-(?:p|a)(?:[ \t]*=[ \t]*|[ \t]*)`)

// Quoted assignments may be adjacent to other JSON fields or shell words.
// Only a closing quote followed by a delimiter is a safe boundary.
func quotedEnd(s string) int {
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case s[0]:
			next, _ := utf8.DecodeRuneInString(s[i+1:])
			if i+1 == len(s) || strings.ContainsRune(" \t\r\n,;}]）)，。；", next) {
				return i + 1
			}
			return -1
		}
	}
	return -1
}

// ExportText prepares a public historical message for Markdown. A credential
// match changes only the copy. It never signals a failure to the submitter.
func ExportText(role, value string) (string, bool, bool, error) {
	if role != "user" && role != "assistant" {
		return "", false, false, nil
	}
	if role == "assistant" && isOutputBlock(strings.TrimSpace(value)) {
		return "", false, false, nil
	}
	text, ok, required, err := exportText(role, value, true)
	// A continuation can split the field name, option or token itself.
	// Check the joined spelling without changing the exported formatting.
	if err == nil && (strings.Contains(value, "\\\n") || strings.Contains(value, "\\\r\n")) {
		joined, _, _, check := exportText(role, joinLines.Replace(value), true)
		if check != nil || joined != joinLines.Replace(text) {
			err = UnsafeCredentials
		}
	}
	if err == UnsafeCredentials {
		// An ambiguous carrier must never expose a fragment or abort a send.
		return "[redacted]", true, required, nil
	}
	return text, ok, required, err
}

func maskValues(s string, removed *[]string) (string, error) {
	if strings.Contains(s, "-----BEGIN") {
		s = privateBlock.ReplaceAllString(s, "[redacted]")
	}
	if strings.Contains(s, "://") && urlWithUser.MatchString(s) {
		return "", UnsafeCredentials
	}
	var out strings.Builder
	start, copied := 0, 0
	for line := range strings.SplitSeq(s, "\n") {
		masked, err := maskLine(line, removed)
		if err != nil {
			return "", err
		}
		if masked != line {
			if copied == 0 {
				out.Grow(len(s) - len(line) + len(masked))
			}
			out.WriteString(s[copied:start])
			out.WriteString(masked)
			copied = start + len(line)
		}
		start += len(line) + 1
	}
	if copied > 0 {
		out.WriteString(s[copied:])
		s = out.String()
	}
	if credentialToken.MatchString(s) {
		s = credentialToken.ReplaceAllString(s, "[redacted]")
	}
	return s, nil
}

func maskLine(s string, removed *[]string) (string, error) {
	command := strings.Contains(s, "-") && passwordCommand.MatchString(s)
	var out strings.Builder
	for {
		loc := credentialField.FindStringIndex(s)
		if command {
			if opt := shortOption.FindStringIndex(s); opt != nil && (loc == nil || opt[0] < loc[0]) {
				loc = opt
			}
		}
		if loc == nil {
			break
		}
		label := s[loc[0]:loc[1]]
		out.WriteString(s[:loc[1]])
		s = s[loc[1]:]
		if len(s) == 0 {
			return "", UnsafeCredentials
		}
		// 是 and 为 can also begin ordinary questions.
		if strings.HasSuffix(label, "是") && (strings.HasPrefix(s, "否") || strings.HasPrefix(s, "什么")) ||
			strings.HasSuffix(label, "为") && strings.HasPrefix(s, "何") {
			continue
		}
		if s[0] == '\r' {
			return "", UnsafeCredentials
		}
		// Authorization schemes and cookie lists can contain several words.
		lower := strings.ToLower(label)
		end := strings.IndexAny(s, " \t\r，。；")
		switch {
		case s[0] == '"' || s[0] == '\'' || s[0] == '`':
			end = quotedEnd(s)
			if end < 2 {
				return "", UnsafeCredentials
			}
		case strings.Contains(lower, "auth"), strings.Contains(lower, "cookie"), strings.Contains(lower, "mnemonic"), strings.Contains(lower, "seed phrase"), strings.Contains(label, "助记词"):
			end = strings.IndexByte(s, '\r')
		}
		if end < 0 {
			end = len(s)
		}
		if end == 0 {
			continue
		}
		if len(*removed) >= 32 {
			return "", UnsafeCredentials
		}
		secret := s[:end]
		// An escaped delimiter (including a newline) can leave the rest
		// of the credential outside the apparent value.
		if (len(secret)-len(strings.TrimRight(secret, "\\")))%2 != 0 {
			return "", UnsafeCredentials
		}
		if secret[0] == '"' || secret[0] == '\'' || secret[0] == '`' {
			out.WriteByte(secret[0])
			out.WriteString("[redacted]")
			out.WriteByte(secret[0])
			secret = secret[1 : len(secret)-1]
		} else {
			out.WriteString("[redacted]")
		}
		if secret != "" && secret != "[redacted]" {
			// Also protect repetitions of the value without its auth scheme.
			if scheme, token, ok := strings.Cut(secret, " "); ok && (strings.EqualFold(scheme, "Bearer") || strings.EqualFold(scheme, "Basic")) {
				secret = strings.TrimSpace(token)
			}
			if secret != "" {
				*removed = append(*removed, secret)
			}
		}
		s = s[end:]
	}
	if out.Len() == 0 {
		return s, nil
	}
	out.WriteString(s)
	return out.String(), nil
}
