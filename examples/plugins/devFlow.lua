-- Prompt templates for everyday coding work. Each command only fills an
-- unsent draft in the client that ran it; review and edit it, then send it
-- yourself. No cards, no events, no state.
--   /review [focus]               read-only review of uncommitted changes
--   /debug <symptom/log>          evidence-first troubleshooting plan
--   /devFlow.handoff [next step]  ask the current session for a handoff note
-- Install: copy to <state-dir>/plugins/devFlow.lua and add "devFlow" to the
-- "plugins" list in mogud.json, then restart mogud or send it SIGHUP.

local LIMIT = 8192 -- ctx:set_editor rejects longer drafts

-- Fences user text with more backticks than it contains, so pasted logs
-- or Markdown cannot close the block early.
local function block(s)
  local run, longest = 0, 2
  for i = 1, #s do
    if s:byte(i) == 96 then
      run = run + 1
      if run > longest then longest = run end
    else
      run = 0
    end
  end
  local fence = ""
  for _ = 0, longest do fence = fence .. "`" end
  return fence .. "text\n" .. s .. "\n" .. fence
end

-- Never cut text: when the draft would be too long, restore the command.
local function offer(ctx, name, text)
  if #text <= LIMIT then
    ctx:set_editor(text)
  else
    ctx:set_editor("/" .. name .. " " .. ctx.args)
    ctx:notify("Draft exceeds the " .. LIMIT .. "-byte limit; your input is back in the editor.")
  end
end

local REVIEW = [[
请只读评审当前工作区未提交的改动（git status、git diff，包括未跟踪文件）。不要修改文件、提交或运行有副作用的命令；没有实际运行的命令不要声称运行过。

]]

-- A newline right after [[ is dropped by Lua, so separators are explicit.
local REVIEW_FORMAT = "\n\n" .. [[按以下格式输出：
1. 结论：可以合并 / 需要修改，并给出一句话理由。
2. 问题：按严重程度排序，每条写明文件和行号、触发条件、影响和修复建议。
3. 测试缺口：还缺哪些验证。
4. 待确认：依赖的假设和不确定之处。
没有发现问题就直接说明，不要凑数。]]

local DEBUG = [[
请帮我排查下面的问题。先收集证据再下结论，不要猜测；没有实际运行的命令不要声称运行过。

现象或日志：
]]

local DEBUG_FORMAT = "\n\n" .. [[按步骤输出：
1. 复现：最小复现步骤，以及预期和实际结果。
2. 证据：要查看的代码、日志或命令，以及从中得出的结论。
3. 根因：基于证据的判断；证据不足时说明还缺什么。
4. 最小修复：只改必要部分，并说明影响范围。
5. 验证：修复后要运行的测试或检查。]]

local HANDOFF = [[
请为当前会话写一份交接稿，让另一个人或新会话可以直接接手。只写本会话中实际发生、能够确认的内容，未验证的标为“未验证”；不要包含 token、密码、密钥或其他秘密。

用一个可直接复制的 Markdown 代码块输出，包含：
- 目标
- 进度：已完成 / 进行中
- 涉及的文件
- 已运行的测试或检查及结果
- 风险与未决问题
- 下一步]]

return {
  id = "devFlow",
  name = "Dev Flow",
  version = "0.2.0",
  description = "Draft a code review with /review, investigate an issue with /debug or prepare a handoff with /devFlow.handoff.",
  descriptionZh = "常用开发提示词模板：/review 审查改动、/debug 排查问题、/devFlow.handoff 生成交接说明",

  onLoad = function(mogu)
    mogu.command("review", function(ctx)
      local focus = "正确性、回归风险、边界条件和测试缺口。"
      if ctx.args ~= "" then focus = "\n" .. block(ctx.args) end
      offer(ctx, "review", REVIEW .. "评审重点：" .. focus .. REVIEW_FORMAT)
    end)

    mogu.command("debug", function(ctx)
      if ctx.args == "" then
        ctx:notify("Usage: /debug <symptom, error message or log>")
        return
      end
      offer(ctx, "debug", DEBUG .. block(ctx.args) .. DEBUG_FORMAT)
    end)

    mogu.command("handoff", function(ctx)
      local text = HANDOFF
      if ctx.args ~= "" then
        text = text .. "\n\n接下来要做的事：\n" .. block(ctx.args)
      end
      offer(ctx, "devFlow.handoff", text)
    end)
  end,
}
