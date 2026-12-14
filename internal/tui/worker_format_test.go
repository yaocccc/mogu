package tui

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/tui/render"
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
		got, preview := workerInputMarkdown(original, true, c.lang)
		require.That(t, preview == "修复 **问题**", "missing contract preview")
		// The prefix line and values are data: never translated.
		want := append(c.want, strings.TrimSpace(workerContractPrefix), "` file-11.go `", "tests pass", "最终仅返回 JSON；格式：", "\"status\": \"completed\"")
		for _, w := range want {
			require.Thatf(t, strings.Contains(got, w), "%s: missing %q in %s", c.lang, w, got)
		}
		formatted, actions, _ := workerInputItems([]view.Item{{ID: "contract", Role: "user", Text: original}}, true, nil, c.lang)
		if len(actions) != 2 || strings.Contains(formatted[0].Text, "file-11.go") || !strings.Contains(formatted[0].Text, c.fold) {
			t.Fatalf("%s: contract file arrays not folded: %s", c.lang, formatted[0].Text)
		}
	}
	for _, original := range []string{"normal **markdown**", `{"path":"a.go"}`, `{"objective":"work","allowedPaths":[`, `{"objective":"work"} garbage`} {
		got, preview := workerInputMarkdown(original, true, i18n.English)
		require.That(t, got == original && preview == "", "rewrote non-contract", original)
	}
	got, _ := workerInputMarkdown(`{"objective":"work","unknown":{"n":90071992547409931234},"allowedPaths":[1,null,{"a":true}]}`, true, i18n.English)
	for _, want := range []string{"90071992547409931234", "null", "true", "### unknown"} {
		require.That(t, strings.Contains(got, want), "lost unknown value", want, got)
	}
}

func TestWorkerInputListsPreserveBlocks(t *testing.T) {
	marker := func() string { return "\ue000" }
	zh := i18n.Chinese
	for _, source := range []string{inputList(8), inputList(12) + "lazy continuation of last item", "```md\n" + inputList(12) + "```", "~~~\n" + inputList(12) + "~~~", "    - code\n    - code"} {
		got, actions := workerInputLists(source, "u", nil, marker, zh)
		require.That(t, got == source && len(actions) == 0, "changed short list/code", got)
	}
	source := inputList(12)
	folded, actions := workerInputLists(source, "u", nil, marker, zh)
	if len(actions) != 1 || !strings.Contains(folded, "path-04.go") || strings.Contains(folded, "path-05.go") || !strings.Contains(folded, "展开剩余 7 项") {
		t.Fatal("bad folded list", folded)
	}
	expanded, _ := workerInputLists(source, "u", map[string]bool{actions[0].Key: true}, marker, zh)
	require.That(t, strings.Contains(expanded, "path-11.go") && strings.Contains(expanded, "收起列表"), "missing expanded content")
	// The key is stable across growth and languages.
	grown, grownActions := workerInputLists(source+"- added.go\n", "u", map[string]bool{actions[0].Key: true}, marker, i18n.English)
	if grownActions[0].Key != actions[0].Key || !strings.Contains(grown, "added.go") || !strings.Contains(grown, "Collapse list") {
		t.Fatal("streamed list lost expansion")
	}
	_, other := workerInputLists(source, "other-message", nil, marker, zh)
	require.That(t, other[0].Key != actions[0].Key, "messages share list state")
	nested := ""
	for i := range 10 {
		nested += fmt.Sprintf("%d. outer-%d\n   - inner-%d\n\n   continuation-%d\n", i+1, i, i, i)
	}
	got, _ := workerInputLists(nested, "u", nil, marker, zh)
	require.That(t, strings.Contains(got, "inner-4") && strings.Contains(got, "continuation-4") && !strings.Contains(got, "inner-5"), "split nested item", got)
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
			require.Thatf(t, strings.Contains(got, want), "%s: missing %q in %s", lang, want, got)
		}
		require.That(t, workerReportMarkdown("```json\n"+reportFixture+"\n```", lang) == got, "fenced report differs")
	}
	for _, source := range []string{`{"status":"completed"}`, `{"x":1}`, `[1,2]`, `{"status":"completed","summary":[`, reportFixture + " trailing", "# Normal Markdown", "```json\n{\"path\":\"a.go\"}\n```"} {
		require.Thatf(t, workerReportMarkdown(source, i18n.Chinese) == source, "rewrote non-report %q", source)
	}
	odd := workerReportMarkdown(`{"status":"custom","summary":[{"unexpected":42},null,7],"validation":[],"acceptance":[{}]}`, i18n.Chinese)
	for _, want := range []string{"custom", "unexpected", "42", "null", "7", "{}"} {
		require.Thatf(t, strings.Contains(odd, want), "lost atypical field %s", want)
	}
	require.That(t, !strings.Contains(odd, "## 验证"), "empty list section retained")
}

func TestWorkerReportOnlyLastAssistantAndImmutable(t *testing.T) {
	items := []view.Item{{ID: "old", Role: "assistant", Text: reportFixture}, {ID: "tool", Role: "tool", Text: reportFixture}, {ID: "final", Role: "assistant", Text: reportFixture}}
	formatted := workerReportItems(items, i18n.Chinese)
	require.That(t, formatted[0].Text == reportFixture && formatted[1].Text == reportFixture && formatted[2].Text != reportFixture, "incorrect target")
	require.That(t, items[2].Text == reportFixture, "mutated source")
	items[2].Text = "Ordinary final reply"
	require.That(t, workerReportItems(items, i18n.Chinese)[0].Text == reportFixture, "converted an earlier report")
}

func TestWorkerReportCompactSpacing(t *testing.T) {
	source := `{"status":"completed","summary":["first","second"],"validation":[{"command":"go test ./...","result":"passed"},{"command":"git diff --check","result":"passed"}],"acceptance":[{"criterion":"works","result":"passed","evidence":"verified"}]}`
	got := workerReportMarkdown(source, i18n.Chinese)
	require.That(t, strings.Contains(got, "- first\n- second\n"), "summary became a loose list")
	for _, unwanted := range []string{"\n\n\n", "---", "**结果：**\n", "**证据：**\n", "```"} {
		require.Thatf(t, !strings.Contains(got, unwanted), "unnecessary spacing/block %q in %s", unwanted, got)
	}
	for _, wanted := range []string{"- **结果：** passed\n- **命令：**", "- **条件：** works\n- **结果：** passed\n- **证据：** verified"} {
		require.Thatf(t, strings.Contains(got, wanted), "fields not compact: %s", got)
	}
	multiline := workerReportMarkdown(`{"status":"completed","summary":[],"validation":[{"command":"first\n\nlast"}]}`, i18n.English)
	require.That(t, strings.Contains(multiline, "```\nfirst\n\nlast\n```") && strings.Contains(multiline, "**Command:**"), "lost command content", multiline)
}

func TestWorkerReportCodeFenceSafety(t *testing.T) {
	var out strings.Builder
	workerReportFence(&out, "", "echo ``` then ```` end")
	require.That(t, strings.HasPrefix(out.String(), "`````\n"), "unsafe command fence")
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

func TestWorkerContractNarrowPane(t *testing.T) {
	m, _, _, script := workerSession(t, 160, 40)
	items := childItems(30)
	items[0].Text = `{"title":"检查标题","objective":"SELECT_ME","mode":"scout"}`
	script.then(reply(proto.WorkerTranscript{ID: "rec", Revision: 1, Items: items, Busy: true, Model: strings.Repeat("模型", 40)}))
	x, y := taskRowCell(t, m)
	clickDrain(t, m, x, y)
	checkGeometry(t, m, 40, 12)
	mustContain(t, m, "› 任务契约  检查标题")
	mustNotContain(t, m, "SELECT_ME")
	// A live theme switch must update the contract and the selected session together.
	previous := m.inspectorView()[1]
	theme, err := config.LoadTheme("gradient-azure")
	require.NoError(t, err)
	m.setTheme(theme, "gradient-azure")
	active, _, _ := strings.Cut(render.ActiveSessionRow("", 2, m.opts.Theme), "m")
	background := active + "m"
	rows := m.inspectorView()
	require.That(t, !strings.Contains(previous, background), "contract kept the previous theme background")
	require.That(t, strings.HasPrefix(rows[1], " "+background) && !strings.Contains(rows[2], background), "collapsed contract background")
	wheelAt(m, 5, 6, false)
	before := m.inspector.offset
	require.That(t, before > 0 && !m.inspector.worker.follow, "expected a paused recording")
	cx, cy, ok := findText(m, "任务契约")
	require.That(t, ok && cy == 1, "contract moved on scroll")
	clickCell(m, cx, cy)
	checkGeometry(t, m, 40, 12)
	x, y, ok = findText(m, "SELECT_ME")
	require.That(t, ok, "missing contract objective")
	rows = m.inspectorView()
	require.That(t, strings.HasPrefix(ansi.Strip(rows[y]), " 目标："), "contract should have one cell of left padding")
	for i := cy; i <= y; i++ {
		require.Thatf(t, strings.HasPrefix(rows[i], " "+background) && strings.HasSuffix(rows[i], "\x1b[49m "), "contract background on row %d: %q", i, rows[i])
	}
	pressAt(m, x, y)
	dragAt(m, x+8, y)
	got, _ := clipboard(t, releaseAt(m, x+8, y))
	require.Thatf(t, got == "SELECT_ME", "copied %q", got)
	clickCell(m, cx, cy)
	mustNotContain(t, m, "SELECT_ME")
	require.That(t, m.inspector.offset == before && !m.inspector.worker.follow, "lost paused position")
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
	require.That(t, w.items[0].Text == items[0].Text && w.items[1].Text == reportFixture, "recorded items changed")
	// The report is at the end, shown first while following.
	mustContain(t, m, "风险", "未进行真实终端验收", "其他字段")
	mustNotContain(t, m, "## 风险", "## 其他字段", `"risks":`)
	// The contract stays separate from the report even while following.
	mustContain(t, m, "› 任务契约", "修复 **问题**")
	mustNotContain(t, m, "允许修改", "file-4.go")
	cx, cy, ok := findText(m, "任务契约")
	require.That(t, ok && cy == 1 && m.pointerShapeAt(cx, cy) == pointerHand, "contract control")
	clickCell(m, cx, cy)
	mustContain(t, m, "目标： 修复 问题", "允许修改", "file-4.go", "展开剩余 7 项")
	goalX, _, found := findText(m, "目标： 修复 问题")
	require.That(t, found && goalX == m.lay.detailX+2, "contract should start one cell after the divider")
	mustNotContain(t, m, "file-5.go")
	require.That(t, !strings.ContainsRune(screen(m), '\ue000'), "marker left on screen")
	tx, ty, ok := findText(m, "展开剩余 7 项")
	if !ok || m.pointerShapeAt(tx, ty) != pointerHand {
		t.Fatalf("toggle is not a pointer target\n%s", screen(m))
	}
	require.That(t, m.pointerShapeAt(tx-3, ty) != pointerHand, "blank before the toggle is a target")
	clickCell(m, tx, ty)
	mustContain(t, m, "file-5.go", "file-11.go", "收起列表")
	require.That(t, w.inputExpanded[w.inputActions[0].Key], "not expanded")
	// The language switch keeps the expansion and relabels.
	m.setLanguage(i18n.English)
	mustContain(t, m, "Objective: 修复 问题", "Allowed paths", "file-11.go", "Collapse list", "Show 7 more")
	tx, ty, _ = findText(m, "Collapse list")
	clickCell(m, tx, ty)
	mustNotContain(t, m, "Collapse list")
	clickCell(m, cx, cy)
	mustContain(t, m, "› Task contract", "未进行真实终端验收")
	mustNotContain(t, m, "Allowed paths")
	require.That(t, w.follow && !w.contractOpen, "closing contract did not restore following")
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
	require.That(t, len(m.inspector.worker.inputActions) == 0, "unexpected toggles")
}
