# Mogu (蘑菇)

[![CI](https://github.com/yaocccc/mogu/actions/workflows/ci.yml/badge.svg)](https://github.com/yaocccc/mogu/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

[Quick start](#install-and-run) · [Documentation](#documentation) · [简体中文](README.md)

Run [Pi](https://pi.dev/), Codex, or Antigravity CLI on your computer. Pick up the same session in a terminal, a browser, or on your phone.

<a id="demo"></a>

https://github.com/user-attachments/assets/f25ba691-24fe-4018-93a8-af4f8587e9d1

30-second demo (English UI, simulated session): Ask the agent to fix a countdown timer in the terminal, start the tests from your phone, then review the diff and results in a desktop browser.

<a id="requirements"></a>
<a id="build-and-run"></a>

## Install and run

**Linux x86_64 (amd64):** Download `mogud` for the service and Web client. Add `mogu` for the terminal. No Go required. [Android APK](web/README.md#android-apk)

Download the [latest release](https://github.com/yaocccc/mogu/releases/latest). When upgrading, [stop writes and back up first](docs/configuration.md#backup-and-restore). Use the same version for both programs. If you get a 404, use the [older archive commands](docs/configuration.md#older-linux-archives).

```sh
url=https://github.com/yaocccc/mogu/releases/latest/download
mkdir -p bin
curl -fL "$url/mogud" -o bin/mogud && chmod +x bin/mogud
curl -fL "$url/mogu" -o bin/mogu && chmod +x bin/mogu
```

**Terminal 1: Start the service.** Make sure you can sign in and get a reply from `pi`, `codex`, or `agy` on its own. First run: use `bin/mogud init` to choose a tool and confirm with `y`. Already configured? [Check your backends](docs/configuration.md#choosing-backends).

<a id="security-and-data"></a>

> On a shared host, [require Web pairing](docs/configuration.md#pairing-and-remote-access) first. By default, other local users and anyone who can reach the loopback address via port forwarding can act as the service account.

```sh
bin/mogud doctor && bin/mogud
```

**Start a chat.** Leave the service running. Open the Web URL it prints, or run this in a second terminal from the same directory:

```sh
bin/mogu --check && bin/mogu
```

Check the host, choose a model with `/model`, and send a message (charges may apply). `/quit` closes the client. Reopen it and use `/resume` to continue. To stop the service, press `Ctrl+C` in terminal 1. [Troubleshooting](docs/configuration.md#troubleshooting)

## Documentation

- **Use:** [User guide](docs/guide.md#english) · [Shortcuts](docs/guide.md#key-bindings) · [Web and Android](web/README.md#use) · [Pair a phone or use SSH](docs/configuration.md#pairing-and-remote-access)
- **Configure:** [Settings](docs/configuration.md#english) · [Run at login](docs/configuration.md#systemd) · [Backup and upgrades](docs/configuration.md#backup-and-restore)
- **Extend:** [Lua plugins](docs/plugins.md#english) · [Telegram notifications](docs/notifications.md#english) · [Tool views and Worker](docs/tool-views.md#english)
- **Develop:** [Contributing](CONTRIBUTING.md#english) · [Architecture](docs/architecture.md#english) · [Add a backend](docs/backends.md#english) · [Protocol](docs/protocol.md#english) · [Testing](docs/testing.md#english)

## Roadmap

Improve Web, Android, plugins, multi-host workflows, and [Antigravity CLI support](docs/testing.md#open-issues-and-acceptance-criteria). Explore more backends and authenticated relays.

[Known limitations](docs/configuration.md#known-limitations) · [Changelog](CHANGELOG.md#english) · [Security policy](SECURITY.md#reporting-a-vulnerability)
