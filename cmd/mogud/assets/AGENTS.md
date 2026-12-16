# Mogu state directory

Confirm the host and [state directory](https://github.com/yaocccc/mogu/blob/main/docs/guide.md#state-directory-and-security) first. The default is `~/.config/mogu`; `MOGU_STATE_DIR` overrides it and [`--state-dir`](https://github.com/yaocccc/mogu/blob/main/docs/guide.md#mogud-flags) takes precedence.

Ask before changing settings, installing plugins, reloading or restarting. Merge user edits. Leave daemon-owned state and backend credentials alone. Keep this directory private (`0700`); never print tokens or private config in logs or replies.

## Configuration

- Daemon: [`mogud.json`](https://github.com/yaocccc/mogu/blob/main/docs/guide.md#mogudjson) and [backend options](https://github.com/yaocccc/mogu/blob/main/docs/guide.md#choosing-backends). Run [`mogud doctor`](https://github.com/yaocccc/mogu/blob/main/docs/guide.md#mogud-doctor) as the daemon user with the same environment and state directory.
- Local terminal only: [`tui.json`](https://github.com/yaocccc/mogu/blob/main/docs/guide.md#client-settings-tuijson).
- [Install only trusted Lua plugins](https://github.com/yaocccc/mogu/blob/main/docs/guide.md#install-and-enable-plugins). Keep [private plugin settings](https://github.com/yaocccc/mogu/blob/main/docs/guide.md#configure-plugin-data) in `plugins/config.json` (mode `0600`).
- [`/reload`](https://github.com/yaocccc/mogu/blob/main/docs/guide.md#reload-plugins-and-settings) applies plugins and `handoff.maxBytes` on the current chat’s daemon for all clients. It skips local settings. Backend and listener changes require a daemon restart.

## Plugin and integration docs

- [Lua examples](https://github.com/yaocccc/mogu/blob/main/docs/guide.md#lua-plugins-trial) · [Plugin management](https://github.com/yaocccc/mogu/blob/main/docs/guide.md#manage-plugins-and-usage) · [Persistent data](https://github.com/yaocccc/mogu/blob/main/docs/guide.md#persistent-plugin-data)
- [Events and commands](https://github.com/yaocccc/mogu/blob/main/docs/guide.md#events-and-commands) · [Cards and meters](https://github.com/yaocccc/mogu/blob/main/docs/guide.md#displaying-cards-and-meters) · [Session and usage data](https://github.com/yaocccc/mogu/blob/main/docs/guide.md#session-views-and-usage-data)
- [Notifications](https://github.com/yaocccc/mogu/blob/main/docs/notifications.md) · [Protocol](https://github.com/yaocccc/mogu/blob/main/docs/protocol.md) · [中文指南](https://github.com/yaocccc/mogu/blob/main/docs/guide.zh-CN.md)

Docs on `main` may be newer than `mogud --version`. Select the matching Git tag on GitHub if needed.
