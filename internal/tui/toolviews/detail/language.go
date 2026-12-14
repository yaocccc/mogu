package detail

import (
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
)

// labels holds the Chinese copy of Mogu's fixed English tool-view labels.
// Keys are the literal English labels; tool data never goes through Label.
var labels = map[string]string{
	// Shared
	"Output": "输出", "Search": "搜索", "Fetch": "抓取", "Parameters": "参数", "Result": "结果", "Summary": "摘要", "Error": "错误",
	"Title": "标题", "Mode": "模式", "Content": "内容", "Excerpt": "摘录", "Request": "请求",
	"(none)": "（无）", "Custom · ": "自定义 · ", "Duration · ": "耗时 · ",
	// Worker
	"Tasks · %d": "任务 · %d", "%s Task %d · %s": "%s 任务 %d · %s", "Activity · %d": "活动 · %d",
	"Task": "任务", "Status": "状态", "Preset": "档位", "Phase": "阶段",
	"See Task %d result above": "见上方任务 %d 的结果", "◦ Title": "◦ 标题", "Objective": "目标",
	"⋯ Progress": "⋯ 进度", "Task details": "任务详情", "Usage": "用量", "Validation": "验证",
	"Acceptance": "验收", "Changed files": "改动文件", "Findings": "发现", "Risks": "风险",
	"Brief details · full session record unavailable": "简要详情 · 完整会话记录不可用",
	// ask_question
	"■ Cancelled": "■ 已取消", "⋯ Waiting for answer": "⋯ 等待回答", "Questions": "问题",
	"Answers": "回答", "Prompt details": "提问详情", "Question": "问题", "Answer details": "回答详情",
	"Original prompt": "原始提问", "◦ Question": "◦ 问题", "Single choice": "单选",
	"Multiple choices": "多选", "⋯ No answer recorded": "⋯ 没有记录回答",
	// update_plan
	"Plan": "计划", "Plan preview · not recorded": "计划预览 · 未记录", "(empty plan)": "（空计划）",
	"Progress evidence · submitted": "进度证据 · 已提交", "Task status": "任务状态",
	"Completion boundary": "完成边界", "Completed step IDs": "已完成步骤 ID", "Progress recorded": "已记录进度",
	// Web tools
	"Queries": "查询", "Query": "查询", "Succeeded": "成功", "Results": "结果数", "Search ID": "搜索 ID",
	"Content ID": "内容 ID", "Providers by query": "各查询的提供方", "Curated queries": "精选查询",
	"Upstream output truncated · retrieve stored content for more": "上游输出已截断 · 可读取已存内容查看更多",
	"Upstream output complete":                                     "上游输出完整", "Original characters": "原始字符数",
	"Returned characters": "返回字符数", "Omitted characters": "省略字符数", "Sources": "来源",
	"Source": "来源", "Media type": "媒体类型", "HTTP status": "HTTP 状态", "Characters": "字符数",
	"Bytes": "字节数", "Shown bytes": "显示字节数", "Lines": "行数", "Shown lines": "显示行数",
	"Images": "图片数", "Source check": "来源核查", "Claim": "论断", "Research ID": "研究 ID",
	"Passages": "段落数", "Searches": "搜索次数", "Artifact ID": "产物 ID", "Research query": "研究查询",
	"Provider": "提供方", "Cited passages": "引用段落", "Research errors": "研究错误",
	"Artifact metadata": "产物元数据", "Stored content": "已存内容", "Response ID": "响应 ID",
	"Kind": "类型", "Stored characters": "已存字符数", "Offset": "偏移", "Page limit": "每页上限",
	"Next offset": "下一偏移", "Match mode": "匹配模式", "Find passages": "查找段落",
	"Web access": "网络访问", "● Enabling configured tools": "● 正在启用已配置的工具",
	"Enabled tools": "已启用工具", "Unavailable tools": "不可用工具", "Still inactive": "仍未启用",
	"Activation error": "启用错误", "No activation result recorded": "没有记录启用结果",
	// obs_recall
	"Stored observation": "已存观察结果", "Observation ID": "观察 ID", "Byte offset": "字节偏移",
	"Chunk bytes": "分块字节数", "Chunk lines": "分块行数", "Next byte offset": "下一字节偏移",
	"✓ End of observation":                            "✓ 已到结尾",
	"→ More available · continue at next byte offset": "→ 还有更多 · 从下一字节偏移继续",
	"(empty excerpt)":                                 "（摘录为空）", "● Reading stored observation": "● 正在读取已存观察结果",
	"No excerpt recorded": "没有记录摘录",
}

// statuses translates known protocol status values for display only; logic
// always compares the raw value. Unknown values are shown unchanged.
var statuses = map[string]string{
	"running": "运行中", "queued": "排队中", "completed": "已完成", "failed": "失败",
	"blocked": "受阻", "cancelled": "已取消", "canceled": "已取消", "cancelling": "取消中",
	"unknown": "未知", "passed": "通过", "pending": "待办", "in_progress": "进行中",
	"waiting": "等待中", "returned": "已返回",
}

// Label returns theme-language copy for a fixed English label.
func Label(theme config.Theme, en string) string {
	if zh, ok := labels[en]; ok && theme.Language == i18n.Chinese {
		return zh
	}
	return en
}

// StatusLabel returns theme-language copy for a status value.
func StatusLabel(theme config.Theme, status string) string {
	if zh, ok := statuses[status]; ok && theme.Language == i18n.Chinese {
		return zh
	}
	return status
}

// L translates a fixed label for this renderer's theme.
func (v *Renderer) L(en string) string { return Label(v.Theme, en) }
