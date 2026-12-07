# Progress log

One entry per Claude Code session, newest last (see CLAUDE.md).

## 2026-12-08 · Phase 0: repo · done

**Files changed**
- `docs/PLAN.md` (new): Markdown export of "Scriptcast build plan: Script → ElevenLabs → Drive → WhatsApp/Mail" (20-page PDF, Dec 8, 2026).
- `CLAUDE.md` (new): the rules block from PLAN.md "Build phases for Claude Code", verbatim.
- `docs/PROGRESS.md` (new): this log.

**Tests run**
- No Go code yet, so no `go vet` / `go test` this phase.
- Checked that every hyperlink in the PDF (9 distinct URLs) is in PLAN.md, every PDF section appears as a heading, all 20 config keys, 5 secret names and 10 error codes are present, and all 11 phases are listed. Result: nothing missing.
- Checked that the `CLAUDE.md` rules are identical to the block in PLAN.md. Result: identical.

**Assumptions**
- The GitHub repo already exists as `shtmthw/Scriptcast` (public, capital S) and is this checkout's `origin`. It was not recreated or renamed. GitHub URLs are case-insensitive, so the plan's `raw.githubusercontent.com/shtmthw/scriptcast/...` installer URL resolves. The Go module path stays lowercase `github.com/shtmthw/scriptcast` as the plan says; nothing imports it remotely, so the case difference does not affect builds.
- The source PDF stays untracked in the repo root; whether to commit it is the owner's call.

**PLAN.md edits** (format only, no content changes)
- The architecture diagram (an image in the PDF) is redrawn as a Mermaid flowchart with the same boxes and arrows.
- The security checklist is rendered as Markdown checkboxes so Phase 10 can tick them off.
- "Google OAuth for installed apps", "Drive upload guide" and the ElevenLabs "API reference" had no links in the PDF and are left unlinked; those rows are marked **verify** anyway.

## 2026-12-08 · Phase 1: core skeleton · done (live Keychain/KWallet checks are the owner's)

**Files changed** (all new)
- `go.mod` (module `github.com/shtmthw/scriptcast`, `go 1.24`, no dependencies), `.gitignore` (`/scriptcast`, `/dist/`).
- `internal/buildinfo/buildinfo.go`: `Version`, `Commit`, `GoogleClientID`, `GoogleClientSecret` for `-ldflags -X`; `CommitID()` falls back to the VCS revision Go embeds.
- `internal/config/config.go`, `config_test.go`: the 20 settings, defaults, validation, `Load`/`Save`, `WritePrivate` (atomic, 0600 file, 0700 dir).
- `internal/events/events.go`, `events_test.go`: event types, steps, states, the 10 error codes, JSON-lines and human output, secret redaction.
- `internal/secrets/`: `secrets.go` (names, `Store`, env overrides, `Open` backend detection), `exec.go` (helper runner with filtered env), `keychain.go` (macOS `security`), `secrettool.go` (libsecret `secret-tool`), `file.go` (0600 fallback), `memory.go` (fake backend for tests); tests `secrets_test.go`, `faketools_test.go` (fake `security` and `secret-tool` binaries), `live_test.go` (opt-in, real backend).
- `cmd/scriptcast/main.go`, `app.go`, `commands.go`, `cli_test.go`: dispatch, flag parsing that allows flags after positionals, `version`, `status`, `config show|set`, `secret set|delete`; `run`, `parse`, `voices`, `models`, `quota`, `auth`, `test` exit 2 with "not built yet (build phase N)".

**Tests run**
- `go vet ./...`: clean for linux/amd64, linux/arm64, darwin/arm64, darwin/amd64.
- `go test ./...`: pass. 59 top-level tests pass, 1 skipped (`TestLiveBackend`, opt-in). `go test -race ./...`: pass.
- Test binaries cross-compile for darwin/arm64 and darwin/amd64 (`go test -c`); not run on a Mac.
- "ps never shows a secret": `TestNoSecretInChildArgvOrEnv` records the argv, environment and stdin of every `security` / `secret-tool` child. It checks that the value and its base64 form appear only on stdin, and that no `SCRIPTCAST_SECRET_*` variable (any case) reaches a child. Mutation check: with env filtering removed, the test fails.
- "secret set through stdin round-trips": `TestSecretSetRoundTripsThroughStdin` (CLI → store), plus round trips of awkward values (quotes, `$()`, Unicode, JSON, newlines, a leading `-w`) through the fake Keychain, fake Secret Service and file backends.
- Smoke test of the built binary on this Arch/KDE machine, with a scratch `XDG_CONFIG_HOME`: `status` detected `secret-service` (KWallet) through the read-only probe with no prompt; `config set` wrote a 0600 file in a 0700 dir; `secret set NAME VALUE` exits 2 without echoing the value. Nothing was written to the keyring.
- Not run (owner checks): the live write round trip in the macOS Keychain and in KWallet (`TestLiveBackend` and the CLI steps in the handoff).

**Assumptions** (the plan leaves these open; GUI phases rely on them)
- `--json` output of non-pipeline commands: zero or more `warning` events, then one `result` event whose `data` is the payload (no `job` field), then `done`. Failures emit `error` plus `{"type":"done","ok":false}`. An error with no GUI action omits `code`. If `--json` appears in the args, an argument error is also reported as an event.
- `--json` exists only where the contract lists it (`status`, `config show`). `version`, `config set` and `secret set|delete` report through the exit code and stderr. Exit codes: 0 ok, 1 operation failed (e.g. the keychain refused), 2 usage or config error (including an invalid config file).
- `status --json` data: `version`, `commit`, `os`, `arch`, `config_path`, `secrets_backend` (`keychain` | `secret-service` | `file` | `unavailable`), `secrets_warning` and `secrets_detail` (fallback only, the detail carries the KWallet hint), `secrets` (list of `{name, set, source}`, where source is `env` or the backend; never a value), `connected` (`elevenlabs`, `google`, `whatsapp_cloud_api`, `smtp`: credentials present, nothing checked online), `google_client` (`imported` when `google_client_id` is set in config, else `built_in` when baked in, else `none`), `whatsapp_mode`, `email_mode`.
- Enum values: `share_mode` = `auto` | `anyone_with_link` | `private`; `whatsapp_mode` = `click_to_chat` | `cloud_api`; `email_mode` = `drive_invite` | `smtp`.
- Defaults: `eleven_model` `eleven_multilingual_v2`, `eleven_output_format` `mp3_44100_128`, `share_mode` `auto`, `save_local_copy` true, `drive_full_access` false, `whatsapp_mode` `click_to_chat`, `wa_template` `voiceover_ready`, `wa_template_lang` `en`, `wa_api_version` `v26.0`, `email_mode` `drive_invite`, `smtp_port` 587, `message_template` as in the plan. Empty: `eleven_voice` (use the file's), `drive_parent_folder` (My Drive root), `google_client_id`, `default_country_code` (open decision left to the owner), SMTP host/user/from, `wa_phone_number_id`.
- `config set key=` with an empty value restores the default. Validation: `message_template` must contain `{link}`; `default_country_code` is 1 to 3 digits with a leading `+` stripped; `eleven_output_format` must be `mp3_<rate>_<kbps>`; `wa_template` lower case, digits and underscores. All pairs are checked before anything is saved. Unknown keys in the file give a warning; invalid values are a config error. Secret names passed to `config set` are refused, and the value is not echoed.
- The config dir honours `$XDG_CONFIG_HOME` on Linux (`os.UserConfigDir`).
- `secret set` trims surrounding whitespace from stdin, rejects empty values, NUL bytes and values over 64 KiB, and refuses a value given as an argument (without echoing it). It warns when a `SCRIPTCAST_SECRET_*` override shadows the stored value. Deleting a missing secret succeeds.
- Keychain: service `Scriptcast`, account = secret name. `status` checks items with `find-generic-password` without `-w`, so it never decrypts or prompts. The `security -i` line is capped at 4000 bytes (enough for a Google token); the read-back catches any truncation anyway.
- Secret Service: attributes `service=Scriptcast`, `account=<name>`, label `Scriptcast <name>`. Probe = `secret-tool lookup` of an account that never exists (no unlock prompt), 10 s timeout. Any probe failure, or no `secret-tool`, selects the fallback `~/.config/scriptcast/secrets.json` (0600) with the plan's warning text. macOS never uses the fallback.
- Not handled: secrets written to the fallback file are not migrated if a Secret Service appears later; they must be set again.
- SIGINT/SIGTERM cancel a context passed to every command; the 2-second cancel test belongs to Phase 6.

**PLAN.md edits**
- None.
