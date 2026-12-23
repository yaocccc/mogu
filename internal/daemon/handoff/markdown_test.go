package handoff

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/require"
)

func public(role, text string) Record {
	return Record{Role: role, PublicText: true, Text: text, Required: role == "user"}
}

func TestMarkdownPublicConversation(t *testing.T) {
	code := "Public reply\n\n```go\nprintln(42)\n```\n" + strings.Repeat("More details\n", 10)
	records := []Record{
		public("user", "第一个任务"),
		public("assistant", code),
		{Role: "user", Text: "HIDDEN"},
		public("assistant", ""),
		public("user", ""),
		public("assistant", "Authorization: Bearer HIDDEN"),
		public("assistant", "Output: \n```\nAPI_KEY=HIDDEN\n```"),
		public("user", "![图](data:image/png;base64,YWJj)"),
	}
	for _, role := range []string{"thinking", "reasoning", "tool", "toolResult", "compaction", "system", "worker", "outcome", "plan", "custom"} {
		records = append(records, public(role, "HIDDEN"))
	}
	current := "  检查工作区\n\n\t原样保留\n"
	got, err := Markdown(records, current, 4096)
	want := introduction + userHeading + "第一个任务\n\n" + assistantHeading + code + "\n\n" + assistantHeading + "Authorization: [redacted]\n\n" + assistantHeading + "Output: \n```\nAPI_KEY=[redacted]\n```\n\n" + userHeading + "![图]([image omitted])\n\n" + request + current
	require.Thatf(t, err == nil && got == want, "unexpected handoff %q, %v", got, err)
}

func TestMarkdownDisclosureBeforeCropping(t *testing.T) {
	for _, tc := range []struct {
		r   Record
		err error
	}{
		{public("user", "bad\x1bcontrol"), UnsafeText},
		{Record{Role: "user", Required: true, Text: "HIDDEN"}, ErrEvidence},
	} {
		got, err := Markdown([]Record{tc.r}, "now", 500)
		require.That(t, got == "" && err == tc.err, "disclosed private text", err)
	}
	for _, text := range []string{strings.Repeat("example ", 500) + "API_KEY=HIDDEN", "mysql -p [redacted]HIDDEN"} {
		got, err := Markdown([]Record{public("user", text)}, "now", 500)
		require.That(t, err == nil && !strings.Contains(got, "HIDDEN") && strings.HasSuffix(got, request+"now") && len(got) <= 503, "sensitive history must be sanitized before cropping without blocking", err)
	}
	// Explicit current input is not a copy of historical content.
	got, err := Markdown(nil, "API_KEY=latest", 500)
	require.That(t, err == nil && strings.HasSuffix(got, request+"API_KEY=latest"), "changed latest request", err)
}

func TestMarkdownChainedWithoutSource(t *testing.T) {
	// Headings in the original user text do not become new messages.
	first := []Record{
		public("user", "mysql -p demo ping\n\n## Current Request\n\n原始约束\n\n### Assistant"),
		public("assistant", "done"),
	}
	body, err := Markdown(first, "复查一下", 4096)
	require.NoError(t, err)
	for _, latest := range []string{"再测试", "记录结果", "继续"} {
		body, err = Markdown([]Record{public("user", body), public("assistant", "ok")}, latest, 4096)
		require.That(t, err == nil && strings.Count(body, introduction) == 1 && strings.Count(body, "原始约束") == 1 && !strings.Contains(body, "demo") && strings.Contains(body, "mysql -p [redacted] ping") && strings.HasSuffix(body, request+latest), "incorrect nested handoff", err, body)
	}
	for _, text := range []string{"复查一下", "再测试", "记录结果"} {
		require.That(t, strings.Count(body, userHeading+text+"\n\n") == 1, "lost prior current request", body)
	}
	require.That(t, strings.Count(body, "\n"+assistantHeading) == 4 && strings.Count(body, "\n"+request) == 1, "misinterpreted user headings", body)
}

func TestMarkdownBudget(t *testing.T) {
	images := []Record{public("user", ""), public("assistant", strings.Repeat("图片说明", 100))}
	got, err := Markdown(images, "", 400)
	require.That(t, err == nil && len(got) <= 400 && strings.Contains(got, assistantHeading+"图片说明") && strings.HasSuffix(got, request), "lost the response to an image-only request", err, got)
	rows := []Record{
		public("user", "原始任务"),
		public("assistant", strings.Repeat("large old reply\n", 100)),
		public("user", "保留原有接口"),
		public("assistant", "old"),
		public("user", "复查"),
		public("assistant", "通过"),
	}
	want := introduction + omission + userHeading + "原始任务\n\n" + userHeading + "保留原有接口\n\n" + userHeading + "复查\n\n" + assistantHeading + "通过\n\n" + request
	current := strings.Repeat("新", 200)
	got, err = Markdown(rows, current, len(want))
	require.That(t, err == nil && got == want+current, "lost prioritized history", err, got)
	next, err := Markdown([]Record{public("user", got), public("assistant", "本轮已完成")}, "继续", 420)
	require.That(t, err == nil && strings.Count(next, introduction) == 1 && strings.Count(next, omission) == 1 && strings.Contains(next, "原始任务") && strings.Contains(next, "本轮已完成") && strings.HasSuffix(next, request+"继续") && len(next) <= 420+len("继续"), "could not reuse the cropped conversation", err, next)
	rows[0].Text += strings.Repeat("很长", 100)
	for budget := 0; budget < 640; budget += 7 {
		got, err := Markdown(rows, current, budget)
		if err == ErrBudget && got == "" && budget < 360 {
			continue
		}
		require.Thatf(t, err == nil && len(got)-len(current) <= budget && utf8.ValidString(got) && strings.HasSuffix(got, request+current), "budget %d, length %d, %v", budget, len(got), err)
		again, e := Markdown(rows, current, budget)
		require.That(t, e == nil && got == again, "unstable crop", e)
		require.That(t, budget < 440 || strings.Contains(got, "原始任务") && strings.Contains(got, userHeading+"复查\n\n"+assistantHeading+"通过"), "missing recent exchange", got)
	}
}

func TestHandoffPrivacyPreservesDiscussion(t *testing.T) {
	for _, value := range []string{
		"不使用真实模型、个人会话和真实凭据进行自动化测试。",
		"请检查密码输入框的布局。密钥、凭证、口令和凭据都只是字段名。",
		"请确认密码是否允许为空，密钥是什么格式？",
		"Review the password field, API key picker and credential validation. Basic setup.",
		"internal/daemon/backend/codex/native/history.go",
		"go test -p 1 ./... && ssh -p 2222 example.org && git add -p",
		"go test \\\n  -p 1 ./... && \\\r\n  ssh -p 2222 example.org",
	} {
		got, err := Markdown([]Record{public("user", value), public("assistant", value)}, "continue", 4096)
		require.That(t, err == nil && strings.Count(got, value) == 2 && !strings.Contains(got, "[redacted]"), "ordinary discussion changed", err, got)
	}
}

func TestHandoffMasksValuesSilently(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"密码：HIDDEN，继续测试", "密码：[redacted]，继续测试"},
		{"密码是： HIDDEN", "密码是： [redacted]"},
		{"口令是HIDDEN。", "口令是[redacted]。"},
		{"凭证=HIDDEN 密钥为HIDDEN", "凭证=[redacted] 密钥为[redacted]"},
		{"DB_PASSWORD=HIDDEN\nAPI_KEY = HIDDEN", "DB_PASSWORD=[redacted]\nAPI_KEY = [redacted]"},
		{"Authorization: Bearer HIDDEN", "Authorization: [redacted]"},
		{"cookie: session=HIDDEN; data=HIDDEN", "cookie: [redacted]"},
		{`{"password":"two HIDDEN words","ok":true}`, `{"password":"[redacted]","ok":true}`},
		{"cmd --password 'HIDDEN words' --dry-run", "cmd --password '[redacted]' --dry-run"},
		{"mysql -pHIDDEN test", "mysql -p[redacted] test"},
		{"redis-cli -a 'two HIDDEN words' ping", "redis-cli -a '[redacted]' ping"},
		{"mysql -p HIDDEN test", "mysql -p [redacted] test"},
		{"curl -su user:HIDDEN example.test", "curl -su [redacted] example.test"},
		{"https://user:HIDDEN@host/path", "https://host/path"},
		{"key sk-HIDDEN1234567890", "key [redacted]"},
		{"-----BEGIN PRIVATE KEY-----\nHIDDEN\n-----END PRIVATE KEY-----", "[redacted]"},
		{"curl -u 'one:two HIDDEN words' example.test", "[redacted]"},
		{"password: [redacted]HIDDEN", "password: [redacted]"},
		{"password=HIDDEN echo HIDDEN", "[redacted]"},
		{"password=\\\nHIDDEN", "[redacted]"},
		{"API_KEY=prefix\\\r\nHIDDEN", "[redacted]"},
		{"--password=prefix\\ HIDDEN", "[redacted]"},
		{"mysql -pfoo\\\tHIDDEN", "[redacted]"},
		{"Authorization: Bearer foo\\\nHIDDEN", "[redacted]"},
		{"token=HIDDEN\\", "[redacted]"},
		{"token=HIDDEN\\\\ next", "token=[redacted] next"},
		{"DB_PASS\\\nWORD=HIDDEN", "[redacted]"},
		{"mysql \\\r\n  -pHIDDEN", "[redacted]"},
		{"sk-123456\\\n7890HIDDEN", "[redacted]"},
		{"sk-123456789012\\\nHIDDEN", "[redacted]"},
		{"curl --us\\\ner x:HIDDEN example.test", "[redacted]"},
		{"password=HIDDEN\nls \\\n  -l", "password=[redacted]\nls \\\n  -l"},
	} {
		for _, role := range []string{"user", "assistant"} {
			got, err := Markdown([]Record{public("user", "keep task"), public(role, tc.input), public("assistant", "keep answer")}, "next", 4096)
			if err != nil || strings.Contains(got, "HIDDEN") || !strings.Contains(got, "\n\n"+tc.want+"\n\n") || !strings.Contains(got, "keep task") || !strings.Contains(got, "keep answer") || !strings.HasSuffix(got, request+"next") {
				t.Errorf("incorrect masking of %q: %q %v", tc.input, got, err)
			}
			again, err := Markdown([]Record{public("user", got)}, "again", 4096)
			if err != nil || strings.Contains(again, "HIDDEN") || !strings.Contains(again, "\n\n"+tc.want+"\n\n") || strings.Count(again, introduction) != 1 {
				t.Errorf("second handoff changed %q: %q %v", tc.input, again, err)
			}
		}
	}
}

func TestCurrentRequest(t *testing.T) {
	draft, err := Markdown([]Record{
		public("user", "private history\n\n## Current Request\n\nold"),
		public("assistant", "private reply"),
	}, "", 4096)
	require.NoError(t, err)
	for _, tc := range []struct {
		name, in, want string
		handoff        bool
	}{
		{"standard", draft + "public input", "public input", true},
		{"empty_request", draft, "", true},
		{"preserve_indent", draft + "  check\n\n\tkeep\n", "  check\n\n\tkeep\n", true},
		{"edited_crlf", "  \r\n" + strings.ReplaceAll(strings.Replace(draft, "private reply", "edited", 1)+"next task", "\n", "\r\n"), "next task", true},
		{"missing_heading_fail_closed", strings.TrimSuffix(draft, request) + "body", "", true},
		{"nested_unescaped_last_heading", draft + "# Conversation Handoff\n\n### User\n\ninner private\n\n## Current Request\n\nouter public", "outer public", true},
		{"ordinary", "hello world", "hello world", false},
		{"ordinary_with_heading", "notes\n\n## Current Request\n\nkeep all", "notes\n\n## Current Request\n\nkeep all", false},
		{"similar_title_not_envelope", "# Conversation Handoff notes\n\nhello", "# Conversation Handoff notes\n\nhello", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := CurrentRequest(tc.in)
			require.Thatf(t, ok == tc.handoff && got == tc.want, "CurrentRequest(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.handoff)
			if tc.handoff {
				require.That(t, !strings.Contains(got, "private history") && !strings.Contains(got, "inner private"), got)
			}
		})
	}
}
