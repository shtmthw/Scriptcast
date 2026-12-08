# Scriptcast

Scriptcast turns a video script (`.txt`) into an ElevenLabs voiceover, files the MP3 and the script in a Google Drive folder named after the title, and sends the folder link by WhatsApp or email. It runs as a native macOS app, a Linux (Qt) app, or a command line tool.

```text
script.txt  →  ElevenLabs voiceover  →  Drive folder "<title>"  →  WhatsApp / email
```

## Install

One command, in Terminal (macOS) or Konsole (Arch Linux):

```sh
curl -fsSL https://raw.githubusercontent.com/shtmthw/scriptcast/main/install.sh | bash
```

- **macOS 14 or later:** installs `Scriptcast.app` in `/Applications` (or `~/Applications`) and links the `scriptcast` command into `~/.local/bin`.
- **Arch Linux:** installs `pyside6`, `libsecret` and `xdg-utils` with pacman, then Scriptcast under `~/.local` with a menu entry.
- Uninstall: `curl -fsSL https://raw.githubusercontent.com/shtmthw/scriptcast/main/install.sh | bash -s -- --uninstall`

Install with the one-liner rather than a browser download: browsers mark the unsigned macOS app as quarantined and Gatekeeper blocks it.

Arch users can also build the package: `cd packaging/arch && makepkg -si`.

## First run

Open Scriptcast, then **Settings** (⌘, on macOS, Settings → Configure on Linux):

1. **Accounts:** paste the ElevenLabs API key and press Test. Press **Connect Google Drive** and approve in the browser.
2. **General:** set the default country code (for example `880`) if numbers are written with a leading 0.
3. **WhatsApp** and **Email:** the defaults need no setup. WhatsApp opens with the message typed (you press Send), and email goes out as a Google Drive share invite. For fully automatic WhatsApp, see [docs/SETUP.md](docs/SETUP.md).

The agency's one-time setup (Google Cloud OAuth client, ElevenLabs key, Meta WhatsApp) is in [docs/SETUP.md](docs/SETUP.md).

## Script files

A script is a UTF-8 `.txt` file. An optional header above a line with only `---` sets the details; without one, the file name is the title.

```text
title: Agentic AI Ep 3 - Tool Calling
voice: Rachel
model: eleven_multilingual_v2
language: hi
whatsapp: +8801712345678
email: editor@example.com, owner@example.com
---
Script body starts here...
```

See [examples/Sample Episode.txt](examples/Sample%20Episode.txt). Long scripts are split automatically. Running the same title again updates the files in its Drive folder instead of making a new one.

## Command line

Both apps run the same `scriptcast` core, which also works headless (cron, SSH):

```sh
scriptcast run "Sample Episode.txt"                 # the whole pipeline
scriptcast run --dry-run *.txt                      # check and estimate; spends nothing
scriptcast run --voice Aria --whatsapp +8801712345678 --no-open ep.txt
scriptcast parse ep.txt                             # title, characters, requests
scriptcast voices | models | quota
scriptcast auth google                              # connect Drive (browser sign-in)
printf '%s' "$KEY" | scriptcast secret set elevenlabs_api_key
scriptcast config show; scriptcast config set default_country_code=880
scriptcast test whatsapp +8801712345678; scriptcast test email you@example.com
scriptcast status
```

Add `--json` for one JSON event per line (what the apps read). Exit codes: `0` all scripts succeeded, `1` at least one failed, `2` usage or setup error. Secrets are only ever read from stdin or the keychain (macOS Keychain, or the Secret Service: KWallet, GNOME Keyring, KeePassXC). On KDE Plasma, switch on "Use KWallet for the Secret Service interface" in System Settings.

## Building from source

Go 1.24 or later, standard library only.

```sh
go test ./...
go build -o scriptcast ./cmd/scriptcast
scripts/build-linux.sh        # dist/scriptcast-linux-{amd64,arm64}.tar.gz
scripts/build-macos.sh        # dist/Scriptcast.app (on macOS, Command Line Tools)
python3 linux/scriptcast_gui.py   # the Linux GUI, finds ./scriptcast or one on PATH
```

The plan and the build log are in [docs/PLAN.md](docs/PLAN.md) and [docs/PROGRESS.md](docs/PROGRESS.md).
