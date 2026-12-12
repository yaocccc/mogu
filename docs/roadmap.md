# Mogu Roadmap

[简体中文](roadmap.zh-CN.md) · [Back to README](../README.md) · [User guide](guide.md) · [Protocol](protocol.md)

Mogu aims to be an open-source agent orchestrator that is easy to use, lightweight and flexible, with a small core and room for users to customize. This page lists the directions we plan to work on. **These are plans, not a schedule or a promise.** Nothing below is implemented unless the "Today" line says so, and the order may change as the project evolves. Larger changes in these areas should start with an issue; see [Contributing](../CONTRIBUTING.md).

Today Mogu has a daemon (`mogud`), a terminal client (`mogu`) and an early browser client (`web/`), with Pi and native Codex App Server backends. Current gaps such as an embedded terminal or image previews are listed under [Known limitations](guide.md#known-limitations) in the guide, not here.

## 0. More clients

- **Goal:** official clients such as a web UI and an Android app. They have the same standing as any third-party client: they use the same public protocol, with no private channel.
- **Today:** the terminal client, and an early browser client in [web/](../web/README.md) (Vue 3 and Tailwind CSS; run from source, end-to-end tests use simulated Pi and Codex subprocesses, no release yet). There is no Android app. Anyone can already write a client of any kind against the [protocol](protocol.md); [examples/minimal-client](../examples/minimal-client/main.go) shows how small one can be.
- **Builds on:** the terminal client is already a pure client. It never reads files on the daemon host or starts agents itself, so any client that speaks the protocol gets the same capabilities. The protocol only grows in backward-compatible ways, and display preferences belong to each client.

## 1. Plugin system

- **Goal:** let users add and replace behavior through plugins. Integrations that are very specific to some setups, such as Worker and Codex fast mode, move out of the core into their own plugins. Content such as the dashboard can be provided by plugins as well.
- **Today:** these integrations are built into the daemon and the terminal client. There is no plugin interface yet.
- **Builds on:** extension-specific code already sits in its own packages, and the protocol already carries data like dashboard snapshots and fast mode state as separate methods and events that clients may ignore.

## 2. More agent backends

- **Goal:** the daemon can drive more agents beyond Pi and Codex, behind the same protocol.
- **Today:** Pi and native Codex App Server are implemented. Claude Code and ACP are future work, not configuration options.
- **Builds on:** clients see sessions only through the protocol and display data, never through backend files or processes, so backend-specific details can stay inside the daemon and existing clients keep working with new backends.

## 3. Multi-machine deployment

- **Goal:** run daemons on several machines and connect one client to several daemons at once.
- **Today:** a client connects to one daemon at a time, either local or remote through a tunnel.
- **Builds on:** clients can already connect to a remote daemon, and data that belongs to the daemon host (sessions, projects, usage) is already kept separate from client state.

## 4. Relay

- **Goal:** reach a daemon through a relay, without a direct connection between client and daemon.
- **Today:** remote access needs your own SSH tunnel or TLS reverse proxy.
- **Builds on:** all traffic goes through one authenticated WebSocket per client, which is the piece a relay would carry.
