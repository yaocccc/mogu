package handoff

import (
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestMarkdownAndCredentialBoundaries(t *testing.T) {
	t.Parallel()
	task := "Revise the example:\n```go\nprintln(2)\n```\n" + strings.Repeat("one safe requirement\n", 10)
	t1, a, r, e := ExportText("user", task)
	require.That(t, t1 == task && a && r && e == nil, "lost user constraints")
	for _, v := range []string{"```sh\nredis-cli -a 'two words' ping\n```", "psql postgresql://user:demo@example/db", "--password=demo", "Authorization: Bearer demo", "REDIS_AUTH=demo", "SERVICE_TOKEN=demo", "mysql -pdemo", "mysql -p \"demo value\""} {
		safe, a, required, e := ExportText("user", v)
		require.That(t, e == nil && a && required, "lost user constraints during masking")
		if strings.HasPrefix(v, "psql ") {
			require.That(t, safe == "psql postgresql://example/db", "unsafe URL export")
			continue
		}
		require.That(t, strings.Count(safe, "[redacted]") == 1 && !strings.Contains(safe, "demo") && !strings.Contains(safe, "two words"), "credential escaped masking")
	}
	text, a, _, e := ExportText("user", "mysql -p demo ping; redis-cli -a=example ping")
	require.That(t, a && e == nil && text == "mysql -p [redacted] ping; redis-cli -a=[redacted] ping", "value-only redaction failed")
}

func TestCopiedReceiptDoesNotBlockHandoff(t *testing.T) {
	t.Parallel()
	const id = "0123456789abcdef0123456789abcdef"
	text := "待结算 · Codex · gpt-6.3-astra · " + id + " 查询回执\n" +
		"Pending · Codex · gpt-6.3-astra · " + id + " Check receipt\n" +
		"操作失败：handoff_credential_material"
	got, ok, required, err := ExportText("user", text)
	require.Thatf(t, err == nil && ok && required && !strings.Contains(got, id) && strings.Count(got, "[redacted]") == 2, "expected both receipt IDs to be removed: %v", err)
	for _, suffix := range []string{"API_KEY=demo", "Authorization: Bearer demo"} {
		out, allowed, required, e := ExportText("user", text+"\n"+suffix)
		require.That(t, e == nil && allowed && required && strings.HasPrefix(out, got+"\n") && strings.Count(out, "[redacted]") == 3 && !strings.Contains(out, "demo"), "receipt obscured a credential")
	}
}

func TestHandoffVerboseTextAndExcludedLogs(t *testing.T) {
	t.Parallel()
	for _, tag := range []string{"text", "console", "log"} {
		block := "```" + tag + "\nSERVICE_TOKEN=do-not-export\n```"
		text, allowed, required, err := ExportText("assistant", block)
		require.That(t, text == "" && !allowed && !required && err == nil, "excluded log blocked the whole handoff", err)
		text, allowed, required, err = ExportText("user", block)
		require.That(t, text == strings.Replace(block, "do-not-export", "[redacted]", 1) && allowed && required && err == nil, "lost mandatory user constraint", err)
	}
	for _, v := range []string{"```\nSERVICE_TOKEN=do-not-export\n```", strings.Repeat("a log line\n", 8) + "password=[REDACTED]"} {
		want := "```\nSERVICE_TOKEN=[redacted]\n```"
		if strings.HasPrefix(v, "a log line") {
			want = strings.Repeat("a log line\n", 8) + "password=[redacted]"
		}
		for _, role := range []string{"assistant", "user"} {
			text, allowed, required, err := ExportText(role, v)
			require.That(t, err == nil && allowed && required == (role == "user") && text == want, "verbose credential escaped or public text lost", err)
		}
	}
}

func TestBasicAuthCarriers(t *testing.T) {
	t.Parallel()
	for _, v := range []string{"curl -u one:samplePW host", "curl -uone:samplePW host", "curl --user one:samplePW host", "curl --user=one:samplePW host", "open ftp://one:samplePW@example.test:123/path"} {
		s, ok, _, err := ExportText("user", v)
		require.That(t, err == nil && ok && !strings.Contains(s, "samplePW"), "literal carrier escaped")
	}
	for _, v := range []string{"curl --user='one:two words'", "curl -u one:$VALUE", "https://one:two@odd@host", "curl -u one:samplePW host; repeat samplePW"} {
		s, ok, _, err := ExportText("assistant", v)
		require.That(t, s == "[redacted]" && ok && err == nil, "ambiguous carrier did not fail closed")
	}
	for _, v := range []string{"show -u username", "show -u -u", "curl -u 'username' https://example.test", "email user@example.test", "curl --user someone@example.test host"} {
		s, ok, _, err := ExportText("user", v)
		require.That(t, s == v && ok && err == nil, "ordinary text changed")
	}
}

func TestR5CurlCredentialScope(t *testing.T) {
	t.Parallel()
	for _, arg := range []string{"-su", "-sSu", "-Lu", "-#su", "--user"} {
		for _, separator := range []string{" ", " \\\n  "} {
			v := "run /usr/bin/curl " + arg + separator + "name:fixturePW host"
			got, ok, _, err := ExportText("user", v)
			require.Thatf(t, err == nil && ok && got == strings.Replace(v, "name:fixturePW", "[redacted]", 1), "missed %s", arg)
		}
	}
	for _, v := range []string{"curl -su 'name:two words' host", "curl -sSuname:$VALUE host", "curl -su $USERPASS", "curl '-Lu' name:words host", "curl -s\"u\" name:words host", "curl -su name:one&two", "curl -su name:first host; echo first"} {
		s, ok, _, err := ExportText("assistant", v)
		require.That(t, err == nil && s == "[redacted]" && ok, "ambiguous operand allowed", v)
	}
	for _, v := range []string{"git push -u origin main", "git push -u https://example.test/repo main", "git --user demo:value", "sort -u", "curl example.test;git push -u https://example.test/repo main", "curl example.test\nsort -u", "curl -Xuser:fixture-method host"} {
		s, ok, _, err := ExportText("user", v)
		require.That(t, err == nil && s == v && ok, "unrelated option changed", v)
	}
}
