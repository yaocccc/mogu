-- @name Shared task board
-- @description 所有客户端共用的轻量待办板：/todo 添加、/done 完成、/tasks 导出到输入框
-- A small shared task board for everyone connected to this mogud.
--
--   /todo <text>   add a task (/待办 is the same command)
--   /done <id>     remove a task, e.g. /done 3
--   /tasks         put the open tasks into your input box as a Markdown list
--
-- Install: copy to <state-dir>/plugins/board.lua and add "board" to the
-- "plugins" list in mogud.json, then restart mogud or send it SIGHUP.
--
-- Tasks live only in this plugin's memory: every client of this daemon sees
-- the same board, and it is cleared when mogud restarts or reloads plugins.
-- Do not put secrets in tasks.

local MAX_TASKS = 8
local MAX_BYTES = 180

local tasks = {} -- { {id = number, text = string}, ... } oldest first
local next_id = 1 -- never reused while the plugin is loaded

local function is_space(b)
  return b == 32 or b == 9 or b == 10 or b == 13
end

local function trim(s)
  local first, last = 1, string.len(s)
  while first <= last and is_space(string.byte(s, first)) do first = first + 1 end
  while last >= first and is_space(string.byte(s, last)) do last = last - 1 end
  return string.sub(s, first, last)
end

local function has_newline(s)
  for i = 1, string.len(s) do
    local b = string.byte(s, i)
    if b == 10 or b == 13 then return true end
  end
  return false
end

-- Accepts "3" or "#3"; returns nil for anything else.
local function parse_id(s)
  s = trim(s)
  if string.sub(s, 1, 1) == "#" then s = string.sub(s, 2) end
  if s == "" or string.len(s) > 9 then return nil end
  for i = 1, string.len(s) do
    local b = string.byte(s, i)
    if b < 48 or b > 57 then return nil end
  end
  return tonumber(s)
end

-- Reject without losing what the user typed: give the command back as a draft.
local function reject(ctx, command, message)
  ctx:notify(message)
  if ctx.args ~= "" then ctx:set_editor("/" .. command .. " " .. ctx.args) end
end

local function add(command)
  return function(ctx)
    local text = trim(ctx.args)
    if text == "" then
      ctx:notify("Usage: /" .. command .. " <task>")
    elseif has_newline(text) then
      reject(ctx, command, "A task must be a single line")
    elseif string.len(text) > MAX_BYTES then
      reject(ctx, command, "Task too long (max " .. MAX_BYTES .. " bytes)")
    elseif #tasks >= MAX_TASKS then
      reject(ctx, command, "Board is full (" .. MAX_TASKS .. " tasks); finish one with /done <id>")
    else
      tasks[#tasks + 1] = {id = next_id, text = text}
      ctx:notify("Added task #" .. next_id)
      next_id = next_id + 1
    end
  end
end

local function done(ctx)
  local id = parse_id(ctx.args)
  if not id then
    reject(ctx, "done", "Usage: /done <id>, e.g. /done 3")
    return
  end
  local found = nil
  for i, task in ipairs(tasks) do
    if task.id == id then found = i end
  end
  if not found then
    ctx:notify("No task #" .. id)
    return
  end
  -- Shift the rest down (the table library is not available).
  for i = found, #tasks do tasks[i] = tasks[i + 1] end
  ctx:notify("Done: task #" .. id)
end

local function list(ctx)
  if #tasks == 0 then
    ctx:notify("No open tasks")
    return
  end
  local text = "Open tasks:"
  for _, task in ipairs(tasks) do
    text = text .. "\n- [ ] " .. task.text
  end
  ctx:set_editor(text)
  ctx:notify(#tasks .. " open task(s) copied to the input box")
end

local function render()
  local text = ""
  if #tasks == 0 then
    text = "No tasks. Add one with /todo <task>."
  else
    for i, task in ipairs(tasks) do
      if i > 1 then text = text .. "\n" end
      text = text .. "#" .. task.id .. "  " .. task.text
    end
  end
  return text .. "\n\nShared by all clients · cleared on reload"
end

return {
  id = "board",
  name = "Shared task board",
  version = "0.1.0",

  setup = function(mogu)
    mogu.command("todo", add("todo"))
    mogu.command("待办", add("待办"))
    mogu.command("done", done)
    mogu.command("tasks", list)
    mogu.dashboard.register("tasks", {title = "Task board", render = render})
  end,
}
