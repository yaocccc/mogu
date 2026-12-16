-- @usage
-- @name Quota
-- @version 0.2.0
-- @description Show remaining weekly quotas on the Dashboard and sidebar footer. Hover over either for other windows, balances and extra weekly quotas.
-- @descriptionZh 在首页和侧栏底部显示每周剩余额度。悬停任一处查看其他时间窗口、余额及更多周额度。
-- Install as <state-dir>/plugins/quota.lua and enable "quota"
-- in mogud.json. A missing duration is not evidence of a weekly window.
return {
  id = "quota",
  name = "Quota",
  setup = function(mogu)
    mogu.usage.subscribe()
    local title = "QUOTA"
    local function visible(p)
      return #p.label > 0 and #p.label <= 128 and
        (p.remainingPercent ~= nil or p.credits ~= nil or p.unlimitedCredits)
    end

    local function rows(meterLimit, details)
      local limit = details and 64 or meterLimit
      local plans = mogu.usage.plans()
      local first, multiple
      for _, p in ipairs(plans) do
        if visible(p) then
          first = first or p.instanceId
          if first ~= p.instanceId then multiple = true; break end
        end
      end

      local out, weekly = {}, 0
      for _, p in ipairs(plans) do
        if visible(p) then
          local left = p.remainingPercent
          local week = left ~= nil and p.windowMinutes == 10080
          if week then weekly = weekly + 1 end
          -- Each popover already includes its own visible meters.
          local meter = week and weekly <= meterLimit
          if meter ~= details then
            local label = p.label
            if multiple then
              label = p.instanceId .. " · " .. label
              if #label > 128 then label = p.instanceId end
            end
            local row = {label = label, resetAt = p.resetAt}
            if left ~= nil then
              if left <= 10 then row.tone = "danger"
              elseif left <= 25 then row.tone = "warning" end
              if details then
                local value = math.floor(left + 0.5) .. "%"
                if row.tone then
                  row.spans = {{text = value, bold = true, tone = row.tone}}
                else
                  row.value = value
                end
              else
                row.short, row.percent = p.short, left
              end
            else
              row.value = p.unlimitedCredits and "∞" or tostring(math.floor(p.credits + 0.5))
            end
            out[#out + 1] = row
            if #out == limit then break end
          end
        end
      end
      return out
    end

    -- Optional footer settings: variant = "minimal", popover = "click".
    mogu.sidebar.footer({
      title = title,
      render = function() return rows(8, false) end,
      details = function() return rows(8, true) end,
    })
    -- For smaller Dashboard meters use variant = "compact" here.
    mogu.dashboard.meters({
      title = title, popover = "hover",
      render = function() return rows(64, false) end,
      details = function() return rows(64, true) end,
    })
  end,
}
