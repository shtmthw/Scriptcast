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

## 2026-12-08 · Phase 2: parser, chunker, MP3 joiner · done

**Files changed** (all new)
- `internal/script/script.go`, `script_test.go`: `Parse(name, data)` and `ParseFile(path)` return a `Script` (title, voice, model, language, WhatsApp and email lists, text, code-point count, warnings) or a `*script.Error` with the file name and line number. Also `SplitList` (comma lists) and `Characters` (code points).
- `internal/eleven/chunk.go`, `chunk_test.go`: `ChunkLimit(modelMax)` and `Split(text, limit)`.
- `internal/mp3/mp3.go`, `mp3_test.go`, `ffmpeg_test.go`: `Parse(data)` returns an `Audio` (frames only, frame count, sample rate, channels, `Duration()`); `Join(parts...)` concatenates the chunks.

**Tests run**
- `gofmt -l .`: clean. `go vet ./...`: clean for linux/amd64, linux/arm64, darwin/arm64, darwin/amd64.
- `go test ./...` and `go test -race ./...`: pass. 75 top-level tests pass (16 new, with 81 subtests), 1 skipped (`TestLiveBackend`, opt-in from Phase 1).
- "Done when", table tests: `TestParse` covers a header with every key, no header, `---` inside a body with and without a header, BOM, CRLF, BOM plus CRLF, lone CR, trailing whitespace, a misspelled key, repeated keys, and Hindi. `TestParseErrors` covers an empty title, empty text, a missing title, a bad language, NUL, UTF-16, invalid UTF-8 and over 1 MB. `TestSplit` covers Hindi danda splits (with and without a space after `।`, the double danda `॥`, Bengali `।`), plus paragraph, sentence, line-break, word and hard-cut fallbacks. `TestSplitInvariants` checks 320 generated texts: no text is lost or reordered, and every chunk fits.
- "Done when", ffmpeg: `TestJoinFFmpegFiles` makes two MP3s with ffmpeg n9.0.2 (libmp3lame, 1.3 s and 2.2 s, each with an ID3v2 tag and an Info/LAME header, one with ID3v1 too), joins them, and runs ffprobe. At mp3_44100_128 mono: inputs 1.300000 s + 2.200000 s = 3.500000 s, joined 3.578688 s, a difference of 0.079 s (pass, limit 0.1 s). mp3_44100_192 stereo: joined 3.578708 s (pass). In all three formats, the joined ffprobe duration matches the frame count within 0.1 ms, and `ffmpeg -v error` decodes the joined file with no errors.
- Mutation checks: each change below made at least one test fail. Removing the danda as a sentence end; skipping BOM stripping; skipping CRLF conversion; breaking `---` detection; dropping the misspelled-key guard; dropping the paragraph preference; dropping the combining-mark guard; keeping the Info/Xing/VBRI frame; not skipping ID3v2 by size; not confirming the first frame.

**Assumptions**
- Header: the separator is the first line whose trimmed text is `---`. Keys may have spaces around them, and values may contain colons. Repeated `whatsapp`/`email` lines add up; any other repeated key keeps the last value, with a warning. An empty optional value means unset. Suppose the block above `---` has a known key but also a line that isn't one (for example, a misspelled key). Then, as the plan says, the whole file is script, and a warning names that line, because otherwise the header would be voiced without notice.
- Text: UTF-16 (BOM), NUL bytes and invalid UTF-8 are refused with "save it as UTF-8 text". Lone CR is turned into LF as well as CRLF. Trailing whitespace is trimmed on every line, and the text is trimmed at both ends. Empty text is an error. The 1 MB limit is 1,048,576 bytes, and `ParseFile` reads no more than that plus one byte.
- `language` must be two ASCII letters and is stored lower case. `voice` and `model` are stored as written; Phase 3 resolves them. `SplitList` only splits, trims and drops empty items and exact repeats. Phone normalising and email checks are Phase 5.
- The title is not sanitised for local file names here. That belongs where `<title>.mp3` is saved (Phase 6, and it is on the Phase 10 checklist).
- Chunker: greedy, so each chunk is as long as the limit allows. It ends at the last paragraph break in reach (a whitespace run with two or more newlines), else the last sentence end, else the last space, else a hard cut. Sentence ends beyond the plan's list: `…`, `॥`, and a single line break. `.` `!` `?` `…` count only before whitespace, so `3.14` and URLs stay whole. A danda needs no space after it. Closing quotes and brackets stay with their sentence. A hard cut never lands just before a combining mark (vowel sign, virama). There is no minimum chunk size, so a short paragraph followed by one longer than the limit becomes its own request.
- MP3: Layer III only (MPEG-1, 2 and 2.5). Free-format bitrate is not supported. ID3v2 tags are skipped by their declared size (several in a row, with footers). Xing/Info is looked for after the side info, and 2 bytes later after a CRC. VBRI is looked for at byte 36, in the first frame only. Junk is skipped by finding a frame followed by another frame of the same format. A trailing tag (ID3v1, APE, Lyrics3) or a truncated last frame ends the stream. The first frame of a chunk counts only if another frame follows it (or it ends the file), so stray 0xFF bytes are not taken for audio. All chunks must share sample rate and channel count, otherwise "chunk N is X Hz mono but chunk 1 is …".
- The joined file has no ID3 tag and no new Xing/Info header, as the plan says. That is exact for constant-bitrate streams (all ElevenLabs `mp3_*` formats are CBR). A VBR source would need a fresh Xing header for some players.
- Each chunk keeps its own encoder delay and padding, so about 25 to 50 ms of near-silence sits at each join at 44.1 kHz. This is why the joined file is 0.079 s longer than the two inputs' gapless durations. At 22.05 kHz the extra time is 50 to 76 ms per chunk, so `mp3_22050_32` is checked only against the frame-exact duration.
- `TestJoinFFmpegFiles` needs `ffmpeg` (with libmp3lame) and `ffprobe` on PATH. Without them it skips, unless `SCRIPTCAST_REQUIRE_FFMPEG` is set, in which case it fails. Phase 9 CI should install ffmpeg and set that variable.
- Not done: `examples/Sample Episode.txt`. No phase assigns it, and the plan's sample `whatsapp: +8801712345678` looks like a real Bangladeshi mobile number. In Cloud API mode, running the sample would message a stranger.

**PLAN.md edits**
- None.

## 2026-12-08 · Phase 3: ElevenLabs client · done (live Hindi check is the owner's)

**Files changed**
- New `internal/eleven/client.go`: `Client` and `New(baseURL, apiKey)`. Base URL from `SCRIPTCAST_ELEVENLABS_BASE_URL` (default `https://api.elevenlabs.io`). It must be https; plain http is allowed only to loopback, for tests. The HTTP client has timeouts, uses TLS 1.2 or newer and follows no redirects. It retries 429 and 5xx answers 3 times, honouring `Retry-After`.
- New `internal/eleven/errors.go`: `APIError`, `ErrorCode`, `IsMissingPermission`, and a tolerant parser for error bodies.
- New `internal/eleven/account.go`: `Voices` (all pages), `Models`, `FindModel`, `Subscription`, `SupportsStitching`, `SupportsLanguageCode`.
- New `internal/eleven/tts.go`: `Speak(SpeechRequest) (*Speech, error)`. It splits the text, voices the chunks in order with stitching, checks each answer is MP3, and joins them with `mp3.Join`.
- New `internal/eleven/resolve.go`: `IsVoiceID`, `ResolveVoice`, `VoiceError`.
- New `internal/eleven/eleventest/eleventest.go`: a fake ElevenLabs API, reusable by the Phase 6 end-to-end test. It records a violation, and answers 400, when stitching or any other request rule is broken.
- Tests, all new: `internal/eleven/tts_test.go`, `account_test.go`, `resolve_test.go`, `live_test.go` (opt-in), and `cmd/scriptcast/eleven_test.go`.
- New `cmd/scriptcast/eleven.go`: the `voices`, `models` and `quota` commands. Changed `cmd/scriptcast/app.go` (they are wired in and listed in help) and `cli_test.go` (the not-built test drops them).
- `internal/eleven/chunk.go`: the package doc comment moved to `client.go`. No code change.

**Tests run**
- `gofmt -l .`: clean. `go vet ./...`: clean for linux/amd64, linux/arm64, darwin/arm64, darwin/amd64. Test binaries for `internal/eleven` build for darwin/arm64 and darwin/amd64.
- `go test ./...` and `go test -race ./...`: pass. 120 top-level tests pass (45 new), 3 skipped: `TestLiveBackend` (Phase 1) plus the new opt-in `TestLiveAccount` and `TestLiveHindiTwoParagraphs`.
- "Done when", mock: `TestSpeakStitchesAtMostThreePreviousRequestIDsNewestLast` covers eleven_multilingual_v2, eleven_flash_v2_5 and eleven_v4 with 6 chunks. Request k sends exactly the previous min(3, k−1) issued IDs, oldest first and newest last. The first request has no `previous_request_ids` field. `TestSpeakSendsNoPreviousRequestIDsOnElevenV3` checks that no eleven_v3 request has the field. The fake also checks every request on its own: at most 3 IDs, which must be the latest issued IDs in issue order, and none on eleven_v3. `TestMockRejectsBrokenStitching` proves the fake catches 4 IDs, newest first, stale IDs, unknown IDs, and any list (even empty) on eleven_v3.
- Other coverage: IDs aged past 110 minutes are dropped; a missing `request-id` header gives one warning; request shape (path, `output_format`, `xi-api-key`, JSON body, `language_code` only where supported); the 5,000-character cap; MP3 joining; retries (Retry-After as seconds or a date, capped at 2 minutes, backoff of 1, 2 and 4 s, giving up after 4 attempts); error-code mapping; the key redacted from error text; no redirects followed; cancelling during backoff or a slow request returns in well under 2 s; voices paging and a repeated-token guard; the models limit field and its fallback; credits; and voice name resolution.
- Mutation checks: each change below made at least one test fail. Sending more than 3 IDs, newest first, or the oldest three; stitching on eleven_v3; no age limit; never stitching; `language_code` to multilingual v2; ignoring Retry-After; no retry on 429 or on 5xx; no missing-permission detection; no key redaction. Two mutants survived, and neither changes behaviour. An empty slice on the first request is dropped by `omitempty`, so the JSON is identical. Moving the missing-permission case below the 401 case still yields `eleven_auth`.
- Smoke test of the built binary, with a fake key in the env override so the keyring was not read. `models --json` against a closed port gives an error event and exit 1. An http base URL to a non-loopback host gives exit 2 and names the variable.
- Not run (owner checks): `TestLiveAccount` and `TestLiveHindiTwoParagraphs` against the real API, and `voices`/`models`/`quota` with the real key.

**Verify rows (ElevenLabs)**
- Confirmed in the docs: `POST /v1/text-to-speech/{voice_id}` with `xi-api-key`, `output_format` as a query parameter, and `language_code` not supported on multilingual v2. Stitching: at most 3 `previous_request_ids` (more gives 400), newest last, under 2 hours old, not on eleven_v3. `GET /v1/models` returns a bare array whose limit field is now `maximum_text_length_per_request`; `max_characters_request_subscribed_user` is deprecated. `GET /v2/voices`: `page_size` at most 100, `has_more` and `next_page_token`. Subscription: `character_count`, `character_limit`, `next_character_count_reset_unix`, `tier`, `status`.
- `request-id`: appears only in the stitching guide's code, which also mentions `character-cost`. The live Hindi test fails if either request lacks it, and logs the character-cost totals.
- Error body shape (`{"detail":{"status","message"}}`, statuses `invalid_api_key`, `quota_exceeded`, `missing_permissions`, `voice_not_found`) is from memory. The docs' errors page returned 403, and the reference documents only 422. The parser also accepts `detail.code`, a string `detail`, FastAPI lists and plain text.

**Assumptions**
- `voices --json` data: `{"voices":[{voice_id, name, category, description, labels, preview_url}]}`, every page, sorted by name (case-insensitive). `models --json` data: `{"models":[{model_id, name, description, max_characters, languages:[{language_id,name}], supports_stitching, supports_language_code}]}`, text-to-speech models only, in API order. `max_characters` is 0 when ElevenLabs gives no limit.
- `quota --json` data: `{"available":true, tier, character_count, character_limit, characters_left, next_reset_unix, status, can_extend}`. A key without `user_read` gives `{"available":false,"message":…}` with exit 0 and no error event: the plan says "skip quietly", so the GUI hides the credits line.
- Exit codes and errors for these commands. No key stored: `eleven_auth` error, exit 2 (a config error). A bad base URL: exit 2. Rejected key, missing permission or no credits: `eleven_auth` or `eleven_quota`, exit 1. Network failure: exit 1 with no code. Retries appear as `log` events.
- Error-code mapping. A permission problem → `eleven_auth`. A status containing quota or credit, or HTTP 402 → `eleven_quota`. `voice_not_found`, or a bare 404 from text-to-speech → `voice_not_found`. Any other 401 or 403 → `eleven_auth`. Everything else has no code.
- Retries: only 429 and 5xx, as the plan says. Network errors and a broken audio download are not retried, because a TTS request the server finished may already have been charged.
- `language_code` is withheld from eleven_multilingual_v2, eleven_multilingual_v1 and eleven_monolingual_v1. Other models get it; the API ignores it where unsupported.
- Stitching is off for `eleven_v3` and any `eleven_v3_*` model. Request IDs are dated when their answer arrives and dropped after 110 minutes, a margin under the API's 2 hours.
- Voice resolution, as the plan says. Exactly 20 ASCII letters and digits counts as an ID and is used as is (no lookup needed). Otherwise the first rule with any match decides: exact name, then the part before `" - "`, then prefix. Two or more matches is an error listing every name and ID; the GUI code is `voice_not_found` for both cases.
- `Speech` reports code points sent and the `character-cost` header total side by side. The plan's "check against the character-cost header" is left to Phase 6 to warn on, after the live test shows how the header relates to cheaper models (e.g. Flash).
- Limits: 64 MB of audio per request, 16 MB per JSON answer. 1 minute per attempt for GETs; 5 minutes overall per text-to-speech request (4 minutes to the first header).

**PLAN.md edits**
- "API facts to build against": the `request-id` row now records what the docs show and points to the live test (still marked **verify live**). The `/v1/models`, `/v2/voices` and `/v1/user/subscription` row is updated to the current field names, with links; it is no longer marked verify. A new row records the error-body shape as from memory, marked **verify**.
