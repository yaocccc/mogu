# Mogu documentation

[简体中文](README.zh-CN.md) · [Project home](../README.md) · [Roadmap](../README.md#roadmap)

Start with [Build and run](../README.md#build-and-run) to launch `mogud` and check the connection with `mogu --check`. The terminal and browser can share one daemon. Native backends on the daemon host store sessions. Each client manages its own open views, drafts and display preferences.

## Use and configure Mogu

| Task | Start here |
| --- | --- |
| Explore the interface | [Watch the 15-second Mogu demo](../README.md#demo) · Simulated session |
| Choose Pi, Codex or both | [Choosing backends](guide.md#choosing-backends) · [Pi only](../examples/backends/pi-only.json) · [Codex only](../examples/backends/codex-only.json) · [Both](../examples/backends/pi-and-codex.json) |
| Configure startup | [mogud](guide.md#mogud-flags) · [mogud.json](guide.md#mogudjson) · [mogu](guide.md#mogu-flags) · [Environment variables](guide.md#environment-variables) |
| Connect a browser or remote device | [Web client](../web/README.md#use) · [Pair and revoke devices](guide.md#pairing) · [SSH tunnel](guide.md#ssh-tunnel) · [Trusted private network](guide.md#private-network-plain-ws) |
| Use the terminal client | [Sidebar and projects](guide.md#sidebar) · [Model panel](guide.md#model-panel) · [Key bindings](guide.md#key-bindings) · [Slash commands](guide.md#slash-commands) · [tui.json](guide.md#client-settings-tuijson) |
| Resume or switch backends | [Session lifecycle](guide.md#session-model) · [Fork from a turn](guide.md#fork-from-a-turn) · [Cross-instance sends](guide.md#choosing-backends) |
| Check usage | [Dashboard](guide.md#dashboard-empty-session-home) · [Plan usage and outbound requests](guide.md#plan-usage-outbound-requests) · [Codex context](guide.md#codex-context-usage) |
| Get background notifications | [Webhook configuration and events](notifications.md) · [Forward to Telegram with a Cloudflare Worker](../examples/cloudflare-worker/README.md) |

## Troubleshooting and data protection

- **Connection failed?** Run `bin/mogu --check` on the daemon host. Remote devices and local browsers each need [pairing](guide.md#pairing). The web server serves static files. The daemon handles `/ws` and `/pair` on its own port.
- **Lost a reply?** Keep the operation ID and input. Follow the [recovery steps](guide.md#the-message-ended-but-writes-are-still-blocked) to check the receipt. Never resend automatically.
- **Upgrading, rolling back or moving data?** Check the [state directory and permissions](guide.md#state-directory-and-security) and [back up both Mogu state and native histories](guide.md#stop-back-up-and-restore). If the index fails to open, preserve it and follow the [offline restore procedure](../internal/daemon/catalog/README.md#backup-and-restore-offline).

## Build a client or contribute

| Task | Documentation and source |
| --- | --- |
| Write your first client | [Protocol guide](protocol.md) · [Minimal client source](../examples/minimal-client/main.go) · [Method, event and error index](guide.md#protocol-overview) |
| Implement sessions and streaming | [Feature negotiation](protocol.md#logical-session-negotiation) · [Subscriptions, paging and patches](protocol.md#3-subscribe-and-follow) · [Routing and receipts](protocol.md#routed-submissions) · [Errors](protocol.md#errors) |
| Check the public contract | [Protocol definitions](../internal/proto/proto.go) · [Routes](../internal/proto/routes.go) · [Pairing](../internal/proto/pairing.go) · [Patch application](../internal/proto/apply.go) · [Display data](../internal/view/) |
| Change, test or release Mogu | [Contributing](../CONTRIBUTING.md) · [Repository instructions (Chinese)](../AGENTS.md) · [Web development](../web/README.md#develop) · [MIT license](../LICENSE) |
| Understand the backend architecture | [Native sessions and cross-instance sends (Chinese)](multi-backend/README.md) · [Index design](../internal/daemon/catalog/README.md) · [Legacy mixed-session archive](multi-backend/README.md#历史档案) |

The [user guide](guide.md) covers current behavior and known limitations. The [roadmap](../README.md#roadmap) covers implementation dates and future plans. Archived reports preserve the original test conditions, results and limitations. Use the contributing guide to verify the current version.
