-- @name Session todos
-- @description 从 Pi 的 update_plan 工具结果读取计划，在消息区底部显示 TODOS
-- Install as <state-dir>/plugins/planTodos.lua and enable planTodos.
-- Only the mapped field is published to session subscribers, never to Lua.
return {
  id = "planTodos",
  name = "Session todos",
  version = "0.4.0",

  setup = function(mogu)
    mogu.backend.subscribe({
      driver = "pi",
      source = "tool_result",
      tool = "update_plan",
      key = "solpi.plan",
      renderer = "todos",
      fields = { steps = "details.plan" },
    })
  end,
}
