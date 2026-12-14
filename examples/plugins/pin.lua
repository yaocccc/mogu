-- @name Pinned note
-- @description 在所有客户端侧栏置顶一条短笔记：/pin 设置或编辑、/unpin 移除
-- Pins one short note to the sidebar of every client connected to this mogud.
--
--   /pin <note>   pin a note (Chinese and up to 4 lines are fine)
--   /pin          put the current note back in your input box to edit it
--   /unpin        remove the note
--
-- Install: copy to <state-dir>/plugins/pin.lua and add "pin" to the
-- "plugins" list in mogud.json, then restart mogud or send it SIGHUP.
--
-- The note lives only in this plugin's memory: every client sees it and it
-- is cleared when mogud restarts or reloads plugins. Do not pin secrets.

local MAX_BYTES, MAX_LINES = 512, 4 -- the sidebar's limits for one item

local note = "" -- "" hides the sidebar item

local function trim(s)
  local i, j = 1, #s
  while i <= j and (s:byte(i) == 32 or s:byte(i) == 9 or s:byte(i) == 10) do i = i + 1 end
  while j >= i and (s:byte(j) == 32 or s:byte(j) == 9 or s:byte(j) == 10) do j = j - 1 end
  return s:sub(i, j)
end

local function lines(s)
  local n = 1
  for i = 1, #s do
    if s:byte(i) == 10 then n = n + 1 end
  end
  return n
end

local function pin(ctx)
  local text = trim(ctx.args)
  if text == "" then
    if note == "" then
      ctx:notify("Usage: /pin <note>")
    else
      ctx:set_editor("/pin " .. note)
      ctx:notify("Edit the note and send it to pin it again")
    end
  elseif #text > MAX_BYTES or lines(text) > MAX_LINES then
    -- Keep what the user typed instead of cutting it.
    ctx:set_editor("/pin " .. ctx.args)
    ctx:notify("Note too long (max " .. MAX_LINES .. " lines, " .. MAX_BYTES .. " bytes)")
  else
    note = text
    ctx:notify("Pinned to the sidebar")
  end
end

local function unpin(ctx)
  if trim(ctx.args) ~= "" then
    ctx:set_editor("/unpin " .. ctx.args)
    ctx:notify("Usage: /unpin (takes no arguments)")
  elseif note == "" then
    ctx:notify("Nothing pinned")
  else
    note = ""
    ctx:notify("Note removed")
  end
end

return {
  id = "pin",
  name = "Pinned note",
  version = "0.1.0",

  setup = function(mogu)
    mogu.command("pin", pin)
    mogu.command("unpin", unpin)
    mogu.sidebar.register("note", {title = "Pinned note", render = function() return note end})
  end,
}
