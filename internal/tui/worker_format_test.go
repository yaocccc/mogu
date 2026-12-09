package tui

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/view"
)

// Ported from pi-goui hostui worker_input_test.go and worker_report_test.go,
// with Mogu's bilingual labels.

func inputList(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "- path-%02d.go\n", i)
	}
	return b.String()
}

func contractPrompt(files int) string {
	var paths []string
	for i := range files {
		paths = append(paths, fmt.Sprintf("file-%d.go", i))
	}
	raw, _ := json.Marshal(map[string]any{"objective": "修复 **问题**", "mode": "implement", "allowedPaths": paths, "preExistingUserChanges": paths, "acceptanceCriteria": []string{"tests pass"}})
	return workerContractPrefix + string(raw) + "\n最终仅返回 JSON；格式：\n{\"status\":\"completed\"}"
}

func TestWorkerInputContractFormatting(t *testing.T) {
	original := contractPrompt(12)
	for _, c := range []struct {
		lang i18n.Language
		want []string
		fold string
	}{
		{i18n.Chinese, []string{"**目标：** 修复 **问题**", "### 允许修改", "### 已有改动", "### 验收条件", "**模式：** implement"}, "展开剩余 7 项"},
		{i18n.English, []string{"**Objective:** 修复 **问题**", "### Allowed paths", "### Existing changes", "### Acceptance criteria", "**Mode:** implement"}, "Show 7 more"},
	} {
		got := workerInputMarkdown(original, c.lang)
		// The prefix line and values are data: never translated.
		want := append(c.want, strings.TrimSpace(workerContractPrefix), "` file-11.go `", "tests pass", "最终仅返回 JSON；格式：", "\"status\": \"completed\"")
		for _, w := range want {
			if !strings.Contains(got, w) {
				t.Fatalf("%s: missing %q in %s", c.lang, w, got)
			}
		}
		formatted, actions := workerInputItems([]view.Item{{ID: "contract", Role: "user", Text: original}}, nil, c.lang)
		if len(actions) != 2 || strings.Contains(formatted[0].Text, "file-11.go") || !strings.Contains(formatted[0].Text, c.fold) {
			t.Fatalf("%s: contract file arrays not folded: %s", c.lang, formatted[0].Text)
		}
	}
	for _, original := range []string{"normal **markdown**", `{"path":"a.go"}`, `{"objective":"work","allowedPaths":[`, `{"objective":"work"} garbage`} {
		if workerInputMarkdown(original, i18n.English) != original {
			t.Fatal("rewrote non-contract", original)
		}
	}
	got := workerInputMarkdown(`{"objective":"work","unknown":{"n":90071992547409931234},"allowedPaths":[1,null,{"a":true}]}`, i18n.English)
	for _, want := range []string{"90071992547409931234", "null", "true", "### unknown"} {
		if !strings.Contains(got, want) {
			t.Fatal("lost unknown value", want, got)
		}
	}
}

func TestWorkerInputListsPreserveBlocks(t *testing.T) {
	marker := func() string { return "\ue000" }
	zh := i18n.Chinese
	for _, source := range []string{inputList(8), inputList(12) + "lazy continuation of last item", "```md\n" + inputList(12) + "```", "~~~\n" + inputList(12) + "~~~", "    - code\n    - code"} {
		got, actions := workerInputLists(source, "u", nil, marker, zh)
		if got != source || len(actions) != 0 {
			t.Fatal("changed short list/code", got)
		}
	}
	source := inputList(12)
	folded, actions := workerInputLists(source, "u", nil, marker, zh)
	if len(actions) != 1 || !strings.Contains(folded, "path-04.go") || strings.Contains(folded, "path-05.go") || !strings.Contains(folded, "展开剩余 7 项") {
		t.Fatal("bad folded list", folded)
	}
	expanded, _ := workerInputLists(source, "u", map[string]bool{actions[0].Key: true}, marker, zh)
	if !strings.Contains(expanded, "path-11.go") || !strings.Contains(expanded, "收起列表") {
		t.Fatal("missing expanded content")
	}
	// The key is stable across growth and languages.
	grown, grownActions := workerInputLists(source+"- added.go\n", "u", map[string]bool{actions[0].Key: true}, marker, i18n.English)
	if grownActions[0].Key != actions[0].Key || !strings.Contains(grown, "added.go") || !strings.Contains(grown, "Collapse list") {
		t.Fatal("streamed list lost expansion")
	}
	_, other := workerInputLists(source, "other-message", nil, marker, zh)
	if other[0].Key == actions[0].Key {
		t.Fatal("messages share list state")
	}
	nested := ""
	for i := range 10 {
		nested += fmt.Sprintf("%d. outer-%d\n   - inner-%d\n\n   continuation-%d\n", i+1, i, i, i)
	}
	got, _ := workerInputLists(nested, "u", nil, marker, zh)
	if !strings.Contains(got, "inner-4") || !strings.Contains(got, "continuation-4") || strings.Contains(got, "inner-5") {
		t.Fatal("split nested item", got)
	}
}

const reportFixture = `{"status":"completed","summary":["恢复中间活动","保留 **Markdown**"],"changed_files":["a` + "`" + `.go"],"validation":[{"command":"go test ./...","result":"passed","details":"全部通过","custom":9007199254740993}],"acceptance":[{"criterion":"完整显示","result":"failed","evidence":"尚有问题"}],"findings":[{"severity":"P2","problem":"问题细节"}],"risks":["未进行真实终端验收"],"out_of_scope":["部署"],"recommended_next_action":["检查结果"],"unknown":{"number":900719925474099312345,"nested":[true,null]}}`

func TestWorkerReportMarkdown(t *testing.T) {
	values := []string{"completed", "- 恢复中间活动", "go test ./...", "passed", "failed", "尚有问题", "未进行真实终端验收", "问题细节", "9007199254740993", "900719925474099312345", "\"nested\""}
	for lang, labels := range map[i18n.Language][]string{
		i18n.Chinese: {"**状态：** completed", "## 摘要", "## 验证", "## 验收", "## 风险", "## 改动文件", "## 发现", "## 范围外事项", "## 后续建议", "## 其他字段", "- **条件：** 完整显示"},
		i18n.English: {"**Status:** completed", "## Summary", "## Verification", "## Acceptance", "## Risks", "## Changed files", "## Findings", "## Out of scope", "## Next steps", "## Other fields", "- **Criterion:** 完整显示"},
	} {
		got := workerReportMarkdown(reportFixture, lang)
		for _, want := range append(labels, values...) {
			if !strings.Contains(got, want) {
				t.Fatalf("%s: missing %q in %s", lang, want, got)
			}
		}
		if workerReportMarkdown("```json\n"+reportFixture+"\n```", lang) != got {
			t.Fatal("fenced report differs")
		}
	}
	for _, source := range []string{`{"status":"completed"}`, `{"x":1}`, `[1,2]`, `{"status":"completed","summary":[`, reportFixture + " trailing", "# Normal Markdown", "```json\n{\"path\":\"a.go\"}\n```"} {
		if workerReportMarkdown(source, i18n.Chinese) != source {
			t.Fatalf("rewrote non-report %q", source)
		}
	}
	odd := workerReportMarkdown(`{"status":"custom","summary":[{"unexpected":42},null,7],"validation":[],"acceptance":[{}]}`, i18n.Chinese)
	for _, want := range []string{"custom", "unexpected", "42", "null", "7", "{}"} {
		if !strings.Contains(odd, want) {
			t.Fatalf("lost atypical field %s", want)
		}
	}
	if strings.Contains(odd, "## 验证") {
		t.Fatal("empty list section retained")
	}
}

func TestWorkerReportOnlyLastAssistantAndImmutable(t *testing.T) {
	items := []view.Item{{ID: "old", Role: "assistant", Text: reportFixture}, {ID: "tool", Role: "tool", Text: reportFixture}, {ID: "final", Role: "assistant", Text: reportFixture}}
	formatted := workerReportItems(items, i18n.Chinese)
	if formatted[0].Text != reportFixture || formatted[1].Text != reportFixture || formatted[2].Text == reportFixture {
		t.Fatal("incorrect target")
	}
	if items[2].Text != reportFixture {
		t.Fatal("mutated source")
	}
	items[2].Text = "Ordinary final reply"
	if workerReportItems(items, i18n.Chinese)[0].Text != reportFixture {
		t.Fatal("converted an earlier report")
	}
}

func TestWorkerReportCompactSpacing(t *testing.T) {
	source := `{"status":"completed","summary":["first","second"],"validation":[{"command":"go test ./...","result":"passed"},{"command":"git diff --check","result":"passed"}],"acceptance":[{"criterion":"works","result":"passed","evidence":"verified"}]}`
	got := workerReportMarkdown(source, i18n.Chinese)
	if !strings.Contains(got, "- first\n- second\n") {
		t.Fatal("summary became a loose list")
	}
	for _, unwanted := range []string{"\n\n\n", "---", "**结果：**\n", "**证据：**\n", "```"} {
		if strings.Contains(got, unwanted) {
			t.Fatalf("unnecessary spacing/block %q in %s", unwanted, got)
		}
	}
	for _, wanted := range []string{"- **结果：** passed\n- **命令：**", "- **条件：** works\n- **结果：** passed\n- **证据：** verified"} {
		if !strings.Contains(got, wanted) {
			t.Fatalf("fields not compact: %s", got)
		}
	}
	multiline := workerReportMarkdown(`{"status":"completed","summary":[],"validation":[{"command":"first\n\nlast"}]}`, i18n.English)
	if !strings.Contains(multiline, "```\nfirst\n\nlast\n```") || !strings.Contains(multiline, "**Command:**") {
		t.Fatal("lost command content", multiline)
	}
}

func TestWorkerReportCodeFenceSafety(t *testing.T) {
	var out strings.Builder
	workerReportFence(&out, "", "echo ``` then ```` end")
	if !strings.HasPrefix(out.String(), "`````\n") {
		t.Fatal("unsafe command fence")
	}
}

// findText locates text on screen.
func findText(m *Model, text string) (int, int, bool) {
	for y, row := range strings.Split(screen(m), "\n") {
		plain := ansi.Strip(row)
		if at := strings.Index(plain, text); at >= 0 {
			return ansi.StringWidth(plain[:at]), y, true
		}
	}
	return 0, 0, false
}

// The page shows the contract and report as Markdown, folds long lists
// with a clickable toggle, and follows the UI language.
func TestWorkerPageFormatsContractAndReport(t *testing.T) {
	m, d, _, script := workerSession(t, 160, 60)
	items := []view.Item{
		{ID: "u1", Role: "user", Text: contractPrompt(12), MessageIndex: 1},
		{ID: "a1", Role: "assistant", Text: reportFixture, MessageIndex: 2},
	}
	script.then(reply(proto.WorkerTranscript{ID: "rec", Revision: 1, Items: items, Ended: true, Status: "completed"}))
	x, y := taskRowCell(t, m)
	clickDrain(t, m, x, y)
	expect(t, d, proto.MethodSessionWorkerTranscript, nil)
	w := m.inspector.worker
	if w.items[0].Text != items[0].Text || w.items[1].Text != reportFixture {
		t.Fatal("recorded items changed")
	}
	// The report is at the end, shown first while following.
	mustContain(t, m, "## 风险", "未进行真实终端验收", "## 其他字段")
	mustNotContain(t, m, `"risks":`)
	// Scroll to the contract at the top.
	left, _ := m.inspectorBounds()
	for range 40 {
		wheelAt(m, left+4, 10, false)
	}
	mustContain(t, m, "目标： 修复 问题", "允许修改", "file-4.go", "展开剩余 7 项")
	mustNotContain(t, m, "file-5.go")
	if strings.ContainsRune(screen(m), '\ue000') {
		t.Fatal("marker left on screen")
	}
	tx, ty, ok := findText(m, "展开剩余 7 项")
	if !ok || m.pointerShapeAt(tx, ty) != pointerHand {
		t.Fatalf("toggle is not a pointer target\n%s", screen(m))
	}
	if m.pointerShapeAt(tx-3, ty) == pointerHand {
		t.Fatal("blank before the toggle is a target")
	}
	clickCell(m, tx, ty)
	mustContain(t, m, "file-5.go", "file-11.go", "收起列表")
	if !w.inputExpanded[w.inputActions[0].Key] {
		t.Fatal("not expanded")
	}
	// The language switch keeps the expansion and relabels.
	m.setLanguage(i18n.English)
	mustContain(t, m, "Objective: 修复 问题", "Allowed paths", "file-11.go", "Collapse list", "Show 7 more")
	tx, ty, _ = findText(m, "Collapse list")
	clickCell(m, tx, ty)
	mustNotContain(t, m, "Collapse list")
	noRequest(t, d)
	// The main session is untouched.
	press(t, m, key(tea.KeyEscape))
	mustContain(t, m, "MAIN_PROMPT")
	mustNotContain(t, m, "Allowed paths")
}

// Plain prompts and replies are shown as sent.
func TestWorkerPageKeepsPlainMessages(t *testing.T) {
	m, d, _, script := workerSession(t, 160, 40)
	items := []view.Item{{ID: "u1", Role: "user", Text: `{"path":"a.go"}`, MessageIndex: 1}, {ID: "a1", Role: "assistant", Text: `{"status":"done"}`, MessageIndex: 2}}
	script.then(reply(proto.WorkerTranscript{ID: "rec", Revision: 1, Items: items, Ended: true}))
	x, y := taskRowCell(t, m)
	clickDrain(t, m, x, y)
	expect(t, d, proto.MethodSessionWorkerTranscript, nil)
	mustContain(t, m, `{"path":"a.go"}`, `{"status":"done"}`)
	if len(m.inspector.worker.inputActions) != 0 {
		t.Fatal("unexpected toggles")
	}
}
