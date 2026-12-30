# Mogu (蘑菇)

[![CI](https://github.com/yaocccc/mogu/actions/workflows/ci.yml/badge.svg)](https://github.com/yaocccc/mogu/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

[Quick start](#build-and-run) · [User guide](docs/guide.md) · [Configuration](docs/configuration.md) · [Web and mobile](web/README.md#use) · [All docs](#documentation) · [简体中文](README.md)

Mogu lets you continue the same coding session in a terminal, a browser, or on your phone. For example, ask Codex to run tests on your computer, close the terminal, then check the results and answer questions on your phone.

The background service **`mogud`** runs [Pi](https://pi.dev/), Codex, or Antigravity CLI on your machine. As long as the host and service stay up, quitting the terminal client **`mogu`** or closing the page won't stop your task.

<a id="demo"></a>

[![One session in a terminal, desktop browser, and mobile browser](docs/media/mogu-poster.webp)](https://github.com/user-attachments/assets/ecc8785c-a641-4354-aaf3-321e093dbc8b)

[Watch the 15-second demo](docs/media/mogu.mp4) (English, simulated session)

## Build and run

Tested on Linux only. With Git, Go 1.26+, Bash, and Make installed, get the source:

```sh
git clone https://github.com/yaocccc/mogu.git
cd mogu
```

**Just looking?** Run [`make dev`](CONTRIBUTING.md#build-and-try-without-an-account), send `hello`, and exit with `/quit`. This uses a simulated backend, needs no model account, and removes temporary data on exit. The demo also requires Python 3.9+ and Linux with pidfd support.

### 1. Install

For daily use, build with the Web client included. This also requires [Node.js and npm](docs/testing.md#web-tests-and-e2e):

```sh
make build
```

<details>
<summary>Terminal only? Install with Go without cloning the repository or installing Node.js.</summary>

```sh
go install github.com/yaocccc/mogu/cmd/mogud@latest
go install github.com/yaocccc/mogu/cmd/mogu@latest
```

Put `$GOBIN` (or `$(go env GOPATH)/bin` if unset) on your `PATH`. Omit `bin/` below. To pin a release, replace `@latest` in both commands with the same version tag.

</details>

### 2. Start the service

Install and sign in to **one** coding tool on this machine. Check that `pi`, `codex`, or `agy` can answer a prompt on its own. Mogu doesn't sign in for you.

In terminal 1, run the following, select the tools you installed, and confirm with `y`. Already have `mogud.json`? Skip initialization and [check `backends`](docs/configuration.md#choosing-backends). **List your backends explicitly if you only use Codex or Antigravity CLI.** Omitting the list enables Pi by default.

```sh
bin/mogud init
```

**On a shared host:** By default, anyone who can reach the loopback port, including other local users and people using port forwarding, can control the embedded Web client without pairing. You can [require pairing first](docs/configuration.md#pairing-and-remote-access).

Check the configuration and start the service. Leave this terminal open after it prints the listening addresses:

```sh
bin/mogud doctor && bin/mogud
```

### 3. Send a first message

In terminal 2, switch to the same repository directory, check the connection, and open the terminal interface:

```sh
bin/mogu --check && bin/mogu
```

Alternatively, open the Web address printed in terminal 1, usually `http://127.0.0.1:8765/`.

1. Open a draft with `/new` and check [which host owns the chat](docs/guide.md#starting-and-connecting). Use `/project` to choose a working directory, or skip this for a test chat.
2. Choose a model with `/model` and send “Just say hello without using tools.” The first send creates the session. Real requests may incur charges.
3. After the reply, quit the terminal interface with `/quit`. Reopen it and use `/resume` to find the session. To stop the service, press `Ctrl+C` in terminal 1.

No reply? `doctor` checks local configuration only; `--check` checks connectivity and protocol compatibility only. [Troubleshoot by symptom](docs/configuration.md#troubleshooting).

## Documentation

| I want to… | Start here |
| --- | --- |
| Use Mogu day to day | [User guide](docs/guide.md) · [Find a session](docs/guide.md#sidebar) · [Shortcuts](docs/guide.md#key-bindings) · [Commands](docs/guide.md#slash-commands) |
| Change settings | [Configuration](docs/configuration.md) · [Choose backends](docs/configuration.md#choosing-backends) · [Appearance and keys](docs/configuration.md#tuijson) |
| Continue on another device | [Web and Android](web/README.md#use) · [Pair a phone or use SSH](docs/configuration.md#pairing-and-remote-access) |
| Maintain the service | [Start at login](docs/configuration.md#systemd) · [Backup and restore](docs/configuration.md#backup-and-restore) · [Upgrade](docs/configuration.md#upgrade-rollback-and-uninstall) |
| Add features | [Lua plugins](docs/plugins.md) · [Telegram notifications](docs/notifications.md) · [Tool views and Worker](docs/tool-views.md) |

**Developers:** [Contributing](CONTRIBUTING.md) · [Architecture](docs/architecture.md) · [Add a backend](docs/backends.md) · [Testing](docs/testing.md) · [AGENTS.md](AGENTS.md). The official clients use the [public protocol](docs/protocol.md) too. Start your own with the [minimal Go client](examples/minimal-client/main.go).

**Security and data:** Mogu is not a sandbox. Pair only devices you trust: they can run tools with the service user's permissions. Don't write to the same session from another service or a native CLI at the same time. Back up the Mogu index and native conversation histories together before upgrading.

## Roadmap

Plans include improving Web, the experimental Android client, plugins, and multi-host workflows; expanding [Antigravity CLI support](docs/testing.md#open-issues-and-acceptance-criteria); and evaluating more backends and authenticated relays. Discuss large changes in an issue first.

[Known limitations](docs/configuration.md#known-limitations) · [Changelog](CHANGELOG.md) · [Security policy](SECURITY.md#reporting-a-vulnerability) · [MIT license](LICENSE)
