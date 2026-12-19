-- Mogu supplies the standard event and sends the JSON POST. This script owns
-- the Telegram configuration, HTML template, URL and request body.
local LIMIT = 4000 -- before HTML escaping; Telegram counts characters after parsing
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

-- Only the template contributes markup. Copy unchanged runs and batch the
-- replacements: the sandbox has neither string.gsub nor table.concat.
local entities = { [38] = "&amp;", [60] = "&lt;", [62] = "&gt;" }
local function html(s, bullets)
  local byte, sub = string.byte, string.sub
  local out, chunk, start = "", "", 1
  for i = 1, #s do
    local b = byte(s, i)
    local replacement = entities[b]
    if bullets and (b == 45 or b == 42) and byte(s, i + 1) == 32
        and (i == 1 or byte(s, i - 1) == 10) then
      replacement = "•"
    end
    if replacement then
      chunk = chunk .. sub(s, start, i - 1) .. replacement
      start = i + 1
      if #chunk >= 256 then out, chunk = out .. chunk, "" end
    end
  end
  return out .. chunk .. sub(s, start)
end

-- The sandbox has no pattern matching: validate byte by byte, so that the
-- token and chat can never change the URL's path or query.
local function digit(b) return b >= 48 and b <= 57 end
local function word(b) return digit(b) or (b >= 65 and b <= 90) or (b >= 97 and b <= 122) or b == 95 end

-- "<bot id>:<secret>": digits, a colon, then letters, digits, "_" or "-".
local function valid_token(s)
  if type(s) ~= "string" or string.len(s) > 256 then return false end
  local colon
  for i = 1, string.len(s) do
    local b = string.byte(s, i)
    if colon then
      if not (word(b) or b == 45) then return false end
    elseif b == 58 and i > 1 then
      colon = i
    elseif not digit(b) then
      return false
    end
  end
  return colon ~= nil and colon < string.len(s)
end

-- A numeric chat ID (as a JSON integer up to 2^53-1, or as a string of any
-- length) or "@channel". Returns the ID as a string, or nil.
local function chat_id(v)
  if type(v) == "number" then
    if v ~= math.floor(v) or v == 0 or math.abs(v) > 9007199254740991 then return nil end
    return tostring(v) -- integers print without an exponent
  end
  if type(v) ~= "string" or v == "" or string.len(v) > 128 then return nil end
  if string.byte(v, 1) == 64 then -- "@"
    if string.len(v) == 1 then return nil end
    for i = 2, string.len(v) do
      if not word(string.byte(v, i)) then return nil end
    end
    return v
  end
  local first = string.byte(v, 1) == 45 and 2 or 1 -- optional "-"
  if first > string.len(v) or string.byte(v, first) == 48 then return nil end
  for i = first, string.len(v) do
    if not digit(string.byte(v, i)) then return nil end
  end
  return v
end

-- Returns the request URL and chat, or nil when not configured. An invalid
-- group fails onLoad with a fixed message that never contains the token.
local function target(c)
  for k in pairs(c) do
    if k ~= "tg_token" and k ~= "tg_chat" then error("invalid Telegram configuration") end
  end
  local token, chat = c.tg_token, c.tg_chat
  if (token == nil and chat == nil) or (token == "" and chat == "") then return nil end
  chat = chat_id(chat)
  if not valid_token(token) or not chat then error("invalid Telegram configuration") end
  return "https://api.telegram.org/bot" .. token .. "/sendMessage", chat
end

local function duration(ms)
  if type(ms) ~= "number" or ms <= 0 then return "" end
  local s = math.floor(ms / 1000)
  if s < 60 then return s .. " 秒" end
  return math.floor(s / 60) .. " 分 " .. (s % 60) .. " 秒"
end

local HEAD = {
  ["turn.completed"] = "✅ <b>已完成</b>",
  ["turn.failed"] = "❌ <b>失败</b>",
  ["turn.cancelled"] = "⏹ <b>已中止</b>",
  ["input.required"] = "❓ <b>等待你回答</b>",
  ["approval.required"] = "🔐 <b>等待审批</b>",
}

local function message(e)
  local p = e.payload
  local s, turn = p.session or {}, p.turn or {}
  local out = HEAD[e.event]
  local left = LIMIT - #out - #"\n…"
  -- Budget whole fields before escaping. Never split a tag or an entity.
  local function add(prefix, text, n, suffix, bullets)
    if not text or text == "" or left < 0 then return end
    suffix = suffix or ""
    local room = left - #prefix - #suffix
    if room < 3 then
      out, left = out .. "\n…", -1
      return
    end
    text = clip(text, math.min(n, room))
    left = room - #text
    out = out .. prefix .. html(text, bullets) .. suffix
  end

  add(" · <code>", s.project, 120, "</code>")
  if string.sub(e.event, 1, 5) == "turn." then add(" · ", duration(turn.durationMs), 64) end
  if s.title ~= turn.input then add("\n<b>", s.title, 200, "</b>") end
  add("\n\n<blockquote expandable>", turn.input, 600, "</blockquote>")

  if e.event == "turn.completed" then
    add("\n\n", turn.output, 3000, "", true)
  elseif e.event == "turn.failed" then
    add("\n\n<b>失败原因</b>\n", p.error and p.error.message, 1000)
  elseif e.event == "input.required" then
    for i, q in ipairs(p.questions or {}) do
      if i > 5 then add("\n", "…", 3) break end
      add("\n\n<b>" .. i .. ". ", q.question, 400, "</b>")
      for j, option in ipairs(q.options or {}) do
        if j > 8 then add("\n", "…", 3) break end
        add("\n• ", option, 80)
      end
    end
  elseif e.event == "approval.required" then
    local a = p.approval or {}
    add("\n\n<b>", a.title, 300, "</b>")
    add("\n<pre>", a.description, 1500, "</pre>")
  end
  return out
end

local EVENTS = { "turn.completed", "turn.failed", "turn.cancelled", "input.required", "approval.required" }

return {
  id = "tgNotify",
  name = "Telegram Notify",
  version = "0.2.0",
  description = "Send turn results, input requests and approvals to Telegram. Configure tg_token and tg_chat in this plugin’s group in plugins/config.json.",
  descriptionZh = "把完成、失败、中止、等待输入和审批事件发到 Telegram。需在 plugins/config.json 中以本插件 ID 为名的分组里配置 tg_token 和 tg_chat。",
  onLoad = function(mogu)
    local url, chat = target(mogu.config or {})
    if not url then return end -- not configured: no subscriptions, no event bodies
    local function send(e)
      if not e.payload then return end
      mogu.http.post(url, { json = {
        chat_id = chat,
        text = message(e),
        parse_mode = "HTML",
        link_preview_options = { is_disabled = true },
      } })
    end
    for _, name in ipairs(EVENTS) do
      mogu.on(name, send, { payload = true })
    end
  end,
}
