-- All clients of this daemon share the list. Do not put secrets in tasks.
-- Install as plugins/todo.lua, then enable "todo" in /setting plugins.
-- In /setting plugins → todo each client chooses Dashboard and sidebar visibility.
-- Optional daemon-wide registrations in plugins/config.json: {"todo":{"dashboard":true,"sidebar":true}}

local MAX_TASKS, MAX_BYTES, MAX_ID = 8, 180, 999999999

local function is_space(b)
  return b == 32 or b == 9 or b == 10 or b == 13
end

local function trim(s)
  local first, last = 1, #s
  while first <= last and is_space(s:byte(first)) do first = first + 1 end
  while last >= first and is_space(s:byte(last)) do last = last - 1 end
  return s:sub(first, last)
end

local function single_line(s)
  for i = 1, #s do
    if s:byte(i) < 32 then return false end
  end
  return true
end

local function reject(ctx, command, message)
  ctx:notify(message)
  if ctx.args ~= "" then ctx:set_editor("/" .. command .. " " .. ctx.args) end
end

-- Always read a fresh copy so failed writes cannot leak into the next command.
local function read(m)
  local data = m.state.read()
  if next(data) == nil then return {version = 1, nextId = 1, tasks = {}} end
  assert(data.version == 1 and type(data.tasks) == "table" and #data.tasks <= MAX_TASKS)
  local last = 0
  for i, task in pairs(data.tasks) do
    assert(type(i) == "number" and i >= 1 and i <= #data.tasks)
    assert(type(task.id) == "number" and task.id == math.floor(task.id) and task.id > last)
    assert(type(task.text) == "string" and #task.text > 0 and #task.text <= MAX_BYTES and single_line(task.text))
    -- Entries written before completion tracking are open.
    assert(task.done == nil or type(task.done) == "boolean")
    last = task.id
  end
  assert(data.nextId == math.floor(data.nextId) and data.nextId > last and data.nextId <= MAX_ID + 1)
  return data
end

local function add(m, ctx)
  local text = trim(ctx.args)
  local data = read(m)
  if text == "" then
    ctx:notify("Usage: /todo <task>")
    ctx:set_editor("/todo ")
  elseif not single_line(text) then
    reject(ctx, "todo", "A task must be a single line")
  elseif #text > MAX_BYTES then
    reject(ctx, "todo", "Task too long (max " .. MAX_BYTES .. " bytes)")
  elseif #data.tasks >= MAX_TASKS then
    reject(ctx, "todo", "List is full (" .. MAX_TASKS .. " tasks). Use /todo_clear done or /todo_clear")
  elseif data.nextId > MAX_ID then
    reject(ctx, "todo", "Task ID limit reached")
  else
    data.tasks[#data.tasks + 1] = {id = data.nextId, text = text, done = false}
    ctx:notify("Task added")
    data.nextId = data.nextId + 1
    m.state.save(data)
    ctx:set_editor("/todo ")
  end
end

-- Bind the intended state to the displayed row. A stale click must never
-- reverse another client's edit or target a replacement task.
local function set_done(m, ctx, done)
  local data = read(m)
  for _, task in ipairs(data.tasks) do
    if tostring(task.id) == ctx.args and (task.done or false) ~= done then
      task.done = done
      m.state.save(data)
      return
    end
  end
end

local function remove(m, ctx)
  local data = read(m)
  local tasks = data.tasks
  for i, task in ipairs(tasks) do
    if tostring(task.id) == ctx.args then
      for j = i, #tasks - 1 do tasks[j] = tasks[j + 1] end
      tasks[#tasks] = nil
      m.state.save(data)
      return
    end
  end
end

local function clear(m, ctx)
  local mode = trim(ctx.args)
  if mode ~= "" and mode ~= "done" then
    reject(ctx, "todo_clear", "Usage: /todo_clear [done]")
    return
  end
  local data = read(m)
  local kept, total = 0, #data.tasks
  for _, task in ipairs(data.tasks) do
    if mode == "done" and not task.done then
      kept = kept + 1
      data.tasks[kept] = task
    end
  end
  if kept == total then
    ctx:notify(mode == "done" and "No completed tasks" or "List is empty")
    return
  end
  for i = kept + 1, total do data.tasks[i] = nil end
  m.state.save(data)
  ctx:notify(mode == "done" and "Completed tasks cleared" or "List cleared")
end

local function render(m, sidebar)
  local tasks = read(m).tasks
  if #tasks == 0 then
    if sidebar then return {} end
    return {
      {kind = "text", spans = {
        {text = "No tasks. Add one with "}, {text = "/todo <task>", code = true}, {text = "."}
      }},
      {kind = "list", key = "tasks", rows = {}}
    }
  end

  local rows = {}
  for i, task in ipairs(tasks) do
    local key = tostring(task.id)
    local span = {text = task.text}
    if task.done then
      span.tone, span.strike = sidebar and "dim" or "muted", not sidebar
    end
    rows[i] = {
      key = key, checked = task.done or false, spans = {span},
      on = {click = {
        label = task.done and "Mark incomplete" or "Mark complete",
        action = task.done and "reopen" or "complete", args = key
      }},
      actions = {{icon = "delete", label = "Delete task", action = "remove", args = key}}
    }
  end
  return {{kind = "list", key = "tasks", rows = rows}}
end

return {
  id = "todo",
  name = "Todo",
  version = "0.7.1",
  description = "Share tasks across sessions. Add with /todo. Click to strike through a completed task or reopen it. Delete one task at the end of its row. /todo_clear done clears completed tasks and /todo_clear clears all.",
  descriptionZh = "跨会话共享任务清单。用 /todo 添加，点击完成并划掉任务，再点恢复。点行尾叉号删除单项，/todo_clear done 清理已完成项，/todo_clear 清空全部。",
  onLoad = function(m)
    read(m)
    m.command("todo", function(ctx) add(m, ctx) end)
    m.command("todo_clear", function(ctx) clear(m, ctx) end)
    m.action("complete", function(ctx) set_done(m, ctx, true) end)
    m.action("reopen", function(ctx) set_done(m, ctx, false) end)
    m.action("remove", function(ctx) remove(m, ctx) end)
    if m.config.dashboard ~= false then
      m.dashboard.register("tasks", {title = "TODO", render = function() return render(m, false) end})
    end
    if m.config.sidebar ~= false then
      m.sidebar.register("tasks", {title = "TODO", render = function() return render(m, true) end})
    end
  end,
}
