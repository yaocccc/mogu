package handoff

import (
	"errors"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestMarkdownAndCredentialBoundaries(t *testing.T) {
	task := "Revise the example:\n```go\nprintln(2)\n```\n" + strings.Repeat("one safe requirement\n", 10)
	t1, a, r, e := LegacyExportText("user", task)
	require.That(t, t1 == task && a && r && e == nil, "lost user constraints")
	rows := []Record{{Seq: 1, Role: "user", Source: "pi", Text: t1, PublicText: a, Required: r}}
	p, e := Build(rows, nil, 2048)
	require.That(t, e == nil && strings.Contains(p.Prefix, `\n`+"```go"+`\nprintln(2)\n`), "incomplete record", e)
	if _, e = Build(rows, nil, len(task)-1); !errors.Is(e, ErrBudget) {
		t.Fatal("oversize task did not stop handoff")
	}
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
	if err != nil || !ok || !required || strings.Contains(got, id) || strings.Count(got, "[redacted]") != 2 {
		t.Fatalf("expected both receipt IDs to be removed: %v", err)
	}
	plan, err := Build([]Record{{Seq: 1, Source: "codex", Role: "user", Text: text, PublicText: true, Required: true}}, nil, 2048)
	require.Thatf(t, err == nil && !strings.Contains(plan.Prefix, id) && strings.Contains(plan.Prefix, string(UnsafeCredentials)), "bad diagnostic export: %v", err)
	for _, v := range []string{id, "· " + id + "a 查询回执", "handoff_credential_material=demo", "my_handoff_credential_material", text + "\nAPI_KEY=demo", text + "\n" + id, text + "\nAuthorization: Bearer demo"} {
		if out, allowed, _, e := LegacyExportText("user", v); e != UnsafeCredentials || allowed || out != "" {
			t.Fatal("ambiguous or sensitive input escaped the disclosure check")
		}
	}
}

func TestHandoffExcludedLogsAreNotExported(t *testing.T) {
	for _, v := range []string{"```\nSERVICE_TOKEN=do-not-export\n```", strings.Repeat("a log line\n", 8) + "password=do-not-export"} {
		if text, allowed, required, err := LegacyExportText("assistant", v); text != "" || allowed || required || err != nil {
			t.Fatal("excluded log blocked the whole handoff", err)
		}
		if text, allowed, required, err := LegacyExportText("user", v); text != "" || allowed || !required || err != UnsafeCredentials {
			t.Fatal("lost mandatory user constraint", err)
		}
	}
}

func TestPrivateAssistantHistoryIsOmitted(t *testing.T) {
	for _, text := range []string{
		"正在检查凭据是否误报。",
		"Authorization: Bearer fixture-value",
		"curl -u 'name:two words' example.test",
		"redis-cli -a 'two words' ping",
		"mysql -p example and repeat example",
		strings.Repeat("a", 40),
	} {
		out, allowed, required, reason := LegacyExportText("assistant", text)
		require.That(t, out == "" && !allowed && !required && reason == UnsafeCredentials, "sensitive assistant text must be private and optional")
		records := []Record{
			{Seq: 1, Source: "cx", Role: "user", Text: "keep tests", PublicText: true, Required: true},
			{Seq: 2, Source: "cx", Role: "assistant", Text: text, PublicText: true},
			{Seq: 3, Source: "cx", Role: "user", Text: "preserve API", PublicText: true, Required: true},
		}
		plan, err := Build(records, nil, 2048)
		if err != nil || strings.Contains(plan.Prefix, text) || strings.Contains(plan.Prefix, "assistant") ||
			!strings.Contains(plan.Prefix, "keep tests") || !strings.Contains(plan.Prefix, "preserve API") ||
			!strings.Contains(plan.Prefix, missing) || len(plan.Omitted) != 1 || plan.Omitted[0] != (Range{2, 2}) {
			t.Fatal("unsafe or incomplete excerpt", err)
		}
		records[1].Required = true
		if _, err := Build(records, nil, 2048); err != UnsafeCredentials {
			t.Fatal("silently dropped a required record", err)
		}
		if out, allowed, required, err := LegacyExportText("user", text); out != "" || allowed || !required || err != UnsafeCredentials {
			t.Fatal("required user constraint no longer blocks export")
		}
	}
}
