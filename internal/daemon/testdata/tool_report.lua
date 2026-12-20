-- Test fixture: the card and named view read the same native item.
return { id = "report", description = "Test", onLoad = function(m)
  local target = { path = "arguments.target" }
  local focus = { kind = "field", label = "Focus", value = { path = "arguments.focus" } }
  local findings = { kind = "list", each = "details.findings", row = {
    spans = {
      { path = ".severity", map = { error = { text = "Error", tone = "danger" } }, default = "Note" },
      " · ", { path = ".message" },
    },
    meta = { path = ".location" },
  } }
  m.tools.register {
    driver = { "pi", "codex" }, tool = "review",
    card = {
      title = { "Report · ", target },
      badge = { path = "details.verdict", map = { changes_requested = { text = "Changes", tone = "warning" } } },
      blocks = {
        focus, findings, { kind = "output", when = { path = "details.findings", exists = false } },
        { kind = "button", key = "report", label = "Open report", on = { click = { view = "report" } } },
      },
    },
    views = { report = { title = "Review report", blocks = {
      { kind = "field", label = "Target", value = target }, focus, findings, { kind = "output" },
    } } },
  }
end }
