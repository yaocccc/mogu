local function text(s, tone)
  return { kind = "text", text = s, tone = tone }
end

local function heading(s)
  return { kind = "heading", text = s }
end

local function number(n)
  -- Lua numbers lose integer precision above 2^53. Keep the scale, not spurious digits.
  if n >= 2^53 then
    local exponent = 0
    while n >= 10 do
      n, exponent = n / 10, exponent + 1
    end
    return math.floor(n * 10000 + 0.5) / 10000 .. "e" .. exponent
  end
  local s, suffix = tostring(n), ""
  while #s > 3 do
    suffix = "," .. s:sub(-3) .. suffix
    s = s:sub(1, -4)
  end
  return s .. suffix
end

local function percent(n)
  if n > 0 and n < 0.1 then return "<0.1%" end
  if n > 100 and n < 100.1 then return ">100%" end
  if n >= 1000 then return number(math.floor(n)) .. "%" end
  return math.floor(n * 10 + 0.5) / 10 .. "%"
end

local function reading(data)
  local used, window, pct = data.usedTokens, data.contextWindow, data.contextPercent
  if used and window and window > 0 then
    local label = number(used) .. " / " .. number(window) .. " tokens"
    if used <= window then return { kind = "meter", percent = 100 * used / window, label = label } end
    return text(label .. " · Over window (" .. percent(100 * used / window) .. ")", "warning")
  end
  local label = used and number(used) .. " tokens" or ""
  if pct then label = label .. (used and " · " or "") .. percent(pct) end
  if label == "" then label = "unknown" end
  if window then label = label .. " · Window: " .. number(window) .. " tokens" end
  return text("Used: " .. label, pct and pct > 100 and "warning" or nil)
end

local function breakdown(groups)
  local count, total = 0, 0
  for _, group in pairs(groups) do
    count, total = count + group.count, total + group.tokens
  end
  if count == 0 then return text("No history blocks to estimate.") end
  local rows = { { "Category", "Blocks", "Est. tokens", "Share" } }
  local function add(label, group)
    if group.count == 0 then return end
    local share = total > 0 and percent(100 * group.tokens / total) or "—"
    rows[#rows + 1] = { label, number(group.count), number(group.tokens), share }
  end
  add("User", groups.user)
  add("Assistant", groups.assistant)
  add("Thinking", groups.thinking)
  add("Tools", groups.tool)
  add("Other", groups.other)
  add("Total", { count = count, tokens = total })
  return { kind = "table", table = rows }
end

local categories = {
  { "system", "System prompt" }, { "instructions", "Instructions" },
  { "skills", "Skills" }, { "tools", "Tool definitions" },
  { "user", "User" }, { "assistant", "Assistant" }, { "thinking", "Thinking" },
  { "calls", "Tool calls" }, { "output", "Tool output" },
  { "extensions", "Extensions" }, { "compacted", "Summaries" }, { "other", "Other" },
}

local function recordedTable(recorded)
  local estimates, total = recorded.categories or {}, 0
  for _, category in ipairs(categories) do
    total = total + (estimates[category[1]] or 0)
  end
  local rows = { { "Category", "Est. tokens", "Share" } }
  local function add(label, tokens)
    if not tokens then return end
    local share = total > 0 and percent(100 * tokens / total) or "—"
    rows[#rows + 1] = { label, number(tokens), share }
  end
  for _, category in ipairs(categories) do
    add(category[2], estimates[category[1]])
  end
  if #rows == 1 then return text("No recorded estimates.") end
  add("Total", total)
  return { kind = "table", table = rows }
end

local function historyTable(blocks, data)
  blocks[#blocks + 1] = heading("Mogu history estimates")
  if data.partial then
    blocks[#blocks + 1] = text("Partial · some history was skipped, unconfirmed or grouped.", "warning")
  end
  blocks[#blocks + 1] = breakdown(data.groups)
end

local function overview(data)
  local title = data.phase == "cold" and "Last recorded context" or "Session context"
  title = title .. " · " .. (data.driver or "unknown driver") .. " · " .. data.phase
  if data.model then title = title .. " · " .. data.model end
  local blocks = { heading(title), reading(data) }
  if data.recorded then
    blocks[#blocks + 1] = heading("Recorded context estimates")
    if data.recorded.partial then
      blocks[#blocks + 1] = text("Partial · some recorded data is missing or filtered.", "warning")
    end
    blocks[#blocks + 1] = recordedTable(data.recorded)
    blocks[#blocks + 1] = text("Shares use the recorded total, not window usage or live input.", "muted")
  else
    historyTable(blocks, data)
    blocks[#blocks + 1] = text("Shares compare the estimates shown, not the context window.", "muted")
  end
  return { key = "overview", title = "Overview", blocks = blocks }
end

local function usage(detail, tool)
  if not tool then
    detail[#detail + 1] = text("No observed tool blocks.")
    return
  end
  detail[#detail + 1] = text("Blocks: " .. number(tool.count) .. "\nEst. tokens: " .. number(tool.tokens))
  detail[#detail + 1] = text("Errors: " .. number(tool.errors) .. "\nRunning: " .. number(tool.running))
end

local function tools(data)
  local items, observed, declared = {}, {}, {}
  for _, tool in ipairs(data.tools) do
    if tool.name then observed[tool.name] = tool end
  end
  for _, def in ipairs(data.recorded and data.recorded.tools or {}) do
    declared[def.name] = true
    -- Plain text only: descriptions are backend data, not inline markup.
    local detail = {
      text(def.description or "No recorded description."),
      text("Recorded definition: ≈" .. number(def.tokens) .. " tokens"),
      heading("History"),
    }
    usage(detail, observed[def.name])
    items[#items + 1] = { text = def.name, meta = "Def ≈" .. number(def.tokens), blocks = detail }
  end
  for _, tool in ipairs(data.tools) do
    if not declared[tool.name] then
      local detail = {}
      if data.recorded then detail[1] = text("History only · no matching recorded definition.") end
      usage(detail, tool)
      items[#items + 1] = {
        text = tool.name or "Unnamed / grouped",
        meta = (data.recorded and "Hist ≈" or "≈") .. number(tool.tokens),
        blocks = detail,
      }
    end
  end
  local partial = data.partial or (data.recorded and data.recorded.partial)
  if #items == 0 then
    local empty = data.recorded and "No definitions or history blocks to show." or "No tool blocks to show."
    if partial then empty = "Partial · " .. empty end
    return { key = "tools", title = "Tools", blocks = { text(empty, partial and "warning" or nil) } }
  end
  local label = partial and text("Partial · est. tokens", "warning") or text("Est. tokens", "muted")
  -- Up to 64 definitions, 64 distinct history names and one grouped row.
  local blocks = { label, { kind = "list", rows = items } }
  local count = #items
  if count > 128 then
    blocks[3] = { kind = "list", rows = { items[129] } }
    items[129] = nil
  end
  return { key = "tools", title = "Tools (" .. count .. ")", blocks = blocks }
end

local function history(data)
  local blocks = {}
  if data.recorded then
    historyTable(blocks, data)
    blocks[#blocks + 1] = text("Across pages, not model input. A block can pair a call and result. Shares use history estimates.", "muted")
  else
    blocks = {
      heading(data.partial and "Scope · partial history" or "Scope"),
      text("Mogu estimates history across pages, not the model's actual input. Blocks are not messages or billed tokens. A tool call and its result can share a block."),
      text("The Tools tab shows tools seen in this history, not all available tools."),
      text("Unavailable: system prompt, injected skills, tool definitions and model input after compaction."),
    }
  end
  if data.cacheRead or data.cacheWrite then
    blocks[#blocks + 1] = heading("Cumulative session cache · tokens")
    if data.cacheRead then blocks[#blocks + 1] = text("Cache read: " .. number(data.cacheRead)) end
    if data.cacheWrite then blocks[#blocks + 1] = text("Cache write: " .. number(data.cacheWrite)) end
    blocks[#blocks + 1] = text("May include other branches. Not added to context usage.", "muted")
  end
  return { key = "history", title = "History", blocks = blocks }
end

return {
  id = "context",
  name = "Context",
  version = "0.5.0",
  description = "Use /context to inspect window usage, recorded context, tool definitions and history estimates.",
  descriptionZh = "用 /context 查看窗口用量、已记录的上下文、工具定义和历史估算。",
  onLoad = function(mogu)
    mogu.command("context", function(ctx)
      local data = ctx.data
      if not data then
        ctx:notify(ctx.unavailable == "no_session" and "Select a session to inspect its context."
          or "Session context unavailable. Retry /context.")
        return
      end
      ctx:open({ kind = "modal", title = "Context", blocks = {
        { kind = "tabs", tabs = { overview(data), tools(data), history(data) } },
      } })
    end, { snapshot = "context" })
    mogu.bind("header.ctx_stat", { command = "context" })
  end,
}
