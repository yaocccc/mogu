return {
  id = "code-fast",
  name = "Code Fast",
  version = "0.1.0",
  description = "Forward /fast [normal|fast|ultrafast] to Pi.",
  descriptionZh = "将 /fast [normal|fast|ultrafast] 转发给 Pi。",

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
