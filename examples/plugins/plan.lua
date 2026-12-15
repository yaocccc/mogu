-- @name Plan
-- @version 0.4.0
-- @description Show the current session’s execution plan above the input. Pi updates the steps through update_plan.
-- @descriptionZh 在输入框上方显示当前会话的执行计划，由 Pi 的 update_plan 自动更新。
-- Install as <state-dir>/plugins/plan.lua and enable plan.
-- Only the mapped field is published to session subscribers, never to Lua.
return {
  id = "plan",
  name = "Plan",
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
