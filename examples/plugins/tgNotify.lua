-- @name Telegram 通知
-- @description 把完成、失败、中止、等待输入和审批事件发到 Telegram。需在 plugins/config.json 的 tgNotify 分组中配置 tg_token 和 tg_chat。
-- Messages are plain text (no Markdown). The daemon holds the bot token and
-- sends the request; Lua only builds the message.
local LIMIT = 4000 -- bytes; never more than Telegram's 4096 characters

-- Cut s to at most n bytes without splitting a UTF-8 character.
local function clip(s, n)
  if type(s) ~= "string" or s == "" then return "" end
  if string.len(s) <= n then return s end
  local i = n - 3 -- room for "…"
  while i > 0 do
    local b = string.byte(s, i + 1)
    if b < 128 or b >= 192 then break end -- not a continuation byte
    i = i - 1
  end
  return string.sub(s, 1, i) .. "…"
end

-- The sandbox has no table library.
local function join(list, sep)
  local out = ""
  for i, v in ipairs(list) do
    out = i == 1 and v or out .. sep .. v
  end
  return out
end

local function duration(ms)
  if type(ms) ~= "number" or ms <= 0 then return "" end
  local s = math.floor(ms / 1000)
  if s < 60 then return s .. " 秒" end
  return math.floor(s / 60) .. " 分 " .. (s % 60) .. " 秒"
end

local HEAD = {
  ["turn.completed"] = "✅ 已完成",
  ["turn.failed"] = "❌ 失败",
  ["turn.cancelled"] = "⏹ 已中止",
  ["input.required"] = "❓ 等待你回答",
  ["approval.required"] = "🔐 等待审批",
}

local function message(e)
  local p = e.payload
  local s = p.session or {}
  local turn = p.turn or {}
  local lines = {}
  local function add(label, text, n)
    text = clip(text, n)
    if text ~= "" then lines[#lines + 1] = label .. text end
  end

  local head = HEAD[e.event] .. " · " .. clip(s.project ~= "" and s.project or "未知项目", 120)
  local took = duration(turn.durationMs)
  if took ~= "" and string.sub(e.event, 1, 5) == "turn." then head = head .. "（" .. took .. "）" end
  lines[1] = head
  local input = turn.input or ""
  if s.title ~= input then add("会话：", s.title, 200) end -- the title is often the first prompt
  add("输入：", input, 300)

  if e.event == "turn.completed" then
    add("回复：\n", turn.output, 3000)
  elseif e.event == "turn.failed" then
    add("原因：", p.error and p.error.message, 500)
  elseif e.event == "input.required" then
    for i, q in ipairs(p.questions or {}) do
      if i > 5 then lines[#lines + 1] = "……" break end
      add(i .. ". ", q.question, 400)
      local opts = {}
      for j, o in ipairs(q.options or {}) do
        if j > 8 then break end
        opts[#opts + 1] = clip(o, 80)
      end
      if #opts > 0 then lines[#lines + 1] = "   选项：" .. join(opts, " / ") end
    end
  elseif e.event == "approval.required" then
    local a = p.approval or {}
    add("操作：", a.title, 300)
    add("", a.description, 1500)
  end
  return clip(join(lines, "\n"), LIMIT)
end

return {
  id = "tgNotify",
  setup = function(mogu)
    local function send(e)
      -- e.payload exists only while the tgNotify group in plugins/config.json is valid.
      if not e.payload then return end
      mogu.http.post("sendMessage", { json = {
        chat_id = mogu.config.tg_chat,
        text = message(e),
        link_preview_options = { is_disabled = true },
      } })
    end
    mogu.on("turn.completed", send)
    mogu.on("turn.failed", send)
    mogu.on("turn.cancelled", send)
    mogu.on("input.required", send)
    mogu.on("approval.required", send)
  end,
}
