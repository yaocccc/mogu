package view

import "fmt"

// Known notice codes. A session.notify event may carry one of them with its
// NoticeParams so every client can show the fact in its own language; the
// event's Message always holds a ready-made text for clients that do not.
const (
	NoticeAutonamed           = "autoname.renamed"
	NoticeRedacted            = "filter.redacted"
	NoticeContextReady        = "context.ready"
	NoticeContextApplied      = "context.applied"
	NoticeContextFailed       = "context.failed"
	NoticeWorkerSettingsSaved = "worker.settings-saved"
	NoticeWorkerSettingsError = "worker.settings-error"
	NoticeCodexSettingsSaved  = "codex.settings-saved"
	NoticeCodexInvalidLevel   = "codex.settings-invalid-level"
	NoticeCodexSettingsError  = "codex.settings-error"
)

// NoticeParams are the facts a known notice code needs. Only the fields used
// by the code are set (see NoticeFacts); everything else stays empty.
type NoticeParams struct {
	Name          string  `json:"name,omitempty"`
	Path          string  `json:"path,omitempty"`
	Reason        string  `json:"reason,omitempty"`
	Message       string  `json:"message,omitempty"`
	Level         string  `json:"level,omitempty"`
	ContextTokens float64 `json:"contextTokens,omitempty"`
	DurationMS    float64 `json:"durationMs,omitempty"`
	GenerationMS  float64 `json:"generationMs,omitempty"`
	BeforeTokens  float64 `json:"beforeTokens,omitempty"`
	AfterTokens   float64 `json:"afterTokens,omitempty"`
}

// NoticeFacts keeps only the parameters that code uses. It reports false for
// an unknown code, whose facts must not be passed on.
func NoticeFacts(code string, p NoticeParams) (NoticeParams, bool) {
	var out NoticeParams
	switch code {
	case NoticeAutonamed:
		out.Name, out.ContextTokens, out.DurationMS = p.Name, p.ContextTokens, p.DurationMS
	case NoticeRedacted:
		out.Path = p.Path
	case NoticeContextReady:
		out.GenerationMS = p.GenerationMS
	case NoticeContextApplied:
		out.BeforeTokens, out.AfterTokens, out.GenerationMS, out.DurationMS = p.BeforeTokens, p.AfterTokens, p.GenerationMS, p.DurationMS
	case NoticeContextFailed:
		out.DurationMS, out.Reason = p.DurationMS, p.Reason
	case NoticeWorkerSettingsSaved, NoticeCodexInvalidLevel:
	case NoticeWorkerSettingsError, NoticeCodexSettingsError:
		out.Message = p.Message
	case NoticeCodexSettingsSaved:
		out.Level = p.Level
	default:
		return NoticeParams{}, false
	}
	return out, true
}

// NoticeText formats a known notice in Chinese when lang is "zh" and in
// English otherwise. Parameter values (names, paths, reasons, messages) are
// inserted as they are. It reports false for an unknown code.
func NoticeText(code string, p NoticeParams, lang string) (string, bool) {
	p, ok := NoticeFacts(code, p)
	if !ok {
		return "", false
	}
	zh := lang == "zh"
	pick := func(en, cn string) string {
		if zh {
			return cn
		}
		return en
	}
	switch code {
	case NoticeAutonamed:
		return fmt.Sprintf(pick("Session auto-named: %s [%.0f tokens %.1fs]", "会话已自动命名：%s [%.0f tokens %.1fs]"), p.Name, p.ContextTokens, p.DurationMS/1000), true
	case NoticeRedacted:
		return pick("Sensitive file content hidden: ", "已隐藏敏感文件内容：") + p.Path, true
	case NoticeContextReady:
		return fmt.Sprintf(pick("Context summary ready (generated in %.1fs); it applies at the next safe boundary.",
			"上下文摘要已就绪，生成耗时 %.1fs；将在下一个安全边界应用。"), p.GenerationMS/1000), true
	case NoticeContextApplied:
		change := pick("unchanged", "不变")
		if delta := p.BeforeTokens - p.AfterTokens; delta != 0 {
			direction := pick("down", "减少")
			if delta < 0 {
				direction, delta = pick("up", "增加"), -delta
			}
			change = fmt.Sprintf("%s %.0f", direction, delta)
			if p.BeforeTokens > 0 {
				change += fmt.Sprintf(pick(", %.1f%%", "，%.1f%%"), delta/p.BeforeTokens*100)
			}
		}
		return fmt.Sprintf(pick("Context compacted: about %.0f → %.0f tokens (%s); generated in %.1fs, %.1fs in total including the wait for a safe boundary. New messages were kept.",
			"上下文已压缩：约 %.0f → %.0f tokens（%s）；生成 %.1fs，总耗时 %.1fs（含等待安全边界）。新增消息已保留。"),
			p.BeforeTokens, p.AfterTokens, change, p.GenerationMS/1000, p.DurationMS/1000), true
	case NoticeContextFailed:
		return fmt.Sprintf(pick("Background context compaction did not finish (%.1fs); the current conversation is not affected. Reason: %s",
			"后台上下文压缩未完成（耗时 %.1fs），当前对话不受影响。原因：%s"), p.DurationMS/1000, p.Reason), true
	case NoticeWorkerSettingsSaved:
		return pick("Worker settings saved; they apply to the next tasks", "Worker 设置已保存，后续任务立即生效"), true
	case NoticeWorkerSettingsError:
		return pick("Saving Worker settings failed: ", "Worker 设置保存失败：") + p.Message, true
	case NoticeCodexSettingsSaved:
		return pick("Codex tier set to ", "Codex 档位已设为 ") + p.Level, true
	case NoticeCodexInvalidLevel:
		return pick("Codex setting failed: invalid tier", "Codex 设置失败：无效的档位"), true
	case NoticeCodexSettingsError:
		return pick("Saving the Fast setting failed: ", "保存 Fast 配置失败：") + p.Message, true
	}
	return "", false
}
