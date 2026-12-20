--
-- Adapted from Mogu's Worker views, originally ported from pi-goui
-- internal/extensions/toolrender and hostui (MIT, Copyright (c) 2026 cavaldos).
-- Only the saved worker-ui snapshot describes tasks. Replay layouts decorate
-- individual recorded messages; they never supply data to the task view.

return {
  id = "worker",
  name = "Worker",
  version = "2.0.0",
  description = "Show Pi Worker batches, task recordings, reports and usage.",
  descriptionZh = "展示 Pi Worker 批次、任务记录、报告和用量。",
  onLoad = function(mogu)
    local function field(label, value)
      return { kind = "field", label = label, value = value }
    end
    local function value(path, fallback)
      return { path = path, default = fallback }
    end
    local function lines(path, fallback)
      return { path = path, format = "lines", default = fallback }
    end

    -- The first eligible elapsed value supplies the timer, without a visible line.
    -- Saved snapshots supply their own clock. Only tick without a sample.
    local function timer(from, to, status)
      local when = { path = to, exists = true }
      if status then when = { any = { when, { path = status, eq = "running" } } } end
      return { kind = "line", when = when, spans = { elapsed = { from = from, to = to } } }
    end
    local finished = timer(".startedAt", ".finishedAt")
    local captured = timer(".startedAt", "details.snapshotAt", ".status")
    local batchEnd = timer(".startedAt", "details.finishedAt")
    local hasTask = { path = ".", exists = true }
    -- An objective can be several paragraphs. Keep it in the task brief.
    local title = { path = ".title", default = value(".mode", "Task") }
    local function preset(fallback)
      return value(".resolvedPreset", value(".requestedPreset", value(".preset", fallback)))
    end
    local cardPreset = preset("—")
    cardPreset.tone = "dim"
    -- An empty report status falls through to the task; a missing task status
    -- takes the default. Both cancellation spellings and unknown states share a
    -- muted glyph, not a guessed outcome. The marker label always retains the
    -- original status word.
    local function mark(path, live)
      local m = {
        completed = { text = "✓", tone = "success" },
        failed = { text = "!", tone = "danger" },
        blocked = { text = "!", tone = "danger" },
      }
      if live then
        m.running = { text = "[loading]", tone = "accent" }
        m.retrying = { text = "○", tone = "warning" }
        m.cancelling = { text = "○", tone = "warning" }
        m.queued = { text = "◇", tone = "muted" }
      else
        m[""] = ""
      end
      return { path = path, map = m, tone = "muted", default = "⊘" }
    end
    local marker = { first = { mark(".result.status"), mark(".status", true) } }
    -- Upload is the latest context input, not cumulative input; download is
    -- cumulative output.
    local turns = { path = ".usage.turns", tone = "dim", default = value(".result.execution.usage.turns", "—") }
    local up = { path = ".usage.lastInput", format = "tokens_k", tone = "dim", default = "—" }
    local down = { path = ".usage.output", format = "tokens_k", tone = "dim", default = {
      path = ".result.execution.usage.output", format = "tokens_k", default = "—",
    } }
    local status = value(".result.status", value(".status"))
    local snapshot = { path = "details.kind", eq = "worker-ui" }
    -- A background collection carries the same tasks for usage accounting.
    -- Only the original call owns control errors and recording bindings.
    local original = { path = "details.continuation", ne = true }
    local errors = { kind = "list", when = original, each = "details.controlErrors", row = {
      spans = { path = ".message", tone = "danger" },
    } }

    -- Plain-text logs keep spans but not row markers or colors.
    local activities = { kind = "list", each = ".activities", tail = 5, row = {
      key = ".id",
      collapsed = true, hint = { path = ".detail", format = "preview", tone = "dim" },
      spans = {
        { path = ".status", tone = "muted", default = "• ", map = {
          completed = { text = "✓ ", tone = "success" },
          failed = { text = "✗ ", tone = "danger" },
          running = { text = "▶ ", tone = "accent" },
        } },
        { path = ".label", bold = true, default = value(".type", "Activity") },
      },
      blocks = { { kind = "text", when = { path = ".detail", ne = "" },
        value = value(".detail", { path = ".detail", format = "json" }) } },
    } }

    -- Replay messages stand alone. The snapshot already has a task header;
    -- don't create a brief from just the mode of a lean running task.
    local objective = { kind = "text", value = lines(".objective") }
    local context = field("Context", lines(".context"))
    local function constraints()
      return field("Working directory", value(".cwd")), field("Constraints", lines(".constraints")),
        field("Allowed paths", lines(".allowedPaths")), field("Forbidden paths", lines(".forbiddenPaths")),
        field("Relevant files", lines(".relevantFiles")), field("Acceptance criteria", lines(".acceptanceCriteria")),
        field("Verification commands", lines(".verificationCommands")), field("Output requirements", lines(".outputRequirements")),
        field("Existing changes", lines(".preExistingUserChanges"))
    end

    -- Whitelist report fields. Never serialize the whole result: execution
    -- contains private routing data. Older snapshots can have a text result.
    local function report(prefix)
      local function entry(label, key)
        return field(label, lines(prefix .. key))
      end
      local function problem(path)
        return value(path .. ".message", lines(path))
      end
      -- The host often copies the first summary line into failure.reason.
      local summary = lines(prefix .. ".summary", value(prefix .. ".failure.reason"))
      local err = problem(prefix .. ".error")
      if prefix ~= "" then
        summary = value(prefix, summary)
        err = { first = { err, problem(".error"), value(prefix .. ".failure.category") } }
      end
      return field("Error", err), field("Report", summary), entry("Changed files", ".changed_files"),
        entry("Verification", ".validation"), entry("Acceptance", ".acceptance"),
        entry("Evidence", ".evidence"), entry("Changes", ".changes"), entry("Failures", ".failures"),
        entry("Findings", ".findings"), entry("Risks", ".risks"), entry("Out of scope", ".out_of_scope"),
        field("Next steps", lines(prefix .. ".recommended_next_action", lines(prefix .. ".failure.next_action")))
    end

    if mogu.summary then
      -- Show only live tasks, not the batch's queued work or finished reports.
      mogu.summary.register("running", {
        title = "WORKERS", emptyText = "No running worker", countRows = true,
        source = {
          driver = { "pi" }, tool = "worker", when = snapshot,
          card = { blocks = {
            { kind = "list", each = "details.tasks", max_rows = 12, row = {
              when = { all = {
                { path = ".status", eq = "running" },
                { path = ".result.status", nonBlank = false },
              } },
              marker = marker, markerLabel = status, spans = title,
              meta = { cardPreset, { text = " · ", tone = "dim" }, { path = ".mode", tone = "dim", default = "—" } },
              blocks = { finished, captured, batchEnd },
            } },
          } },
        },
      })
    end

    mogu.tools.register {
      driver = { "pi" }, tool = "worker", when = snapshot, expanded = true,
      card = {
        -- The host adds the tool name, elapsed time, source and actions.
        title = {
          { path = "details.continuation", map = { ["true"] = "Collected " }, default = "" },
          { countBy = "details.tasks", key = ".mode", missing = "task" },
        },
        blocks = {
          timer("details.startedAt", "details.finishedAt"),
          timer("details.startedAt", "details.snapshotAt", "details.status"),
          errors,
          { kind = "list", each = "details.tasks", max_rows = 12, row = {
            -- The card is the entry point for every task in a batch.
            when = hasTask, spans = title, key = ".index",
            on = { click = { view = "task", label = "Open task" } },
            marker = marker, markerLabel = status,
            hint = {
              { last = ".activities", select = ".label", format = "preview", tone = "dim" }, { text = " ", tone = "dim" },
              { last = ".activities", select = ".detail", format = "preview", tone = "dim" },
            },
            meta = {
              cardPreset, { text = " · ", tone = "dim" }, turns, { text = " turns · ↑", tone = "dim" },
              up, { text = " ↓", tone = "dim" }, down,
            },
            blocks = { finished, captured, batchEnd },
          } },
        },
      },
      views = {
        task = {
          each = "details.tasks", key = ".index", title = title,
          blocks = {
            field("Task", lines(".objective")), field("Status", status),
            field("Model", value(".modelId")), field("Thinking", value(".thinking")),
            field("Usage", { turns, " turns · ↑", up, " ↓", down }),
            { kind = "section", title = "Context and constraints", collapsed = true,
              blocks = { context, constraints() } },
            field("Activity", { countBy = ".activities", key = ".status", missing = "unknown" }),
            activities, report(".result"),
          },
        },
      },
    }

    mogu.tools.transcript {
      driver = { "pi" }, tool = "worker", when = { all = { snapshot, original } },
      each = "details.tasks", ref = ".transcript", index = ".index", model = ".modelId",
      active = { path = ".status", ["in"] = { "queued", "running", "cancelling", "retrying" } },
      rpc = "worker.transcript", collapseTools = true,
      header = { field("Model", value(".modelId")), field("Thinking", value(".thinking")) },
      intro = { objective, context, constraints() },
      messages = {
        user = {
          source = "json_line",
          when = { all = {
            { path = ".objective", nonBlank = true },
            { path = ".mode", nonBlank = true },
          } },
          blocks = {
            objective, context, field("Mode", value(".mode")), field("Session mode", value(".sessionMode")),
            constraints(),
          },
        },
        assistant = {
          source = "json",
          when = { path = ".status", ["in"] = { "completed", "blocked", "failed" } },
          blocks = { field("Status", value(".status")), report("") },
        },
      },
    }

    mogu.tools.usage {
      driver = { "pi" }, tool = "worker", when = snapshot,
      each = "details.tasks", index = ".index", batch = { "details.batchId", "details.originToolCallId" },
      live = { input = ".usage.lastInput", output = ".usage.output", turns = ".usage.turns" },
      final = {
        when = { path = ".status", ["in"] = { "completed", "failed", "blocked", "cancelled" } },
        usage = { ".result.execution.usage", ".usage" }, model = { ".result.execution.actual_model_id", ".modelId" },
        at = { ".finishedAt", "details.finishedAt" },
      },
    }
  end,
}
