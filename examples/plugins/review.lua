--
-- This adds a view, not a tool. Example call and result for pi or codex:
-- tool: review
-- arguments: {"target":"src/parser.go","focus":"Empty input"}
-- details: {"verdict":"changes_requested","findings":[{"severity":"error","location":"src/parser.go:12","message":"Check length before indexing."}]}
-- output: One issue found.
-- Plain text results also work without structured details.

return {
  id = "review",
  name = "Code review",
  version = "2.0.0",
  description = "Show the review target, verdict and findings from a review tool.",
  descriptionZh = "展示 review 工具的评审目标、结论和问题列表。",
  onLoad = function(mogu)
    local target = { path = "arguments.target", code = true }
    local focus = { kind = "field", label = "Focus", value = { path = "arguments.focus" } }
    local finding = {
      spans = {
        { path = ".severity", map = {
          error = { text = "Error", tone = "danger", bold = true },
          warning = { text = "Warning", tone = "warning" },
        }, default = "Note" },
        " · ", { path = ".message" },
      },
      meta = { path = ".location", code = true },
    }
    mogu.tools.register {
      driver = { "pi", "codex" },
      tool = "review",
      card = {
        title = { "Review · ", { first = { target, "Changes" } } },
        badge = { path = "details.verdict", map = {
          approved = { text = "Approved", tone = "success" },
          changes_requested = { text = "Changes requested", tone = "warning" },
        } },
        blocks = {
          focus,
          { kind = "list", each = "details.findings", max_rows = 3, row = finding },
          { kind = "output", max_lines = 2, when = { path = "details.findings", exists = false } },
          { kind = "button", key = "report", label = "Open report", on = { click = { view = "report" } } },
        },
      },
      views = {
        report = {
          title = "Review report",
          blocks = {
            { kind = "field", label = "Target", value = target },
            focus,
            { kind = "list", each = "details.findings", row = finding },
            { kind = "output" },
          },
        },
      },
    }
  end,
}
