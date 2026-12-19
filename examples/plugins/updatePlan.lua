-- Display Pi's existing update_plan calls. Install as plugins/updatePlan.lua.
-- arguments: {"steps":[{"goal":"Review changes","status":"in_progress"}]}
-- details:   {"plan":[{"goal":"Review changes","status":"completed"}]}
return {
  id = "updatePlan",
  name = "Update plan",
  version = "1.0.0",
  description = "Show the latest Pi plan in the session summary and each update in the transcript.",
  descriptionZh = "在会话摘要中展示最新的 Pi 计划，在消息内展示每次更新。",
  onLoad = function(mogu)
    local driver, tool = { "pi" }, "update_plan"
    local plan, steps, input = "details.plan", "arguments.steps", "arguments.plan"
    local row = {
      marker = { path = ".status", map = {
        completed = { text = "✓", tone = "success" },
      }, default = { text = "☐", tone = "muted" } },
      markerLabel = { path = ".status", default = "pending" },
      -- An empty mapping emits no span, so only completed goals use the styled fallback.
      spans = { first = {
        { path = ".status", map = { completed = "" }, default = { path = ".goal" } },
        { path = ".goal", tone = "muted", strike = true },
      } },
    }

    -- A result replaces the input, rather than adding a second copy of it.
    local function present(path) return { path = path, exists = true } end
    local function absent(path) return { path = path, exists = false } end
    local when = { any = { present(plan), present(steps), present(input) } }
    local blocks = {
      { kind = "list", each = plan, row = row },
      { kind = "list", each = steps, row = row, when = absent(plan) },
      { kind = "list", each = input, row = row, when = { all = { absent(plan), absent(steps) } } },
    }
    local function counts(block)
      return { countBy = block.each, key = ".status", missing = "pending", when = block.when }
    end
    -- Older hosts cannot gate request counts when an empty result clears the plan.
    local title = counts(blocks[1])
    if mogu.summary then
      title = { first = { title, counts(blocks[2]), counts(blocks[3]) } }
    end
    mogu.tools.register {
      driver = driver, tool = tool, when = when, expanded = true,
      card = { title = title, blocks = blocks },
    }
    if mogu.summary then
      mogu.summary.register("plan", {
        title = "PLAN",
        source = { driver = driver, tool = tool, when = when, card = { blocks = blocks } },
      })
    end
  end,
}
