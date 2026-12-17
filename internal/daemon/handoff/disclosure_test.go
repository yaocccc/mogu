package handoff

import (
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestMarkdownAndCredentialBoundaries(t *testing.T) {
	task := "Revise the example:\n```go\nprintln(2)\n```\n" + strings.Repeat("one safe requirement\n", 10)
	t1, a, r, e := LegacyExportText("user", task)
	require.That(t, t1 == task && a && r && e == nil, "lost user constraints")
	for _, v := range []string{"```sh\nredis-cli -a 'two words' ping\n```", "psql postgresql://user:demo@example/db", "--password=demo", "Authorization: Bearer demo", "REDIS_AUTH=demo", "SERVICE_TOKEN=demo", "mysql -pdemo", "mysql -p \"demo value\""} {
		safe, a, _, e := LegacyExportText("user", v)
		if strings.HasPrefix(v, "psql ") {
			require.That(t, a && e == nil && safe == "psql postgresql://example/db", "unsafe URL export")
			continue
		}
		require.That(t, !a && e == UnsafeCredentials, "did not reject credential syntax")
	}
	text, a, _, e := LegacyExportText("user", "mysql -p demo ping; redis-cli -a=example ping")
	require.That(t, a && e == nil && text == "mysql -p [redacted] ping; redis-cli -a=[redacted] ping", "value-only redaction failed")
}

func TestCopiedReceiptDoesNotBlockHandoff(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef"
	text := "待结算 · Codex · gpt-6.3-astra · " + id + " 查询回执\n" +
		"Pending · Codex · gpt-6.3-astra · " + id + " Check receipt\n" +
		"操作失败：handoff_credential_material"
	got, ok, required, err := LegacyExportText("user", text)
	require.Thatf(t, err == nil && ok && required && !strings.Contains(got, id) && strings.Count(got, "[redacted]") == 2, "expected both receipt IDs to be removed: %v", err)
	for _, v := range []string{id, "· " + id + "a 查询回执", "handoff_credential_material=demo", "my_handoff_credential_material", text + "\nAPI_KEY=demo", text + "\n" + id, text + "\nAuthorization: Bearer demo"} {
		out, allowed, _, e := LegacyExportText("user", v)
		require.That(t, e == UnsafeCredentials && !allowed && out == "", "ambiguous or sensitive input escaped the disclosure check")
	}
}

func TestHandoffExcludedLogsAreNotExported(t *testing.T) {
	for _, v := range []string{"```\nSERVICE_TOKEN=do-not-export\n```", strings.Repeat("a log line\n", 8) + "password=[REDACTED]"} {
		text, allowed, required, err := LegacyExportText("assistant", v)
		require.That(t, text == "" && !allowed && !required && err == nil, "excluded log blocked the whole handoff", err)
		text, allowed, required, err = LegacyExportText("user", v)
		require.That(t, text == "" && !allowed && required && err == UnsafeCredentials, "lost mandatory user constraint", err)
	}
}
