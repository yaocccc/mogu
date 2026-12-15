-- @name Context
-- @version 0.1.0
-- @description Inspect live Pi context usage, active tools and injected skills with /context.
-- @descriptionZh 用 /context 查看当前 Pi 会话的上下文用量、可用工具和已注入的技能。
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

local function overview(data)
  local used, window = data.usedTokens, data.contextWindow
  local blocks = { { kind = "heading", text = data.model or "Model unavailable" } }
  if used and window and window > 0 then
    local fraction = used / window
    blocks[#blocks + 1] = {
      kind = "meter", value = math.min(1, fraction),
      text = number(used) .. " / " .. number(window) .. " tokens",
    }
  else
    blocks[#blocks + 1] = text("Used: " .. number(used) .. "  ·  Window: " .. number(window))
  end
  blocks[#blocks + 1] = {
    kind = "table", rows = {
      { "Component", "Est. tokens" },
      { "System prompt (excluding skills)", estimate(data.promptTokens) },
      { "Active tool definitions", estimate(data.toolTokens) },
      { "Injected skill catalog", estimate(data.skillTokens) },
    },
  }
  blocks[#blocks + 1] = text("Usage comes from Pi. Estimates use roughly 4 characters per token and are not added to usage. Skill estimates include XML, not skill file contents.")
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

local function catalog(title, count, entries, addDetail)
  local tab = { title = title .. " (" .. (count or "—") .. ")" }
  local items = {}
  for i, entry in ipairs(entries) do
    if i > 200 then break end
    local detail = { text(entry.description or "Description unavailable.") }
    if addDetail then addDetail(detail, entry) end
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
  version = "0.1.0",
  setup = function(mogu)
    mogu.command("context", function(ctx)
      local data = ctx.data
      if not data or type(data.tools) ~= "table" or type(data.skills) ~= "table" then
        ctx:notify(unavailable[ctx.unavailable] or unavailable.unavailable)
        return
      end
      ctx:panel({
        title = "Context",
        tabs = {
          overview(data),
          catalog("Tools", data.toolCount, data.tools, parameters),
          catalog("Skills", data.skillCount, data.skills),
        },
      })
    end, { snapshot = true })
  end,
}
