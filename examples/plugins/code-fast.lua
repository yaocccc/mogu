return {
  id = "code-fast",
  name = "Code Fast",
  version = "0.1.0",
  description = "Send /fast [normal|fast|ultrafast] to the current session.",
  descriptionZh = "将 /fast [normal|fast|ultrafast] 发给当前会话。",

  onLoad = function(mogu)
    mogu.command("fast", function(ctx)
      local mode = ctx.args
      if mode == "" or mode == "normal" or mode == "fast" or mode == "ultrafast" then
        ctx:forward_native()
      else
        ctx:notify("Usage: /fast [normal|fast|ultrafast]")
      end
    end)
  end,
}
