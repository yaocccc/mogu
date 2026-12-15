-- @name Context
-- @version 0.2.0
-- @description Inspect live Pi context usage, tools, skills and active messages with /context.
-- @descriptionZh 用 /context 查看当前 Pi 会话的上下文用量、工具、技能和活跃消息。
-- Enable this plugin in Mogu and load the companion context.ts extension in Pi.

local unavailable = {
  no_session = "Select a Pi session, then run /context again.",
  not_live = "This session is not live. Resume it in Pi, then run /context again.",
  unsupported = "Select a live Pi session with the context.ts extension loaded.",
  unavailable = "No snapshot. Load context.ts in Pi, reload the extensions, then retry /context.",
}

local function text(s)
  return { kind = "text", text = s }
end

local function number(n)
  if not n then return "Unavailable" end
  local s, suffix = tostring(n), ""
  while #s > 3 do
    suffix = "," .. s:sub(-3) .. suffix
    s = s:sub(1, -4)
  end
  return s .. suffix
end

local function estimate(n)
  if not n then return "Unavailable" end
  return "≈" .. number(n)
end

local function messages(data)
  local blocks = { { kind = "heading", text = "Active messages" } }
  local count, tokens
  if type(data.messages) == "table" then
    local rows = { { "Role", "Count", "Est. tokens" } }
    local function add(label, group)
      group = group or {}
      rows[#rows + 1] = { label, number(group.count), estimate(group.tokens) }
      count = count and group.count and count + group.count
      tokens = tokens and group.tokens and tokens + group.tokens
    end
    count, tokens = 0, 0
    add("User", data.messages.user)
    add("Assistant", data.messages.assistant)
    add("Tool outputs", data.messages.toolResult)
    add("Summaries", data.messages.summary)
    add("Other", data.messages.other)
    rows[#rows + 1] = { "Total", number(count), estimate(tokens) }
    blocks[#blocks + 1] = { kind = "table", rows = rows }
    blocks[#blocks + 1] = text("Current Pi context only, excluding the system prompt. Other includes custom messages and shell commands in context.")
  else
    blocks[#blocks + 1] = text("Message breakdown unavailable.")
  end
  blocks[#blocks + 1] = { kind = "heading", text = "Latest assistant usage" }
  blocks[#blocks + 1] = text("Cache read: " .. number(data.cacheRead) .. "  ·  Cache write: " .. number(data.cacheWrite))
  blocks[#blocks + 1] = text("Cache tokens are not added to context usage.")
  return { title = "Messages", blocks = blocks }, count, tokens
end

local function overview(data, messageCount, messageTokens)
  local used, window = data.usedTokens, data.contextWindow
  local blocks = { { kind = "heading", text = data.model or "Model unavailable" } }
  if used and window and window > 0 then
    local fraction = used / window
    blocks[#blocks + 1] = {
      kind = "meter", value = math.min(1, fraction),
      text = number(used) .. " / " .. number(window) .. " tokens",
    }
    blocks[#blocks + 1] = text("Free window: " .. number(math.max(0, window - used)) .. " tokens")
  else
    blocks[#blocks + 1] = text("Used: " .. number(used) .. "  ·  Window: " .. number(window))
  end
  local total = data.promptTokens and data.toolTokens and data.skillTokens and messageTokens
    and data.promptTokens + data.toolTokens + data.skillTokens + messageTokens
  local rows = { { "Component", "Est. tokens" } }
  if total and total > 0 then rows[1][3] = "Est. share" end
  local function add(label, tokens)
    local row = { label, estimate(tokens) }
    if total and total > 0 then row[3] = math.floor(1000 * tokens / total + 0.5) / 10 .. "%" end
    rows[#rows + 1] = row
  end
  add("System prompt (excluding skills)", data.promptTokens)
  add("Active tool definitions", data.toolTokens)
  add("Injected skill catalog", data.skillTokens)
  add(messageCount and "Active messages (" .. number(messageCount) .. ")" or "Active messages", messageTokens)
  blocks[#blocks + 1] = { kind = "table", rows = rows }
  blocks[#blocks + 1] = text("Usage comes from Pi. Shares compare the four estimates, not reported usage. Estimates use roughly 4 characters per token. Skills include catalog XML, not file contents.")
  return { title = "Overview", blocks = blocks }
end

local function parameters(detail, tool)
  local count = tool.paramCount
  if not count or count == 0 then
    detail[#detail + 1] = text(count == 0 and "No parameters." or "Parameters unavailable.")
    return
  end
  local rows = { { "Parameter", "Type", "Required" } }
  for _, param in ipairs(tool.params) do
    rows[#rows + 1] = { param.name, param.type, param.required and "Yes" or "No" }
  end
  detail[#detail + 1] = { kind = "table", rows = rows }
  if #tool.params < count then
    detail[#detail + 1] = text("Showing " .. #tool.params .. " of " .. count .. " parameters.")
  end
end

local function catalog(title, count, entries, total, addDetail)
  local tab = { title = title .. " (" .. (count or "—") .. ")" }
  local items = {}
  for i, entry in ipairs(entries) do
    if i > 200 then break end
    local detail = { text(entry.description or "Description unavailable.") }
    if addDetail then addDetail(detail, entry) end
    if total and total > 0 and entry.tokens and entry.tokens <= total then
      detail[#detail + 1] = { kind = "meter", text = "Est. share of catalog", value = entry.tokens / total }
    end
    items[i] = { title = entry.name, value = estimate(entry.tokens), detail = detail }
  end
  if #items > 0 then tab.items = items end
  if not count then
    tab.blocks = { text(title .. " unavailable.") }
  elseif count == 0 then
    tab.blocks = { text("None in the current context.") }
  elseif #items < count then
    tab.blocks = { text("Showing " .. #items .. " of " .. count .. " within snapshot limits.") }
  end
  return tab
end

return {
  id = "context",
  name = "Context",
  version = "0.2.0",
  setup = function(mogu)
    mogu.command("context", function(ctx)
      local data = ctx.data
      if not data or type(data.tools) ~= "table" or type(data.skills) ~= "table" then
        ctx:notify(unavailable[ctx.unavailable] or unavailable.unavailable)
        return
      end
      local messageTab, count, tokens = messages(data)
      ctx:panel({
        title = "Context",
        tabs = {
          overview(data, count, tokens),
          catalog("Tools", data.toolCount, data.tools, data.toolTokens, parameters),
          catalog("Skills", data.skillCount, data.skills, data.skillTokens),
          messageTab,
        },
      })
    end, { snapshot = true })
  end,
}
