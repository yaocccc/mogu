-- @name Worker
-- @description Show Pi Worker batches, task recordings, reports and usage.
-- @descriptionZh 展示 Pi Worker 批次、任务记录、报告和用量。
-- @version 1.0.4
--
-- Adapted from Mogu's Worker views, originally ported from pi-goui
-- internal/extensions/toolrender and hostui (MIT, Copyright (c) 2026 cavaldos).
-- Only the saved worker-ui snapshot describes tasks. Do not join arguments,
-- parse output, or infer a task contract from the conversation.

return {
  id = "worker",
  setup = function(mogu)
    local function field(label, value)
      return { kind = "field", label = label, value = value }
    end
    local function value(path, fallback)
      return { path = path, default = fallback }
    end
    local function data(path)
      return { path = path, format = "json" }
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
    local open = { subsession = {
      ref = ".transcript", index = ".index", model = ".modelId",
      active = { path = ".status", ["in"] = { "queued", "running", "cancelling", "retrying" } },
    } }
    local errors = { kind = "list", each = "details.controlErrors", row = {
      spans = { path = ".message", tone = "danger" },
    } }

    -- The client already has the row title. Only send the objective and
    -- contract here, once, on the full item's matching detail row.
    local intro = {
      { kind = "text", value = value(".objective") },
      field("Working directory", value(".cwd")), field("Context", value(".context", data(".context"))),
      field("Constraints", data(".constraints")), field("Allowed paths", data(".allowedPaths")),
      field("Forbidden paths", data(".forbiddenPaths")), field("Relevant files", data(".relevantFiles")),
      field("Acceptance criteria", data(".acceptanceCriteria")), field("Verification commands", data(".verificationCommands")),
      field("Output requirements", data(".outputRequirements")), field("Existing changes", data(".preExistingUserChanges")),
    }

    mogu.tools.view({
      driver = { "pi" }, tool = "worker", when = { path = "details.kind", eq = "worker-ui" },
      expanded = true, genericDetail = true,
      card = {
        -- The host adds the tool name, elapsed time, source and actions.
        title = { countBy = "details.tasks", key = ".mode", missing = "task" },
        blocks = {
          timer("details.startedAt", "details.finishedAt"),
          timer("details.startedAt", "details.snapshotAt", "details.status"),
          errors,
          { kind = "list", each = "details.tasks", max_rows = 12, row = {
            -- The card is the entry point for every task in a batch.
            when = hasTask, spans = title, open = open,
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
      detail = {
        -- Only a task index for the client, not a second batch inspector.
        -- Missing or partial recordings can use the saved activity and report.
        -- Select report fields explicitly: execution contains private routing data.
        { kind = "list", each = "details.tasks", row = {
          when = hasTask, spans = title, open = open,
          blocks = {
            { kind = "list", each = ".activities", row = {
              spans = value(".label"), meta = value(".detail", data(".detail")),
            } },
            field("Error", { first = {
              value(".result.error.message", value(".result.error", data(".result.error"))),
              value(".error.message", value(".error", data(".error"))),
            } }),
            field("Report", value(".result", value(".result.summary", data(".result.summary")))),
            field("Changed files", data(".result.changed_files")),
            field("Verification", data(".result.validation")), field("Acceptance", data(".result.acceptance")),
            field("Evidence", data(".result.evidence")), field("Changes", data(".result.changes")),
            field("Failures", data(".result.failures")),
            field("Findings", data(".result.findings")), field("Risks", data(".result.risks")),
            field("Out of scope", data(".result.out_of_scope")), field("Next steps", data(".result.recommended_next_action")),
          },
        } },
      },
      subsession = { rpc = "worker.transcript", intro = intro },
      usage = {
        each = "details.tasks", index = ".index", batch = { "details.batchId", "details.originToolCallId" },
        live = { input = ".usage.lastInput", output = ".usage.output", turns = ".usage.turns" },
        final = {
          when = { path = ".status", ["in"] = { "completed", "failed", "blocked", "cancelled" } },
          usage = { ".result.execution.usage", ".usage" }, model = { ".result.execution.actual_model_id", ".modelId" },
          at = { ".finishedAt", "details.finishedAt" },
        },
      },
    })
  end,
}
