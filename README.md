# Scriptcast

Scriptcast turns a video script (`.txt`) into an ElevenLabs voiceover, files the MP3 and the script in a Google Drive folder named after the title inside the client's folder, and sends the title folder's link by WhatsApp or email. It runs as a native macOS app, a Linux (Qt) app, or a command line tool.

```text
script.txt  →  ElevenLabs voiceover  →  Drive folder "<client>/<title>"  →  WhatsApp / email
```

In Drive, every run names a client, and each script gets its own folder inside that client's folder:

```text
My Drive (or the folder set as drive_parent_folder)/
└── Acme Media/                 the client folder: private, never shared or sent
    └── Agentic AI Ep 3/        the link editors get, shared by the sharing setting
        ├── Agentic AI Ep 3.mp3
        └── Agentic AI Ep 3.txt
```

Client names match ignoring case and extra spaces, so "acme media" reuses "Acme Media". Title folders made before client folders existed stay where they are; a run that creates the new `<client>/<title>` folder says so, because its link is new.

## Screenshots

After a run, on macOS (left) and Linux (right): the steps, the title folder's link, and who it went to.

<p>
  <img src="docs/screenshots/macos-main.png" alt="Scriptcast on macOS after a run: script list, client Acme Media, the four steps done, and the Drive folder link sent by WhatsApp and email" width="420">
  <img src="docs/screenshots/linux-main.png" alt="Scriptcast on Linux after the same run" width="420">
</p>

Settings → Accounts, where the ElevenLabs key and Google Drive are set up:

<p>
  <img src="docs/screenshots/macos-settings.png" alt="macOS Settings, Accounts tab: ElevenLabs API key stored in the keychain, Google Drive connected with the built-in OAuth client" width="420">
  <img src="docs/screenshots/linux-settings.png" alt="Linux Settings, Accounts tab" width="420">
</p>

The apps draw these themselves with demo data (`--screenshots DIR`); CI makes fresh ones on every push.

## Install

One command, in Terminal (macOS) or Konsole (Arch Linux):

```sh
curl -fsSL https://raw.githubusercontent.com/shtmthw/scriptcast/main/install.sh | bash
```

- **macOS 14 or later:** installs `Scriptcast.app` in `/Applications` (or `~/Applications`) and links the `scriptcast` command into `~/.local/bin`.
- **Arch Linux:** installs `pyside6`, `libsecret` and `xdg-utils` with pacman, then Scriptcast under `~/.local` with a menu entry.
- Update: run the same command again. It replaces the installed copy with the latest release and says which version it replaced; settings and keys stay.
- Uninstall: `curl -fsSL https://raw.githubusercontent.com/shtmthw/scriptcast/main/install.sh | bash -s -- --uninstall`

Install with the one-liner rather than a browser download: browsers mark the unsigned macOS app as quarantined and Gatekeeper blocks it.

Arch users can also build the package: `cd packaging/arch && makepkg -si`.

## First run

Open Scriptcast, then **Settings** (⌘, on macOS, Settings → Configure on Linux):

1. **Accounts:** paste the ElevenLabs API key and press Test. Press **Connect Google Drive** and approve in the browser.
2. **General:** set the default country code (for example `880`) if numbers are written with a leading 0.
3. **WhatsApp** and **Email:** the defaults need no setup. WhatsApp opens with the message typed (you press Send), and email goes out as a Google Drive share invite. For fully automatic WhatsApp, see [docs/SETUP.md](docs/SETUP.md).

Then add scripts, type the **Client** (or pick one of the client folders already in Drive from its list), and press Check or Run. Run stays greyed out until a client is typed. The line under the field says whether the client's folder exists or is created on the first run. The app never remembers the client between launches, so each session starts with an empty field.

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

See [examples/Sample Episode.txt](examples/Sample%20Episode.txt). Long scripts are split automatically. Running the same title again for the same client updates the files in its Drive folder instead of making a new one. Two scripts with the same title in one run are refused (the second would replace the first's files), so change one `title:` line or run them separately. The same goes for two titles that would save to the same local MP3, such as `Ep 5/1` and `Ep 5:1` (both `Ep 5-1.mp3`, since `/` and `:` can't be in file names).

## Command line

Both apps run the same `scriptcast` core, which also works headless (cron, SSH):

```sh
scriptcast run --client "Acme Media" "Sample Episode.txt"   # the whole pipeline
scriptcast run --client "Acme Media" --dry-run *.txt        # check and estimate; spends nothing
scriptcast run --client "Acme Media" --voice Aria --whatsapp +8801712345678 --no-open ep.txt
scriptcast clients                                  # the client folders in Drive
scriptcast parse ep.txt                             # title, characters, requests
scriptcast voices | models | quota
scriptcast auth google                              # connect Drive (browser sign-in)
printf '%s' "$KEY" | scriptcast secret set elevenlabs_api_key
scriptcast config show; scriptcast config set default_country_code=880
scriptcast test whatsapp +8801712345678; scriptcast test email you@example.com
scriptcast status
```

`--client` is required for every run, dry runs included: a missing or invalid name (empty, a line break or other control character, over 100 characters) stops before anything is called or spent. Add `--json` for one JSON event per line (what the apps read). Exit codes: `0` all scripts succeeded, `1` at least one failed, `2` usage or setup error. Secrets are only ever read from stdin or the keychain (macOS Keychain, or the Secret Service: KWallet, GNOME Keyring, KeePassXC). On KDE Plasma, switch on "Use KWallet for the Secret Service interface" in System Settings.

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

## Releases

Every merge into `main` publishes the next patch release (v0.1.0, v0.1.1, …) once CI passes, and the install command above then installs or updates to it. To start a new minor or major version, push its tag: `git tag v0.2.0 && git push origin v0.2.0`; the next merge releases v0.2.1. Details in [docs/SETUP.md](docs/SETUP.md#6-releases).

## License

MIT; see [LICENSE](LICENSE).
