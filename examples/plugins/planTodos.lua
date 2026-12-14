-- @name Session todos
-- @description 订阅自用 Pi 扩展的会话计划，在消息区底部显示 TODOS
-- Install as <state-dir>/plugins/planTodos.lua and enable "planTodos" under
-- /setting -> Plugins (or in mogud.json). This example requires a Pi bridge
-- providing the custom "solpi.plan" stream, not a built-in Pi capability.
-- Its public {steps: [...]} payload goes straight to the session's clients,
-- never to Lua. Change the key to use another compatible provider.

return {
  id = "planTodos",
  name = "Session todos",
  version = "0.3.0",

  setup = function(mogu)
    mogu.backend.subscribe({ driver = "pi", key = "solpi.plan", renderer = "todos" })
  end,
}
