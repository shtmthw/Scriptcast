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

## 2026-12-08 · Phase 4: Google OAuth and Drive · done (live Google checks are the owner's)

The session hit a usage limit partway through and continued after it reset. This entry replaces the "paused" entry written then.

**Files changed**
- New `internal/google/`:
  - `google.go`: endpoints, each overridable by `SCRIPTCAST_GOOGLE_{AUTH,TOKEN,REVOKE,DRIVE,UPLOAD}_URL` (https, or http to loopback only). One HTTP client with TLS 1.2 or newer, timeouts, and no redirects followed. Error types and token redaction (registered values plus Google token shapes).
  - `oauth.go`: `ParseClientJSON` (Desktop app clients only), `ResolveClient` (imported client first, else the ldflags one), and `Authorize`: listens on 127.0.0.1 on a random port; PKCE S256; random state compared in constant time; `access_type=offline` and `prompt=consent`. It takes one callback, checks the Host header, closes the listener before the code exchange, times out after 5 minutes and stops on cancel. Also `Refresh` and `Revoke`.
  - `token.go`: `Token` (the `google_token` JSON) and `TokenSource`, which refreshes 2 minutes before expiry and saves the new token. `StaticToken`.
  - `drive.go`: about.get; find or create a folder (escaped `q`, oldest first, looked up again after a failed create so no duplicate is made); revisions; `SharePlan` and `Share`. Retry rules: rate limits always, 5xx and network failures only on idempotent calls, one refresh after a 401.
  - `upload.go`: resumable upload (POST for a new file, PATCH for a new revision), resume from 308 `Range`, a status query after a failure, a new session after 404 or 410, a check that the session host is Google's upload host, and an MD5 check.
  - `publish.go`: `Publish`, the Drive step Phase 6 will call.
  - Tests: `oauth_test.go`, `token_test.go`, `drive_test.go`, `upload_test.go`, `publish_test.go`, and `live_test.go` (opt-in).
- New `internal/google/googletest/` (`googletest.go`, `query.go`): a reusable fake of Google OAuth and Drive v3 with a fake browser. It records broken rules: PKCE pair, loopback redirect, `q` escaping, chunk sizes, `supportsAllDrives`, notification parameters. It hides hand-made items from drive.file tokens and injects faults (failures before or after the work, dropped or 503 chunks, expired sessions).
- New `cmd/scriptcast/google.go` and `google_test.go`: the `auth google` command. `app.go`: `auth` wired in, an `openURL` seam, help updated. `cli_test.go`: a browser seam (a test fails if it would open a real browser), `runCtx`, and `auth` dropped from the not-built test.
- `internal/secrets/exec.go`: new exported `ChildEnv()`, so the browser opener's environment has no `SCRIPTCAST_SECRET_*` variables.

**Tests run**
- `gofmt -l .`: clean. `go vet ./...`: clean for linux/amd64 and darwin/arm64. Test binaries for `internal/google` and `cmd/scriptcast` build for darwin.
- `go test ./...` and `go test -race ./...`: pass. 178 top-level tests pass (58 new). 5 are skipped, all opt-in live tests: the 3 from earlier phases plus `TestLiveTwoRunsSameTitle` and `TestLiveRevokedTokenGivesReauth`.
- "Done when", mock:
  - PKCE: `TestAuthorizeVerifiesPKCEAndReturnsTokens` (the fake's token endpoint checks S256(verifier) against the challenge). `TestFakeTokenEndpointChecksPKCEPair` shows the fake refuses a wrong verifier and a `plain` challenge.
  - State and listener: `TestAuthorizeRejectsWrongState` (no exchange happens). `TestAuthorizeListensOnLoopbackOnly` (reachable on 127.0.0.1, refused on ::1 and on the machine's LAN address). `TestAuthorizeTakesOneCallback`, `TestCallbackHandlerIsSingleUse`, `TestListenerClosedBeforeCodeExchange`. `TestAuthorizeTimesOut` (150 ms in the test; the constant is 5 minutes). `TestAuthorizeStopsOnCancel`.
  - Tokens: `TestTokenSourceRefreshesBeforeExpiry`. `TestTokenSourceInvalidGrantGivesReauthAndKeepsToken` (exact message, not retried). `TestDrive401RefreshesOnce`. `TestTokenSourceNotConnected`.
  - Folders: `TestFolderFindOrCreate` (quotes, apostrophes, backslashes, Bengali), `TestQueryString`, `TestFolderMadeByHandIsInvisibleWithDriveFile`, `TestFolderUnderParent`, `TestEnsureFolderNeverDuplicatesAfterAFailedCreate`.
  - Upload: `TestUploadResumableInChunks`. `TestUploadResumesAfterInterruption` (dropped connection with and without kept bytes, 503, 429). `TestUploadRestartsExpiredSession`. `TestUpload308IsNotARedirect` (a Location header on 308 is not followed). `TestUploadRefusesSessionOnAnotherHost`. `TestUploadChecksChecksum`.
  - Revisions and sharing: `TestSameNamedFileGetsNewRevision` (POST then PATCH, one file, 2 revisions). `TestShareModesMakeTheRightPermissionCalls` (auto, auto with WhatsApp, anyone_with_link, private). `TestShareReportsEachFailure`.
  - "Two runs, same title": `TestPublishTwoRunsSameTitle` (one folder, two files, a second revision of each with the right contents).
- CLI: import and connect (auth_url before result, client ID in config, secret in keychain, token stored, no secret or token in output). Stored client with full access. Human output. No client. Bad client JSON (nothing saved). A denied sign-in keeps the old token. A token Drive rejects is not saved. Browser-open failure gives a warning. Cancel (under 2 s). Logout: revoked; revoke failed but still deleted, with a warning; unreadable token; not connected. Usage errors. The opener gets only the URL in argv and no `SCRIPTCAST_SECRET_*` in env (fake `xdg-open` on PATH).
- Mutation checks: 24 mutants. 23 were caught: escaping, PKCE, state check, loopback bind, single use, closing before the exchange, invalid_grant mapping, refresh leeway, resume status query, following redirects, notification parameters (2), revisions, re-checking after a failed create, retrying 5xx on create, redaction, session host, resuming after 429, scope check, timeout, deleting on logout after a failed revoke, saving a token before the Drive check, opener env filtering. One survived, and it changes nothing: removing the extra redaction registration of an imported client secret, because the same secret is registered again a few lines later.
- Not run (owner checks): `TestLiveTwoRunsSameTitle`, `TestLiveRevokedTokenGivesReauth`, and `scriptcast auth google` against real Google.

**Verify rows (Google)**
- Confirmed in Google's docs (Dec 8, 2026):
  - Endpoints: auth, token, revoke.
  - Loopback `127.0.0.1:<port>` for Desktop app clients (deprecated only for Android, iOS and Chrome). PKCE S256, verifier 43 to 128 characters.
  - Uploads: simple and multipart at 5 MB or less, resumable above. Session URI in `Location`, valid for a week. Chunks are multiples of 256 KiB. 308 has `Range` and no `Location`. Status query `bytes */TOTAL`; 404 means restart. A new revision is PATCH on `/upload/drive/v3/files/{id}`.
  - `supportsAllDrives=true` is required on files.* and permissions.*. `about.get` needs `fields`. `sendNotificationEmail` defaults to true for users and is not allowed for `anyone`.
- Still **verify live**:
  - The revoke token sent in the form body (the docs' sample uses the query string).
  - The `'root' in parents` alias.
  - drive.file on shared-drive items (the docs don't say).
  - Sharing with an address that has no Google account needs notification. This is from memory and the fake models it.

**Assumptions**
- `auth google --json` result data: `{"connected":true,"email":"…","name":"…","scope":"drive.file"|"drive","client":"imported"|"built_in"}`. Events, in order: a `log` (import only), `auth_url`, possibly a `warning` (browser didn't open), `result`, `done`.
- `auth google --logout --json` result data: `{"connected":false,"was_connected":bool,"revoked":bool,"revoke_error":"…"}` (`revoke_error` only when the revoke failed). The exit code is 0 whenever the token was deleted locally; a failed revoke adds a `warning` that names https://myaccount.google.com/connections. `--json` is accepted together with `--logout`; the contract line shows `--json` only on the connect form. **Owner to confirm.**
- Exit codes: no OAuth client, a bad or missing client JSON, or a bad endpoint override → 2. Sign-in timeout, denial, state mismatch, network errors or cancel → 1. Error codes come from the Drive call (`drive_error`, `google_reauth`) and are empty for sign-in failures, which have no button.
- The OAuth client ID necessarily appears in the sign-in URL (the `auth_url` event and the opener's argv); OAuth requires it, and Google treats it as public. The client secret never appears in argv, events, logs, the config file or test fixtures (tests use obviously fake values).
- `invalid_grant` keeps the stored token, so every call gives `google_reauth` until the user reconnects (reconnecting replaces it). The prompt's line on this was cut off.
- The token is saved only after Drive `about.get` accepts it. A failed sign-in leaves the previous token in place. If the Google scope that comes back doesn't include Drive (box unticked), or there is no refresh token, sign-in fails. A stored token from a different OAuth client gives `google_reauth`.
- Share modes:
  - `auto`: viewer per email, plus anyone-with-link when there is a WhatsApp recipient.
  - `anyone_with_link`: viewer per email plus the link.
  - `private`: no permission calls, and nothing removed.
  - Link sharing uses `allowFileDiscovery=false`. Users are added with `sendNotificationEmail=false`; Phase 5 owns invites. Until then, sharing with an address that has no Google account fails, reported per recipient.
  - Permissions go on the folder only; files inherit them.
- Drive:
  - Every call sends `supportsAllDrives=true` (and list calls `includeItemsFromAllDrives=true`). No parent means `'root' in parents` for search and no `parents` on create.
  - Duplicates: the oldest folder or file of a name is reused, with a log line.
  - Chunks are 8 MiB, so a 10-minute MP3 takes 2 requests. At most 4 retries, with backoff of 1, 2, 4 and 8 s or Retry-After (capped at 60 s). Up to 2 new sessions per file.
  - `Publish` returns the result along with the error when only sharing failed.
- Logout makes one revoke retry at most (the user is waiting), and deletes the token even if cancelled.

**PLAN.md edits**
- "API facts to build against":
  - The endpoints/loopback/PKCE row is confirmed, linked and no longer marked verify.
  - New revoke row (**verify live**).
  - The upload row is confirmed and expanded (session, chunks, 308, status query, PATCH for revisions), with links.
  - New row for about.get `fields`, `q` escaping, `sendNotificationEmail`/`allowFileDiscovery` rules and `supportsAllDrives` (confirmed).
  - New row for the `'root'` alias and non-Google sharing (**verify live**, from memory).
- "Open decisions": the shared-drive line now says what is and isn't documented, and how to test it live.
- "Sources": three Google links added.

## 2026-12-08 · Phase 5: delivery · done (live Meta check is the owner's)

The owner asked for Phases 5 to 10 in one session. CLAUDE.md allows one phase per session, so only Phase 5 was built. Phase 4 was finished but not committed when this session started, so its changes share the working tree with Phase 5's.

**Decisions asked and answered this session**
- `test whatsapp` and `test email` take `--json` (CLI contract change, approved).
- `share_mode=private` with `email_mode=drive_invite`: email recipients fail with a reason and no invite is sent.
- `wa_template=hello_world` is sent with no variables, so the live check works before `voiceover_ready` is approved.

**Files changed**
- New `internal/deliver/`:
  - `phone.go`: `NormalizePhone(input, defaultCC)` returns E.164 (`+8801712345678`) or a `*PhoneError` (`phone_invalid`).
  - `recipients.go`: `ParseEmail`, `ParseRecipients` (removes repeats, lists every invalid recipient), `RecipientsError`.
  - `clicktochat.go`: `ChatLink` (`https://wa.me/<digits>?text=…` or `whatsapp://send?phone=…&text=…`) and `Render` (`{title}`, `{link}`).
  - `whatsapp.go`: Cloud API client `NewCloudAPI` / `SendTemplate`, `WhatsAppError` with code mapping, `SetupError`. Base URL from `SCRIPTCAST_WHATSAPP_BASE_URL` (default `https://graph.facebook.com`; https, or http to loopback only). TLS 1.2+, timeouts, no redirects, token redaction.
  - `smtp.go`: `NewSMTP` / `SendAll`. STARTTLS, or implicit TLS on port 465. PLAIN or LOGIN. 7-bit MIME (RFC 2047 subject, quoted-printable UTF-8 body). `SMTPError` with code mapping.
  - `deliver.go`: `Deliverer.Deliver(ctx, Job) []Delivery`, `Settings`/`SettingsFrom`, `DriveStepEmails`, `Subject`, `ErrorCode`.
  - Tests: `phone_test.go`, `recipients_test.go`, `whatsapp_test.go`, `smtp_test.go`, `deliver_test.go`, `live_test.go` (opt-in).
- New `internal/deliver/watest/`: a fake Cloud API send endpoint. It checks the token, phone number ID, version, template name, language and variable count, and the test-number allow list. It records broken rules (a `to` without +, a token in the URL, non-template messages, line breaks in variables) and injects faults (before or after acceptance, dropped connections).
- New `internal/deliver/smtptest/`: a fake SMTP server on 127.0.0.1 with STARTTLS or implicit TLS (throwaway certificate), AUTH PLAIN/LOGIN and rejected recipients. It records broken rules: AUTH or MAIL before an offered STARTTLS, 8-bit data, bare LF, lines over 998, missing headers.
- `internal/google/drive.go`: new `Drive.Invite(ctx, fileID, email, message)`, a reader permission with `sendNotificationEmail=true` and `emailMessage`. Only rate limits are retried. New `internal/google/invite_test.go`.
- `internal/google/googletest/googletest.go`: records `emailMessage` per permission and every notification sent (`Invites()`).
- New `cmd/scriptcast/deliver.go` and `deliver_test.go`: the `test whatsapp|email` commands.
- `cmd/scriptcast/app.go`: `test` is wired in and in help; new `nativeWhatsApp` seam (macOS WhatsApp app check).
- `cmd/scriptcast/google.go`: `openBrowser` also accepts `whatsapp://send?` links, on macOS only.
- `cmd/scriptcast/cli_test.go`: `native` seam in the harness; `test` dropped from the not-built test.

**Tests run**
- `gofmt -l .`: clean. `go vet ./...`: clean for linux/amd64, linux/arm64, darwin/arm64, darwin/amd64. Test binaries for `internal/deliver` and `cmd/scriptcast` build for darwin/arm64 and darwin/amd64.
- `go test ./...` and `go test -race ./...`: pass. 232 top-level tests pass (54 new). 6 are skipped, all opt-in live tests: the 5 from earlier phases plus `TestLiveWhatsAppTemplate`.
- "Done when", unit: `TestNormalizePhone` covers:
  - `+880…`: plain; with spaces, hyphens, dots and brackets; fullwidth +.
  - `00880…`: plain and spaced.
  - `017…`: with default codes `880`, `+880` and ` 880 `, and without one (error).
  - A `+` number is never changed by a default code.
  - Bengali and Devanagari digits, a copied direction mark, `(0)` after the country code, UK/US/Niue numbers.
  - Refusals: bare digits, letters, a second +, a country code starting with 0, too short, too long, bad default codes.
  - `TestLeadingZeroWithoutCountryCodeSaysSo` checks the exact message. `TestDigitValueCoversEveryScript` checks every Unicode Nd digit.
- Other coverage:
  - Cloud API: request shape; variables cleaned of line breaks, tabs and space runs; `hello_world` without variables; error-code mapping for 12 cases.
  - Retries: 130429, a bare 429 with Retry-After, and 131056 (waits of 2 s, 7 s, 8 s). It gives up after 4 attempts. A 500/502 after acceptance, a dropped connection, or a lost answer is never retried, and says "may or may not have been sent". A refused connection says "Nothing was sent".
  - Token redaction (registered value and `EAA…` shape), no redirects followed, cancel during backoff returns in under 2 s.
  - SMTP: STARTTLS with PLAIN; implicit TLS with LOGIN; one connection for several recipients, each seeing only their own address; Bengali/Hindi subject and body round-trip; dot-stuffing. A wrong password gives `smtp_auth` with a single sign-in attempt per batch; 530 gives `smtp_auth`. A rejected recipient doesn't stop the others. Plaintext is refused to a non-loopback host and allowed to loopback. An untrusted certificate is refused. Header injection through the subject or address is impossible. Unreachable server; cancel.
  - Drive invite: one notification per address, including a non-Google address. 429 and 403 rate limits are retried; a 503 after the work is not (no second email). 401 gives `google_reauth`.
  - Orchestrator: default modes (click-to-chat plus invite), the native macOS link, an opener failure that puts the link in the message, cloud_api plus SMTP end to end against both fakes, failures keeping their codes without stopping others, invite errors keeping `google_reauth`, private mode sending no invites, senders not set up, cancel, and invites through the real `google.Drive` against the fake Google.
  - CLI: `test whatsapp` (cloud_api JSON and human output, 5 error cases with exit codes and GUI codes, bad numbers, click-to-chat with wa.me and whatsapp:// links, opener failure), `test email` (JSON and human, 5 error cases), usage errors, help. No token or password appears in any output.
- Mutation checks: 24 mutants, all caught. They covered: keeping the trunk 0; accepting bare digits; keeping 00; `to` without +; retrying 5xx; retrying network errors; no token redaction (caught only after adding `TestCloudAPIRedactsTheStoredToken`); dropping rate-limit retries; dropping a template code; + for spaces in links; two-pass render; variables for hello_world; raw variables; no STARTTLS requirement; skipping STARTTLS; a raw subject; an 8-bit body; invites in private mode; the Drive step sharing in invite mode; retrying invites; invites without notification; one sign-in per mail; no `smtp_auth` code; `test email` ignoring the mode.
- Smoke test of the built binary with a scratch `XDG_CONFIG_HOME`:
  - `test whatsapp 01712345678 --json` without a default code: `phone_invalid`, exit 2.
  - `test email` in drive_invite mode: exit 2.
  - cloud_api against a closed port: exit 1, "Nothing was sent".
  - An http base URL to a non-loopback host: exit 2, naming the variable.
  - Nothing was opened, sent or stored in the keyring.
- Not run (owner checks): `TestLiveWhatsAppTemplate` and `scriptcast test whatsapp` against Meta's test number; `scriptcast test email` against a real SMTP server; click-to-chat opening WhatsApp Web (Arch) and the WhatsApp app (Mac); a Drive invite email arriving.

**Verify rows (Meta)**
- Confirmed in Meta's docs (Dec 8, 2026):
  - Endpoint, Bearer auth and request body.
  - `to` takes + and the country code (without +, Meta prepends the business number's code).
  - Success body (accepted is not delivered), error body (`code`, `error_data.details`, `fbtrace_id`; `error_subcode` deprecated) and the error-code meanings and retry advice used above.
  - The send-messages examples now use `v27.0`; the default stays `v26.0`, a setting.
- Still **verify live**: 131030 (test-number allow list) and `hello_world` being `en_US` with no variables. Both are from memory and not on the fetched pages.

**Assumptions**
- Phone normalising:
  - `+`, then `00`, then a leading `0` with `default_country_code`. The trunk 0 is dropped, which is right for Bangladesh, India, the UK and most countries, but not Italy, where the 0 stays in international form.
  - A number with none of these is refused rather than guessed. 7 to 15 digits after the +. No per-country table.
  - Separators are ignored: spaces, any dash, `.`, `/`, brackets, `(0)`, direction marks. Digits in any script count.
  - Repeats are dropped by E.164; emails by case-insensitive address. `ParseRecipients` lists every invalid one; its code is `phone_invalid` if a number is among them.
- Email addresses: `Name <a@b>` is accepted and reduced to the address. IP-literal domains and line breaks are refused. There is no `email_invalid` code (no schema change), so a bad address has no GUI code.
- Delivery results:
  - `Delivery{channel, to, status, detail}` is exactly the contract's `deliveries` item. `Code` is not serialised; Phase 6 should emit an `error` event (`step: deliver`, the code) for each failed delivery.
  - `detail` is the `wamid` for Cloud API sends, "Drive share invite" or "SMTP" for email, and a press-Send hint for opened chats.
  - A failed click-to-chat open puts the link in `detail` so the user can open it by hand.
- Email:
  - `drive_invite` (default): the Drive step must not share with emails; Phase 6 passes `DriveStepEmails(email_mode, emails)` to `PublishRequest.Emails`. The delivery step's invite adds each viewer with Google's notification, with the rendered `message_template` as `emailMessage`. This also reaches addresses with no Google account.
  - `smtp`: the Drive step shares (no notification), then SMTP sends one email per recipient over one connection.
  - Subject: `Voiceover ready: <title>`. Body: the rendered `message_template`.
  - `smtp_from` may be `Name <addr>`; empty means `smtp_user`. Port 465 means implicit TLS; any other port needs STARTTLS unless the host is loopback.
- WhatsApp:
  - Cloud API sends always use a template; `title` and `link` are `{{1}}` and `{{2}}`, with whitespace runs collapsed.
  - The macOS app check looks in `/Applications` and `~/Applications`. Linux always uses wa.me.
  - Link text is percent-encoded with `%20` for spaces.
- `test` commands use the configured mode:
  - `test whatsapp` in click_to_chat opens WhatsApp with the rendered message (title "Scriptcast test", link `https://drive.google.com/drive/my-drive`); in cloud_api it sends the template.
  - `test email` needs `email_mode=smtp`; in drive_invite mode it exits 2 and says why.
  - Exit codes: 0 sent or opened. 1 send failed, with an error event carrying `whatsapp_auth`, `whatsapp_template`, `phone_invalid`, `smtp_auth` or no code. 2 for usage, config or missing setup: a bad number (`phone_invalid`), no token or phone number ID (`whatsapp_auth`), no SMTP host, From or password (`smtp_auth`), a bad base URL.
- Missing settings map to `whatsapp_auth` and `smtp_auth` (not only bad credentials), because those buttons open the right Settings tab.
- Retries:
  - Cloud API: only the codes Meta says to retry, plus a bare 429; 3 retries with waits of 2, 4 and 8 s or Retry-After (capped at 60 s).
  - Drive invite: only rate limits.
  - SMTP: none. One 2-minute deadline per session, and cancel closes the connection.
- Not done: the Cloud API's URL-button template variant from the WhatsApp section; webhooks (so "sent" means accepted by Meta).

**PLAN.md edits**
- Core CLI contract: the `test` row now reads `test whatsapp NUMBER [--json]` · `test email ADDRESS [--json]`, "through the configured mode" (approved this session).
- API facts:
  - New Meta row for the endpoint, body and success shape (confirmed; notes v27.0 in the examples).
  - New Meta row for the error body, code mapping and retry list (confirmed).
  - New Meta row for 131030 and `hello_world`/`en_US` (**verify live**).
- Sources: Meta error codes and template fundamentals links.

## 2026-12-08 · Phase 6: pipeline · done

Built in the same session as Phase 5, after the owner made the end-of-phase handoff optional in CLAUDE.md and asked for every remaining phase. The owner approved additive CLI and event details listed here, local commits per phase, pushing the Development branch for CI, and a draft release.

**Files changed**
- New `internal/pipeline/`:
  - `pipeline.go`: `Runner.Run(ctx, files)` runs parse, voiceover, Drive and deliver for each file, emitting step, log, warning, error and result events. Also `Result`, `Estimate`, `SafeFileName`, `LocalMP3Path`, `ReadScript`, `PrintResult`.
  - `preview.go`: `PreviewFile` for `scriptcast parse`.
  - `pipeline_test.go`.
- New `cmd/scriptcast/run.go`: the `run` and `parse` commands, the Google connector (checks client and token offline, then refreshes once before the first voiceover) and the delivery senders.
- New `cmd/scriptcast/run_test.go`: end-to-end tests against all four fakes, and the SIGTERM test (re-runs the test binary as the real `scriptcast` through `TestMain`).
- `internal/deliver/deliver.go`: `StatusSkipped` and `Deliverer.NoOpen` for `run --no-open`.
- `cmd/scriptcast/app.go`: `run` and `parse` wired in; `notBuilt` removed. `cli_test.go`: the not-built test removed.
- New `examples/Sample Episode.txt`: every header key filled. The WhatsApp number is `+12025550143`, from the 555-01xx range set aside for fiction, so running the sample in Cloud API mode never messages a real person (Phase 2's concern).

**Tests run**
- `gofmt -l .`: clean. `go vet ./...`: clean for linux/amd64 and darwin/arm64.
- `go test ./...` and `go test -race ./...`: pass. 249 top-level tests pass (17 new). The 6 opt-in live tests are skipped.
- "Done when":
  - `TestRunEndToEnd` runs the CLI against fake ElevenLabs, Google, WhatsApp and SMTP and checks:
    - Every step event in order, and the estimate line.
    - Voice resolved by name; no `language_code` sent to multilingual v2.
    - The local MP3 is valid and identical to the uploaded one.
    - One Drive folder holding the MP3 and the exact script bytes.
    - Link sharing for WhatsApp; a Drive invite (not a silent share) for the email.
    - A WhatsApp template with the title and link.
    - Deliveries reported; no secret in any output.
  - `TestRunSIGTERMDuringTTS` runs the real binary with a fake TTS that never answers and sends SIGTERM mid-request. The process exits 1 in about 1 ms with `{"type":"error","job":0,"step":"tts","message":"Cancelled"}` then `done ok:false`.
- Other coverage:
  - Two runs of the same title give one folder and 2 revisions per file.
  - A batch with an unknown voice and a missing file: the others finish, failed scripts spend no credits, later steps are marked skipped, exit 1.
  - A revoked Google token is caught at parse, before any TTS call.
  - No ElevenLabs key or no Google token: exit 2 with `eleven_auth` / `google_not_connected`.
  - A missing WhatsApp token fails only the script with WhatsApp recipients.
  - `--voice`, `--model`, `--whatsapp` and `--email` override the header; click-to-chat opens; SMTP mode shares in the Drive step with no invite.
  - `--no-open` and an empty `--email=`.
  - A delivery failure: exit 1, a deliver error with its code, and the result still carries the folder.
  - Dry run with and without a key; human output; usage errors; `parse` for several files (JSON and human).
  - `SafeFileName` (slashes, `..`, control characters, Bengali, the 200-byte cap); the local path never leaves the script's folder; estimate formatting; the sample parses with no warnings; atomic MP3 write.
- Smoke test of the built binary (scratch config): `parse "examples/Sample Episode.txt"` and `run --dry-run` on a copy work with no key and no network.

**Assumptions** (additive contract details, as approved)
- `run`:
  - Flags may come after files.
  - `--whatsapp` and `--email` take comma lists, may repeat, and replace the header lists for every script when given, even when empty.
  - `--dry-run` parses, checks recipients, resolves voice and model and shows the estimate; tts, drive and deliver are `skipped` with "dry run". Nothing is spent, written, uploaded or sent. Without a key it warns and skips the voice and credits checks.
  - `--no-open` reports click-to-chat recipients as status `skipped` (new value), with the wa.me link in `detail`.
- Precedence: voice is `--voice`, then the header, then the `eleven_voice` setting (a fallback for headless use); none is a `voice_not_found` error. Model is `--model`, then the header, then `eleven_model`.
- Everything that could stop a script happens in the parse step, before credits are spent: file read, header, recipients, delivery setup for the channels that script uses, model check against `/v1/models`, voice resolution, credits, and a Google token check that may refresh. So a voice typo or an expired Google connection fails at parse with its code. The plan put voice resolution in step 2; it moved earlier so dry runs can check it.
- Upfront (exit 2, before any script):
  - No ElevenLabs key (`eleven_auth`).
  - No Google OAuth client or no stored token (`google_not_connected`).
  - A bad base URL in the environment.
  - Missing WhatsApp or SMTP setup is not upfront; it fails only the scripts that need it.
- Events per script (`job` = position in the file list):
  - Steps go `running` then `done`, `failed` or `skipped`.
  - tts progress is "Request n of N" at (n−1)/N. drive progress is "Uploading <name>" by bytes over both files.
  - A failed step emits `{"type":"error","job","step","code","message"}`, and each later step is `skipped`. A failed delivery emits one error per recipient (`step: deliver`, its code).
  - Cancel gives the message "Cancelled" and no code.
- `result` events:
  - One per script that got past parse, emitted last for that script.
  - Data adds `file`, `ok`, `dry_run`, `voice`, `voice_id`, `model`, `requests`, `credits_left`, `character_cost`, `folder_id`, `folder_created` and `sharing` to the contract's `title`, `folder_url`, `mp3_path`, `characters` and `deliveries`.
  - `sharing` lists the Drive step's grants plus each email that got a Drive invite, so the GUI can show what was shared (security checklist).
  - Scripts that fail at parse get no result.
- `parse` accepts several files (one `result` per file with its `job`; an `error` with `step: parse` for a bad one). Exit is 1 when any fails. Preview data: `file`, `title`, `has_header`, `voice`, `model`, `language`, `effective_model`, `effective_voice`, `whatsapp` and `email` (as written, for prefilling), `characters`, `requests` (offline, 5,000-character chunks), `mp3_path`, `warnings` (header warnings, invalid recipients, no voice).
- Exit codes: 0 when every script succeeded (an opened or skipped click-to-chat counts as success). 1 when any failed or the run was cancelled.
- Local files and uploads:
  - The local MP3 is `<SafeFileName(title)>.mp3` next to the script, written atomically, 0644, overwriting the previous run's. If it cannot be saved, a warning, and it is still uploaded.
  - Drive names are the raw title plus `.mp3` and `.txt`; the `.txt` is the original file's bytes.
  - `SafeFileName` turns `/`, `\` and `:` into `-` and control characters into spaces, collapses spaces, strips leading dots, caps at 200 bytes, and falls back to `voiceover`.
- Credits: a warning when the script has more characters than credits left (flash models cost less, so it is not an error). A log line when ElevenLabs' `character-cost` differs from the code-point count (the Phase 3 hand-off).
- Sharing failures after upload are warnings; deliveries still go out.
- Not done: the rerun cache (open decision, not in v1).

**PLAN.md edits**
- Core CLI contract: `parse FILE… [--json]`, one result per file.

## 2026-12-08 · Phase 7: macOS app · done (a full run from the GUI and Settings connecting Google on a Mac are the owner's)

**Files changed** (new unless noted)
- `macos/Sources/`, Swift 5 mode, no macros (`ObservableObject` + `@Published`), macOS 14 target, Command Line Tools only:
  - `Core.swift`: runs the core with `Process` + `Pipe`, reads `fileHandleForReading.bytes.lines`, decodes each event, writes secrets to stdin and closes it, and cancels with SIGTERM. Also the `Decodable` types for every result.
  - `AppState.swift`: state and actions for scripts, voices, models, credits, the run, errors, results and every Settings action.
  - `MainView.swift`, top to bottom:
    - Drop zone and Open… (several `.txt`); each row shows title, characters, voice and recipients.
    - Voice and Model pickers with "From file" first.
    - WhatsApp and Email fields, prefilled from the headers.
    - Estimate line; Check, Run and Cancel.
    - Four step rows with SF Symbols (`circle`, spinner, `checkmark.circle.fill`, `xmark.octagon.fill`, `minus.circle` for skipped).
    - Errors with the fix button per code (`google_reauth` → "Reconnect Google", `eleven_auth` → Accounts tab, …).
    - Results: folder link, Copy link, Open in browser, Show MP3 in Finder, what was shared, each delivery.
    - A collapsible log.
  - `SettingsView.swift`: Settings (⌘,) with Accounts, WhatsApp, Email and General tabs, including client JSON import and Full Drive access.
  - `ScriptcastApp.swift`.
  - `Snapshots.swift`: `--screenshots DIR` draws the windows offscreen with demo data. `--selftest FILE` runs the bundled core's offline commands and checks every answer decodes.
- `macos/Info.plist`; `assets/icon.svg`, `assets/AppIcon.icns`, `assets/icon-256.png`; `scripts/make-icons.py` renders them with Qt and writes the `.icns` without `iconutil`.
- `scripts/build-macos.sh`: `swiftc -parse-as-library -O -swift-version 5 -target <arch>-apple-macos14.0` for arm64 and x86_64, `lipo`; the Go core for both arches, `lipo`; bundle; ad-hoc `codesign`; `ZIP=1` adds `Scriptcast-macos.zip` (ditto) and `scriptcast-darwin-universal.tar.gz`. The Google client goes into a deleted generated Go file, never argv.
- `.github/workflows/release.yml`: CI for every push (completed in Phase 9). `.gitignore` gains the generated client file.

**Two bugs found by CI, both from macOS file systems being case-insensitive**
1. The plan's bundle had the GUI at `Contents/MacOS/Scriptcast` and the core at `Contents/MacOS/scriptcast`: the same file on APFS, so the core replaced the GUI. The core now lives in `Contents/Helpers/scriptcast` (the app, `install.sh` and PLAN.md updated).
2. The build's temp folder had `Scriptcast-arm64` (Swift) and `scriptcast-arm64` (Go): the same file again. They are now named `gui-*` and `core-*`, and the build fails if the GUI and core are identical.
- The first CI run looked green only because its launch check matched the wrong binary. The self-test caught it.

**Tests run** (GitHub `macos-15` arm64 runner, Xcode 16 toolchain)
- `go vet` and `go test ./...` on darwin pass.
- `scripts/build-macos.sh` builds a universal (`x86_64 arm64`) GUI and core and passes `codesign --verify --deep --strict`. No Swift warnings after the lock fix.
- `Scriptcast --selftest "examples/Sample Episode.txt"`: status, config, parse, dry run (results and step events) and the `eleven_auth` error all decode.
- The app launches and keeps running for 10 s.
- `--screenshots`: the main window (empty and after a run) and the four Settings tabs, printed base64 in the log and checked here. `screencapture` is not allowed on the runner, hence the in-app snapshots.
- Not run (owner, on a Mac): a full run from the GUI with real accounts, Settings connecting Google, drag and drop, opening WhatsApp, and Show in Finder.

**Assumptions**
- Bundle ID `io.github.shtmthw.scriptcast`.
- The last connected Google account is kept in UserDefaults for "Connected as …"; no secret.
- The core is also looked for in `~/.local/bin`, `/opt/homebrew/bin` and `/usr/local/bin`, for development runs outside a bundle.

## 2026-12-08 · Phase 8: Arch app · done (makepkg -si, Breeze and KWallet on your desktop are the owner's)

**Files changed** (new unless noted)
- `linux/scriptcast_gui.py`: the PySide6 app (one module).
  - The core runs through `QProcess`; stdout is buffered into lines, so the UI never blocks. Secrets are written to stdin, then the channel is closed.
  - Main window, top to bottom:
    - Scripts list with drag and drop, Open…, Remove, Clear.
    - Voice and Model pickers ("From file" first).
    - WhatsApp and Email fields, prefilled from the headers.
    - Estimate line; Check (dry run), Run and Cancel (SIGTERM).
    - Four step rows with progress.
    - Errors with a fix button per code.
    - Results: folder link, Copy link, Open in browser, Show MP3 in folder, what was shared, each delivery.
    - A collapsible log.
  - Settings dialog with Accounts, WhatsApp, Email and General tabs. It shows only whether a secret is stored and has Save/Remove buttons. Cloud API and SMTP fields are enabled only in their mode.
  - A banner shows the plaintext-fallback warning with the KWallet hint.
  - Core lookup: `$SCRIPTCAST_CORE`, then next to the GUI, then `../../bin` (covers `/usr/share/scriptcast` → `/usr/bin` and `~/.local/share/scriptcast` → `~/.local/bin`), then `..`, then PATH.
  - `--screenshots DIR` renders the main window (empty and after a run) and each Settings tab with demo data.
- `linux/scriptcast-gui` (launcher), `linux/scriptcast.desktop` (passes `desktop-file-validate`).
- `linux/test_gui.py`: 9 tests against a fake core that records argv, stdin and environment, plus 1 against the real core (`SCRIPTCAST_REAL_CORE`).
- `scripts/build-linux.sh`: `dist/scriptcast-linux-{amd64,arm64}.tar.gz` with a `bin/` + `share/` tree. The optional Google client goes into a generated Go file that is deleted afterwards, never into argv.
- `packaging/arch/PKGBUILD`: from the tagged source tarball, following the Arch Go guidelines (PIE, `-trimpath`, `-mod=readonly`, `-modcacherw`, external linking, CGO flags exported). `check()` runs `go test ./...`. Installs the core, launcher, GUI, `.desktop`, icon, README and the sample.
- `README.md`: install, first run, script format, CLI, building (Phase 9 content, needed by the PKGBUILD).
- `internal/pipeline/pipeline_test.go` (changed): the sample is found by a relative path, because `-trimpath` removes source paths and the makepkg `check()` failed on it.

**Tests run**
- `python3 -m unittest linux/test_gui.py` (offscreen): 10 pass locally (PySide6 6.12.0, Python 3.14) and in CI (Ubuntu, PySide6-Essentials 6.12.1):
  - The fake core checks refresh, the banner, parse and prefill, which recipient flags a run passes, step/error/result rendering with the "Reconnect Google" button, cancel in under 2.5 s, secrets only on stdin (never argv, never `SCRIPTCAST_SECRET_*` in the child's environment), config saving and screenshots.
  - The real core checks status, config, parse of the sample and a dry run.
- Screenshots: Fusion (CI) and Breeze (here, `QT_STYLE_OVERRIDE=Breeze`). Main window and all four tabs look right with Plasma's icons. CI prints them base64 in the log (no artifact action allowed).
- `makepkg -f` on this Arch machine, from a `git archive` tarball named as the PKGBUILD expects: builds, `check()` passes and the package has the expected files. The core is a PIE. Dependencies: python, pyside6, libsecret, xdg-utils. From the extracted package, the GUI finds `/usr/bin/scriptcast` and the launcher works.
- Not run (owner): `makepkg -si` (needs sudo), the app on the Plasma desktop, and secrets landing in KWallet.

**Assumptions**
- GUI-only state (the last connected Google account, for "Connected as …") goes in `$XDG_STATE_HOME/scriptcast/gui.json`; no secrets.
- The PKGBUILD has `license=('LicenseRef-unknown')` and `sha256sums=('SKIP')`, because the repository has no LICENSE. **Owner:** choose a license. Run `updpkgsums` before publishing to the AUR. The Google client is not baked into the package (users import `client_secret.json`).
- "Check" is the GUI's name for `run --dry-run`.

## 2026-12-08 · Phase 9: installer, releases, docs · done (the public v0.1.0 tag and the one-liner on a fresh Mac and on Arch are the owner's)

**Files changed** (new unless noted)
- `install.sh`: everything inside `main()`, bash 3.2 safe, `set -euo pipefail`.
  - Detects the OS and arch with `uname`.
  - Release path: downloads the asset and `SHA256SUMS`, checks with `shasum -a 256` or `sha256sum`, and aborts on a mismatch.
  - macOS: `ditto -x -k`; `/Applications`, else `~/Applications`; quits a running copy, removes any quarantine flag, links `~/.local/bin/scriptcast` and opens the app.
  - Arch: `sudo pacman -S --needed --noconfirm` (stdin from `/dev/null`), and only for missing packages (`pacman -T`). Installs under `~/.local` with the `.desktop` `Exec` rewritten to an absolute path, then probes the Secret Service and shows the KWallet hint.
  - Without a release, or with `SCRIPTCAST_FROM_SOURCE=1`: builds from the codeload tarball.
    - macOS: asks for the Command Line Tools if missing; downloads Go 1.24.13 into a temp folder if needed, checking its SHA-256 from go.dev's JSON list.
    - Arch: `go` from pacman.
  - Other Linux distros: warns and tries the generic path.
  - `--uninstall` keeps settings and keys and says where they are.
  - Settings: `SCRIPTCAST_REPO`, `SCRIPTCAST_REF`, `SCRIPTCAST_FROM_SOURCE`; for tests, `SCRIPTCAST_RELEASE_URL`, `SCRIPTCAST_PREFIX`, `SCRIPTCAST_APP_DIR`, `SCRIPTCAST_NO_OPEN`.
- `.github/workflows/release.yml` (only `actions/checkout`, `actions/setup-go` and `gh`):
  - Jobs on every push: Go vet, gofmt, `go test -race` with `SCRIPTCAST_REQUIRE_FFMPEG=1`, Linux build; Linux GUI tests, screenshots, tarballs and the installer; macOS build, self-test, launch, the installer under `/bin/bash` 3.2, and screenshots.
  - Release jobs:
    1. Create a draft.
    2. Build and upload the macOS assets (with the Google client from repository secrets) and the Linux assets.
    3. Write `SHA256SUMS`.
    4. Publish, for `v*` tags only.
  - A manual run with `draft_release`, or a push whose message contains `[draft release]`, stops at the draft. `workflow_dispatch` works only once the file is on the default branch, and only Development may be pushed.
- `docs/SETUP.md`: Google Cloud OAuth client (Desktop app, Drive API, `drive.file`, publish to avoid 7-day expiry, repository secrets or import), restricted ElevenLabs key, Meta Cloud API (test number, System User token, the `voiceover_ready` template, the `hello_world` check), SMTP app passwords, KWallet, releases and the live-test commands.
- `README.md` (written in Phase 8): install, first run, script format, CLI, building.
- `docs/PLAN.md`: installer settings, release assets, CI checks, repo layout.

**Tests run**
- Here (Arch, bash 5):
  - Release path against a local server into a scratch prefix: installs, the core runs, the `.desktop` `Exec` is absolute, KWallet is detected.
  - A tampered `SHA256SUMS` aborts with nothing installed.
  - `--uninstall` removes exactly the installed files.
  - `SCRIPTCAST_FROM_SOURCE=1 SCRIPTCAST_REF=Development` downloads, builds and installs.
- CI, Ubuntu: the release path and uninstall pass.
- CI, macOS `/bin/bash` 3.2.57: the release path (download, checksum, install into a temp Applications folder, link, `--selftest` of the installed app) and uninstall pass.
- Draft release, triggered by a Development push with `[draft release]` (CI run on `f6dfe2a`): every job green. Draft `v0.1.0` (not published, no tag pushed) holds the expected files and sizes:
  - `Scriptcast-macos.zip` (6.8 MB)
  - `scriptcast-darwin-universal.tar.gz` (6.2 MB)
  - `scriptcast-linux-amd64.tar.gz` (3.1 MB)
  - `scriptcast-linux-arm64.tar.gz` (2.9 MB)
  - `SHA256SUMS`
- Downloaded here, `sha256sum -c SHA256SUMS` passes for all four. The installer installs the amd64 build from them (served locally, since drafts need a login), and `scriptcast v0.1.0` runs a dry run.
- It reports `google_client: none` because the repository secrets `SCRIPTCAST_GOOGLE_CLIENT_ID/SECRET` are not set yet (owner).
- Two release-path bugs found and fixed:
  1. The installer treated any failed `SHA256SUMS` download as "no release" and built from source (CI's test server was not ready yet). Now only HTTP 404 falls back; anything else stops with a clear message.
  2. `mkdir assets` in the checksum job clashed with the repository's `assets/` folder.
- Not run (owner): tagging `v0.1.0` (a public release), and the one-liner from `main` on a fresh macOS user account and on Arch. The one-liner URL points at `main`, which does not have these files until Development is merged.

**Assumptions**
- The four release assets are `Scriptcast-macos.zip`, `scriptcast-darwin-universal.tar.gz` (the core alone, for headless Macs), `scriptcast-linux-amd64.tar.gz` and `scriptcast-linux-arm64.tar.gz`, plus `SHA256SUMS`.
- `releases/latest/download` ignores drafts, so the installer builds from source until a release is published.
- Source builds are versioned `source-<ref>`.

## 2026-12-08 · Phase 10: hardening · done (the real agency run is the owner's)

**Files changed**
- New fuzz targets: `internal/script/fuzz_test.go` (`FuzzParse`), `internal/eleven/fuzz_test.go` (`FuzzSplit`), `internal/deliver/fuzz_test.go` (`FuzzNormalizePhone`, `FuzzChatLink`), `internal/mp3/fuzz_test.go` (`FuzzParse`). The two failing inputs found are kept in `internal/script/testdata/fuzz/FuzzParse/` as seeds.
- `internal/script/script.go`: fixes for both findings, below.
- `internal/script/script_test.go`: `TestTitleFromABadFileName`, `TestInvisibleEdgesAreTrimmed`.
- `cmd/scriptcast/run_test.go`: `TestRunTenMinuteHindiScript`.
- `macos/Sources/AppState.swift`: `--` before file paths in `parse`.
- `docs/PLAN.md`: security checklist ticked, with evidence.

**Fuzzing**
- Each target ran 60 s, and `FuzzParse` another 2 minutes after the fixes:
  - `FuzzSplit`: about 1M executions, passes (no lost, reordered, oversized or padded chunk).
  - `FuzzNormalizePhone`: 4M, passes (everything accepted is E.164).
  - `FuzzChatLink`: 4.3M, passes.
  - mp3 `FuzzParse`: 11.6M, passes (no panic; whatever parses also joins).
  - script `FuzzParse`: 37M after the fixes, passes.
- Two parser findings, both fixed:
  1. A Linux file name that is not UTF-8 (`"\x81"`) became the title, and so the Drive folder name and JSON text. Now an error asks for a `title:` line. File names with control characters are refused the same way.
  2. A file of a space and a byte order mark was accepted with the BOM as the whole script, an invisible text that would still be sent to ElevenLabs. Whitespace and invisible format characters (Unicode Cf: BOM, zero-width space and joiners) are now trimmed from both ends of the text, the title and header values. Zero-width joiners inside the text stay, because Bengali and Devanagari need them.

**Security checklist** (walked item by item; PLAN.md has the ticks)
- Every HTTP client has timeouts and TLS 1.2 minimum, and none sets `InsecureSkipVerify` (the three clients in eleven, google and deliver; checked by grep). SMTP requires STARTTLS or port 465 except to loopback, and checks certificates (`TestSMTPChecksTheCertificate`).
- Only two places start processes: the keychain helpers and the URL opener. Both drop `SCRIPTCAST_SECRET_*` from the environment.
  - The GUIs pass secrets on stdin only; `test_secrets_go_on_stdin_only` checks argv, stdin and environment.
  - The build scripts put the Google client into a deleted generated file, not argv.
  - `git grep` finds no Google, Meta or ElevenLabs secret-shaped strings outside test fakes.
- `sudo` appears once in `install.sh`, for pacman. A tampered `SHA256SUMS` installs nothing (tested here and in CI).
- One more argument-injection guard: the macOS app now puts `--` before file paths in `parse` (the Linux app already did).

**The 10-minute Hindi script**
- `TestRunTenMinuteHindiScript`, against the fakes: about 10,100 characters of Hindi go through the CLI.
  - On `eleven_v3`: 3 requests of at most 5,000 characters, split at paragraph breaks; `language_code` `hi` on each; no stitching.
  - On multilingual v2: stitched from the second request on, no `language_code`.
  - The joined MP3 is valid and saved as `दस मिनट का एपिसोड.mp3` next to the script.
- The real agency run (live ElevenLabs, Drive and WhatsApp with a real 10-minute script) is the owner's: see the handoff.

**Tests run**
- `gofmt -l .` clean; `go vet ./...` clean for linux/amd64 and darwin/arm64.
- `go test -race ./...` passes.
- `linux/test_gui.py`: 10 pass, with the real core.

## 2026-12-08 · Phase 11: client folders, core · done (the CI macOS self-test and the live Drive check are the owner's)

On branch `client-folders`, made from `Development`. Not committed or pushed. The CLI and event changes are the ones PLAN.md "Client folders" lists as approved.

**Files changed**
- New `internal/google/clients.go`:
  - `NormalizeClientName` and `ClientNameError` (rule 2), `SameClient` (rule 3 matching; the comment notes there is no NFC).
  - `ListClientFolders`: every tagged folder under the parent, read page by page (`searchAll`: `pageSize` 100, `nextPageToken` in `fields`, stops on a repeated token or after 100 pages).
  - `EnsureClientFolder`: oldest match plus a warning; a log line when the case differs; otherwise creates the folder with `properties: {scriptcast_kind: client}`, checking again after a create whose result is unknown, as `EnsureFolder` does.
  - `createFolder` takes properties; `CreateFolder` now calls it.
- `internal/google/drive.go`: `File.Properties` (and `properties` in `fileFields`), `Drive.Warn` (falls back to `Log`).
- `internal/google/publish.go`: `PublishRequest.Client` and `ClientFolder` (a folder already found is not looked up again); `PublishResult.ClientFolderID`, `ClientName` and `Warnings`. Order: client folder, title folder, uploads, sharing on the title folder only. Rule 8's warning comes back in `Warnings`.
- `internal/google/googletest/`:
  - `Item.Properties`, stored on create and returned in listings; `IsClientFolder`.
  - `properties has { key='…' and value='…' }` in the query parser.
  - files.list pages with `pageToken`; `nextPageToken` comes back only when `fields` asks for it.
  - `MaxPageSize` returns short pages, the way Drive may. `RepeatPageToken` simulates a broken server.
  - A violation when `permissions.create` (share or invite) targets a client folder, and when a property breaks Drive's 124-byte limit.
- `internal/eleven/eleventest/eleventest.go`: `Requests()` counts every request, so a test can show nothing was called.
- `internal/events/events.go`: `CodeClientInvalid` (`client_invalid`).
- `internal/pipeline/pipeline.go`:
  - `Options.Client`.
  - `Drive` interface gains `EnsureClientFolder`.
  - The client folder is looked up once per run right after `connectDrive` in the parse step, then cached; a failure fails every job at parse with Google's code, `drive_error` when none. A cancelled lookup is retried.
  - The duplicate-title guard (rule 7). The old-folder warning becomes a job warning.
  - `Result.Client` and `ClientFolderID`, and a human `Drive:     <client> / <title>` line.
- `cmd/scriptcast/run.go`:
  - `--client` is required.
  - Checked right after the arguments and before the secrets store, the key or any network call, in a dry run too.
  - Missing, empty, refused, or `--client` with no value gives `client_invalid`, job-less, exit 2.
  - `googleConnector` now returns `*google.Drive` and sets `Warn`.
- New `cmd/scriptcast/clients.go`: `scriptcast clients [--json]`, registered in `app.go` with its help line.
- Tests: new `internal/google/clients_test.go` (14), `cmd/scriptcast/clients_test.go` (10), 2 new in `publish_test.go`. Existing run tests now pass `--client` and look for title folders inside the client folder. `live_test.go`: `TestLiveTwoRunsSameTitle` now publishes under a client (typed in another case on the second run) and checks the tagged listing.
- Test hooks: `macos/Sources/Snapshots.swift` (SelfTest's dry run passes `--client "Self Test"`), `linux/scriptcast_gui.py` (`self.client`, passed as `--client=…` before `--` when set), `linux/test_gui.py` (sets it; expected argument lists include it).
- `docs/PLAN.md`, `README.md`: see below.

**Tests run**
- `gofmt -l .`: empty. `go vet ./...`: clean for linux/amd64 and darwin/arm64.
- `go test -race -count=1 ./...`: pass. 283 top-level tests pass (26 new); the 6 opt-in live tests are skipped.
- "Done when":
  - Name rules: `TestNormalizeClientName` (27 cases: spaces, tabs, no-break and ideographic spaces, case kept, Bengali, empty, only spaces or tabs, newline, CR, NUL, bell, ESC, DEL, U+0085 inside and at the edge, U+2028, U+2029, a C1 control, invalid UTF-8, exactly 100 code points (including 99 Bengali letters, 298 bytes), 100 after collapsing, 101). `TestSameClient`.
  - Drive:
    - `TestEnsureClientFolderExactMatch`.
    - `…CaseDiffers`: reused, a log line, no create.
    - `…CreatesWithTheProperty`.
    - `…IgnoresUntaggedFolders`, for drive.file and full access: an old title folder, a hand-made one, another tag value, a trashed one and a nested one are all ignored.
    - `…TwoMatchesUsesTheOldest`: a warning.
    - `TestListClientFoldersPaginates`: 25 clients in pages of 10, `pageSize=100` on each request, the newest client found on page 3; and 150 clients in two pages.
    - Also: under a parent, no duplicate after a lost create answer, bad names make no request, the fake's sharing violation, the query parser.
  - End to end:
    - `TestRunClientFoldersEndToEnd`: `--client "Acme Media"` with T1 and T2 produces `Root/Acme Media/{T1,T2}/{.mp3,.txt}`. Both links are the title folders. Every permission and both invites are on title folders. A second run with `"  acme   media "` reuses the folder (result `client` is "Acme Media", with the log line), and 3 folders are created in all.
    - `TestRunClientFolderUnderTheParentFolder`: the client folder sits under `drive_parent_folder`, even with a same-named client folder at the root.
  - CLI:
    - `TestRunClientInvalid`: 10 bad forms, each with and without `--dry-run`. All give exit 2, one job-less `client_invalid`, 0 ElevenLabs requests and 0 Google requests.
    - `TestClientsCommand`: only tagged, visible, untrashed folders directly under the parent, sorted ignoring case with the older of two same-named folders first, read over several pages. With `drive_parent_folder` set, only those under it. `"clients":[]` when there are none. Human output.
    - `TestClientsCommandGoogleErrors`: no client or no token gives `google_not_connected`, exit 2, no request. A revoked token gives `google_reauth`, exit 1.
  - Duplicate titles, `TestRunDuplicateTitles`: two "Ep 5" give job 1 failing at parse with the exact message, one TTS call, exit 1. A dry run with "Ep 5", "  EP 5 ", "Ep 6", "Ep 5" fails jobs 1 and 3. A later run of "Ep 5" updates the same folder.
  - Also:
    - `TestRunClientLookupFailureFailsEveryScriptAtParse`: one listing for two scripts, both fail with `drive_error`, no TTS; a revoked token gives `google_reauth` at parse.
    - `TestRunLooksUpTheClientFolderOnce`: 3 scripts, 1 lookup.
    - `TestRunWarnsAboutAnOlderTitleFolder`: the exact warning on job 0, the old folder untouched, no second warning.
    - `TestPublishIntoClientFolder`, `TestPublishWarnsAboutAnOlderTitleFolder`.
- Mutation checks: 18 mutants. 17 were caught:
  - no duplicate-title guard; no caching;
  - exact-case matching; sharing the client folder; no U+2028/U+2029 rule; no `nextPageToken` in `fields`; newest match instead of oldest;
  - no property on create; warning even for client folders; no sort in `clients`; no property filter in the query;
  - no whitespace collapsing; no missing-`--client` check; not passing the cached folder to Publish; dropping Publish warnings; no violation in the fake.
  
  One survived, and it changes nothing: removing the second, client-side check of the tag after the query already filtered on it.
- Linux GUI: `python3 -m unittest linux/test_gui.py` offscreen with `SCRIPTCAST_REAL_CORE` set to this build: 11 pass (the real-core dry run passes `--client=Self Test`).
- Smoke test of the built binary (scratch HOME, no keys): `run --dry-run --client "  acme   Media "` gives `"client":"acme Media"` and no `client_folder_id`. Without `--client`: `client_invalid`, exit 2. `clients` without Google: `google_not_connected`, exit 2. Help lists both.
- Not run here: the CI macOS self-test (Swift compiles only on macOS; the change is one argument), and `TestLiveTwoRunsSameTitle` against real Drive.

**Assumptions**
- Name rule detail (recorded under rule 2 in PLAN.md):
  - Text that is not UTF-8, or that holds any Cc control character other than tab (U+0085 included), U+2028 or U+2029, is refused.
  - Then Unicode white space (`unicode.IsSpace`, so tab and no-break spaces too) is collapsed to one space and trimmed.
  - The 100 limit counts code points after normalising.
  - Format characters such as a zero-width space are not touched, so "Acme" and "Acme" followed by U+200B are different clients.
- Matching normalises the white space of existing folder names too, so a folder renamed to "Acme  Media" in Drive still matches.
- Duplicate titles: a title is claimed as soon as its script parses, so a later duplicate fails even if the first script fails later. Titles are compared with `strings.EqualFold`. The message names the client folder's actual name once found, else the typed name. The error has no code (no GUI button helps).
- The client folder is created during the parse step of a real run, before any voiceover. A run that then fails at TTS can leave an empty client folder.
- Warnings: several matching client folders → a job-less warning (it is about the run). Rule 8's old-folder warning → a job warning. The old-folder check ignores tagged client folders, and a failed check is only logged.
- `clients` lists every tagged folder, including two that differ only in case (the older first). It does not merge them; the menu in Phase 12 can.
- `--client` given as a flag with no value (`run FILE --client`) is `client_invalid`, not a generic usage error.

**PLAN.md edits**
- New section "Client folders (Phases 11 and 12)", as given, plus an "Exact rule, as built in Phase 11" note under rule 2.
- "Goal and scope" step 3, and "The flow of each step": parse (duplicate titles, client folder lookup) and the Drive step (the layout, tag, matching, old-folder warning, sharing on the title folder only, output).
- "API facts": a row for custom properties and files.list paging, checked in Google's docs; whether files.create takes `properties` is **verify live** with `TestLiveTwoRunsSameTitle`.
- "Core CLI contract": `run --client NAME`, the `clients` row, `client`/`client_folder_id` in the result example and notes, `client_invalid` in the codes list, exit code 2 note.
- "Build phases": a line pointing at the new section.
- README: the Drive layout, same-title rules, `--client` in every `run` example, `scriptcast clients`.

## 2026-12-08 · Phase 12: Client field in both apps · done here (CI, which is the first time the Swift compiles, and the Mac checks with a real Drive are the owner's)

On branch `client-folders`. Not committed or pushed. No Go code changed; no CLI or event changes.

**Files changed**
- `linux/scriptcast_gui.py`:
  - The client name rules, mirroring the core: `check_client_name` (`google.NormalizeClientName`), `same_client` (`SameClient`), `client_suggestions` and `client_caption`.
  - `self.client` is now an editable `QComboBox` directly under Scripts. It has a `client_hint` caption, uses popup completion, and never adds typed names to the list.
  - `refresh_clients()` and `set_clients()`. `refresh(with_clients=True)` on launch lists the clients only when Google is connected. Connecting Google lists them, and so does each real run. Disconnecting empties the list.
  - Run and Check are enabled only with a valid client; otherwise their tooltip is "Type the client name". The field is disabled while running.
  - `--client=<normalised name>` goes right before `--`.
  - The result heading is "<client> / <title>".
  - Screenshots: client "Acme Media" with two suggestions. The window is 920 px tall (screenshots 940).
- `linux/test_gui.py`:
  - The fake core gains `clients`, `auth`, a Google-connected switch and `client` in run results.
  - 12 new tests: 5 for the name rules, 5 for the GUI, 2 with the real core.
  - `tearDown` cancels a leftover run, so a failing test can no longer hang on the "Cancel it and quit?" box.
- `macos/Sources/AppState.swift`:
  - `ClientName`, the same rules: `init` normalises or refuses, `same`, `key`, `identical`.
  - `client`, `clients` and `clientsLoaded`, plus `normalizedClient`, `clientSuggestions` and `clientCaption`.
  - `refreshClients()` runs on launch when Google is connected, after Connect Google succeeds, and after each real run. Disconnecting empties the list.
  - `run` needs a client and passes `--client=` before `--`.
- `macos/Sources/Core.swift`: `RunResult.client` and `clientFolderId`; `ClientFolder`, `ClientsData`.
- `macos/Sources/MainView.swift`:
  - A Client section under Scripts: a `TextField` with the prompt "Client name, e.g. Acme Media", a chevron `Menu` (disabled when empty) and the caption.
  - Run and Check are disabled without a client, with the help text "Type the client name".
  - The result heading is "<client> / <title>".
- `macos/Sources/Snapshots.swift`:
  - The demo state has client "Acme Media" and two suggestions. The main windows are drawn taller (1080 and 720).
  - SelfTest also checks:
    - The dry run's `client` is "Self Test".
    - `clients --json` without Google gives exit 2 and `google_not_connected`.
    - 9 names run through both `ClientName` and the core (`run --dry-run --client=…`) and must agree.
    - 5 checks of the matching rules.
- `README.md` (a paragraph on the Client field), `docs/PLAN.md` (below).

**Tests run**
- `python3 -m unittest linux/test_gui.py`, offscreen, with `SCRIPTCAST_REAL_CORE` set to a build of this tree: 23 pass (12 new).
  - Done when:
    - The fake core's `clients` answer fills the combo box. Two folders that differ only in case show once, the older kept. Typed text survives a refill, and filling picks nothing.
    - Run and Check are disabled for "", spaces, spaces plus tabs, and 101 characters, and `run()` then starts nothing.
    - The run arguments end `--client=Acme Media`, `--`, file, and "  Acme \t  Media " is sent normalised.
    - The real-core dry run passes with the field set, and its result is headed "Self Test / Agentic AI Ep 3 - Tool Calling".
  - Also:
    - Every caption state, including a failed listing: no caption about existence, a log line, no error box.
    - The refresh points: launch with and without Google, no listing on a settings refresh or a dry run, listing after a real run and after connecting, disconnect empties the list.
    - The field is disabled while running.
    - The client is not saved across launches.
    - `check_client_name` against the core's 27 Go cases plus 3 more (other Unicode spaces, a zero-width space, a lone newline).
    - The real core and the GUI agree on 13 names (`test_client_rules_match_the_core`), and `clients` without Google gives no error box.
- Mutation checks on the Linux GUI: 18 mutants, 17 caught. They covered the merge of same-named folders, every refresh point, the Run guard and button state, simple case folding, U+2028, tabs, the length unit, the caption, raw text in `--client`, the field while running, an auto-picked client, the heading and a failed listing. One survived: the guard that lets the newest listing win when two overlap (no test runs two at once).
- Linux screenshots (Breeze) checked by eye: the empty window shows the field, its placeholder and the layout caption; the result window shows "Acme Media", "Existing client folder." and the "Acme Media / …" heading.
- Go (unchanged): `gofmt -l .` empty; `go vet ./...` clean for linux/amd64 and darwin/arm64; `go test -race -count=1 ./...` passes.
- **Not run here:**
  - Swift: no compiler on this machine. The diff was reviewed by hand, and one whitespace error was found and fixed.
  - The CI macOS job (build, `--selftest`, screenshots).
  - The owner's five Mac checks with a real Drive.

**Assumptions**
- A name the rules refuse (a control character, over 100 characters) disables Run and Check like an empty one. The caption then shows the core's own message. The help text stays "Type the client name".
- The empty-field caption is the literal text "The link goes to Drive folder <client> / <title>.". When the list isn't available, there is no caption at all.
- Matching mirrors the core:
  - White space collapsed.
  - Simple case folding: per character, lower(upper(c)) when both are single characters, else lower(c), and dotless ı is kept apart, as Go does.
  - Strings are compared by code point: Swift's `==` would treat é and e + U+0301 as equal, and the core does not.
- "Existing client folder." means the typed name equals the folder's actual name exactly. Any other match says "Uses the existing folder "<name>"."
- Not in the spec:
  - Disconnecting Google empties the list.
  - Linux uses popup completion: Qt's default inline completion would silently turn "Acme" into "Acme Media".
  - A settings refresh does not list the clients again (only launch, Connect Google and real runs do).
- SelfTest assumes no Google connection, as it already assumes no ElevenLabs key; on a Mac with Google connected, the `clients` check fails.
- `linux/__pycache__/*.pyc` are tracked in git (since f85249f), and every test run rewrites them. They were restored, not committed. Suggest untracking them and adding `__pycache__/` to `.gitignore`.
- `bugs.txt` (untracked) was read but not acted on; it is outside this phase.

**PLAN.md edits**
- macOS app, "Main window, top to bottom", item 1: the Client field sits directly under Scripts (Phase 12).

**Next**
- Push `client-folders` and check every CI job (the macOS job compiles the Swift for the first time), the self-test lines and the Client field in both apps' screenshots.
- Then the five Mac checks in PLAN.md, and merge into `Development` (PLAN.md: only after Phase 12 passes; never tag from the branch).

## 2026-12-08 · Phase 12: CI on client-folders · done (the five Mac checks with a real Drive are the owner's)

The first CI runs that compiled Phases 11 and 12's Swift. Branch `client-folders`; nothing merged into `Development`, no tag.

**What CI showed**
- Phase 11, `937772b` (run 48026969840): "failure" only because its macOS job never got a runner. It was cancelled after 15 minutes with no runner, no steps and no log. The Go and Linux GUI jobs passed.
- Phase 12, `e483f13` (run 48030361443): the Swift compiled with no errors. Then `--selftest` ran for over 4 minutes with no output (it normally takes 2 s), and the run was cancelled. At cleanup only the app was still running, with no core.
- `6742cd7` and a rerun: the self-test passed in 3 s both times. So the hang was intermittent: 1 in 3 launches.
- `83def09` (run 48032812533): the self-test ran 30 times, with the unchanged `Core.swift`. Run 2 of 30 hung after 15 of its 22 checks. The last check printed was U+2028; the 100-character name's dry run was next.
  - Processes: only bash and the app. The core had exited and been reaped.
  - Thread sample: the main thread was idle in the AppKit event loop, and every worker thread was idle except one.
  - That one was a Swift worker thread blocked for the whole 3 s sample in `SelfTest.run` → `Core.run` → `-[NSConcreteTask waitUntilExit]` → `CFRunLoopRunSpecific` → `mach_msg`.

**Cause**
- `Core.run` ended with `p.waitUntilExit()` after several `await`s.
- `waitUntilExit()` sleeps in the current thread's run loop until the process's exit wakes it. After an `await`, a Swift task can resume on a different worker thread from the one that called `run()`. Then the wakeup did not reach the waiting thread, so it waited forever on a core that had already exited.
- Not worker-thread starvation: no thread was stuck in `readToEnd()` or a read.
- The bug predates Phase 12. Phase 12's self-test starts the core about 16 times instead of 6, which made the hang common.

**Fix** (`d9156d0`, `macos/Sources/Core.swift`)
- `Core.run` waits without holding any thread. The exit status comes from `terminationHandler`.
- Stdout and stderr are read from `readabilityHandler` callbacks, one `read(2)` per callback, which never blocks.
- So `waitUntilExit()`, `readToEnd()` in a detached task and `FileHandle.bytes` are gone (the last item under "Smaller issues" in bugs.txt).
- Stdout is split on `\n` only. `bytes.lines` also split at U+0085, which Go's JSON leaves unescaped, so such an event was dropped (bugs.txt item 2, the Swift half). The Linux app already split on `\n` only.
- The self-test itself is unchanged; it was not shrunk.

**Files changed** (committed and pushed to `client-folders`: `6742cd7`, `83def09`, `d9156d0`)
- `macos/Sources/Core.swift`: the fix. New private helpers `PipeReader`, `PipeBytes`, `Pending`.
- `macos/Sources/Snapshots.swift`: the self-test's output is line-buffered (`setvbuf`), so a killed run keeps its lines.
- New `scripts/ci-selftest.sh`: runs `--selftest` COUNT times. A run still going after 60 s prints its output, the processes and a `sample` of the app and of any core child, then fails. Any `FAIL` line or non-zero exit also fails.
- `.github/workflows/release.yml`: the self-test step runs the script 30 times, and the macOS job has `timeout-minutes: 30`.
- `docs/PLAN.md` (below) and this entry, committed with the merge.

**Tests run**
- CI run 48033723642 on `d9156d0`: every job green (Go vet and test, Linux GUI tests and screenshots, macOS app build). The release jobs are skipped, as on any push without `[draft release]`.
  - Self-test: 30 of 30 runs exit 0 with 22 `ok` and 0 `FAIL`, in 0.6 to 0.8 s each (2 to 3 s before the fix).
  - The installer step's `--selftest` of the installed app: 22 `ok`. The whole log has no `FAIL` line.
  - The 22 checks include the dry run's client "Self Test", `clients` without Google giving `google_not_connected` (exit 2), 9 client names where `ClientName` and the core agree, and 5 matching checks.
  - Launch, the installer under `/bin/bash` 3.2, and screenshots pass.
  - Linux GUI: 23 tests OK (fake core and real core).
- Screenshots, decoded from the CI log and checked by eye:
  - macOS, empty main window: the Client section under Scripts, the field with "Client name, e.g. Acme Media", a disabled chevron menu, the caption "The link goes to Drive folder <client> / <title>.", and Check and Run disabled.
  - macOS, after a run: "Acme Media", the chevron enabled, "Existing client folder.", and the heading "Acme Media / Agentic AI Ep 3 - Tool Calling".
  - Linux: the same field, caption and heading in both windows.
- Here: `go vet ./...` and `gofmt -l .` clean; `go test -count=1 ./...` passes (no Go code changed).
- Swift still compiles only on CI (no toolchain here).

**Assumptions**
- The 30 self-test runs stay in CI as the guard against this hang. They cost about 30 s per push. Lower the count in `release.yml` if that is too slow.
- `stdin` (a secret) is still written with `FileHandle.write` before the reads start. It is small (a 64 KiB cap), and the core reads it at once.

**PLAN.md edits**
- macOS "Build rules": the core is read with `readabilityHandler` and its exit comes from `terminationHandler`, never `waitUntilExit()`, `readToEnd()` or `bytes.lines` from a Swift task (it was `bytes.lines`), with the reason.
- CI: the self-test runs 30 times through `scripts/ci-selftest.sh`. Repo layout: `scripts/ci-selftest.sh`.

**Merge**
- At the owner's request, `client-folders` was fast-forwarded into `Development` and `main` after this entry (no merge commit). This happened before the five Mac checks, which PLAN.md lists as part of Phase 12's "Done when".

**Next (owner)**
- The five Mac checks in PLAN.md "Phase 12" with a real Drive, now on `Development`/`main`.
- bugs.txt items 3 and 4 and most of the smaller issues are untouched: they are outside Phases 11 and 12. Item 1 was fixed by Phase 11's duplicate-title guard.

## 2026-12-08 · After Phase 12: merge, MIT licence, a release on every merge into main · done, v0.1.0 published

Owner requests, not a PLAN.md phase: "merge and finalize, all branches", then an MIT licence and a CI/CD pipeline that releases the next build on every merge into `main`, installable or updatable with one command.

**Merge and finalize**
- `client-folders` (with `2006158`, the PROGRESS/PLAN commit) was fast-forwarded into `Development` and `main`, and all three were pushed. CI was green on all three (runs 48036544226 main, 48036544426 Development, 48036533533 client-folders).
- `client-folders` was then deleted locally and on GitHub. Its commits are on `main` and `Development`.
- Draft `v0.1.0` was refreshed by a manual run on `main` with `draft_release` (run 48036788247, all 7 jobs green).
  - Its four assets were rebuilt from `2006158`, and the draft now points at that commit (it pointed at `7951936`).
  - Downloaded here: `sha256sum -c SHA256SUMS` passes for all four, and the Linux core reports `scriptcast v0.1.0 (commit 200615882273)`.
  - It stays a draft.

**Licence**
- New `LICENSE`: MIT, "Copyright (c) 2026 Matthew" (the git user name; change it if the copyright holder should read differently).
- `packaging/arch/PKGBUILD`: `license=('MIT')`, and the file is installed to `/usr/share/licenses/scriptcast/LICENSE`.
- The release builds carry it: `share/doc/scriptcast/LICENSE` in the Linux tarballs (the installer copies it under the prefix and removes it on uninstall), and `Contents/Resources/LICENSE` in the macOS app.
- README: a License section.

**Release on every merge into main** (`.github/workflows/release.yml`)
- A push to `main` runs CI as before. Once every CI job passes, it:
  1. picks the version;
  2. creates a draft, or reuses a draft of that version and points it at the new commit;
  3. builds and uploads the macOS and Linux assets and `SHA256SUMS`;
  4. publishes the release as the latest;
  5. runs `install.sh` against `releases/latest` (as the one-liner does) and checks that the installed core reports the new version. It tries 6 times, 10 s apart.
- Version, from new `scripts/next-version.sh`: the highest `vMAJOR.MINOR.PATCH` tag on GitHub plus one patch; `v0.1.0` when there is none.
  - Numeric order (v0.1.10 comes after v0.1.9). Other tags (`v1.0.0-rc1`) are ignored.
  - A pushed `v*` tag still publishes that exact version; that is how a new minor or major starts.
- Runs on `main` (pushes and manual drafts) go one at a time (`concurrency: main-release`), so two quick merges never pick the same version.
  - A newer push replaces a waiting one, and its release then includes both.
  - Other branches are not held back.
- A `main` run never overwrites a published release; a reused draft gets fresh assets.
- Release notes: the install/update one-liner plus GitHub's generated notes since the previous release.
- `workflow_dispatch`'s `tag` now defaults to empty, meaning the next version.
- The release macOS job runs the self-test through `scripts/ci-selftest.sh` (with the hang watchdog) and has a 30-minute limit.
- Tags created by the workflow's own token start no new workflow run, so a release does not release twice.

**One command installs or updates** (`install.sh`)
- Running it over an existing copy already replaced it (macOS quits the running app first).
- New: it reads the installed core's version first and prints `Updated <where> (was scriptcast vX.Y.Z (commit …))` instead of `Installed …`.
- CI's installer tests (Ubuntu and macOS `/bin/bash` 3.2) now install, run the same command again, and check for that line. They also check that the LICENSE is installed and removed.

**Files changed**: `LICENSE` (new), `scripts/next-version.sh` (new), `.github/workflows/release.yml`, `install.sh`, `scripts/build-linux.sh`, `scripts/build-macos.sh`, `packaging/arch/PKGBUILD`, `README.md`, `docs/SETUP.md` (section 6), `docs/PLAN.md`, this log.

**Tests run (here)**
- `scripts/next-version.sh`, 9 cases, all pass:
  - no tags gives v0.1.0;
  - v0.1.0 gives v0.1.1;
  - v0.1.9 and v0.1.10 give v0.1.11;
  - v0.2.0 beats v0.1.15;
  - rc and non-version tags are ignored;
  - v10 beats v9 and v2;
  - leading zeros are read as numbers;
  - no trailing newline;
  - only junk gives v0.1.0.
  
  Against this repository today it gives `v0.1.0`.
- `install.sh` against Linux tarballs served from 127.0.0.1, into a scratch prefix:
  - v9.9.8 installs ("Installed …").
  - The same command with a v9.9.9 build prints "Updated … (was scriptcast v9.9.8 …)", and the core then reports v9.9.9. CI's grep matches that line.
  - The LICENSE is installed; uninstall removes all 6 items.
- `bash -n` on `install.sh`, both build scripts and the PKGBUILD; the workflow parses as YAML.
- `go vet ./...`, `gofmt -l .` and `go test ./...` pass (no Go code changed).
- First try of the installer test: my command started the build and server in the background. A leftover test server from an earlier session was already answering on port 18767, so the first try installed an old Phase 7 build. My `pkill` then stopped that server. The rerun above used a free port and stopped its own server by PID.

**Assumptions**
- Every push to `main` is a release, docs-only changes too, as asked. Keep work on `Development` and merge into `main` when a release is wanted.
- The PKGBUILD's `pkgver` (0.1.0) is still set by hand; the AUR is not automated.

**PLAN.md edits**
- CI section: releases on every push to `main`, the version rule, concurrency, the post-publish installer check, and the installer's update check. Repo layout: `LICENSE`, `scripts/next-version.sh`.

**First release** (the owner chose to publish now, before the five Mac checks)
- CI on `Development` (`7f50d70`, run 48038830627) was green. Both installer tests printed `Updated … (was scriptcast dev …)`, and the self-test passed 30 times.
- `main` was fast-forwarded to `7f50d70` and pushed. Run 48039463399 was green in all 7 jobs:
  - It picked `v0.1.0`, reused the refreshed draft and pointed it at `7f50d70`, rebuilt the assets and published.
  - Its installer check got `scriptcast v0.1.0 (commit 7f50d708bb3c)` from `releases/latest`.
- Checked from here:
  - The release is public and not a draft, and tag `v0.1.0` points at `7f50d70`.
  - The real one-liner (`curl … raw.githubusercontent.com/shtmthw/scriptcast/main/install.sh | bash`, into a scratch prefix) downloaded the latest release, checked its SHA-256 and installed v0.1.0 with the LICENSE. Running it again printed "Updated … (was scriptcast v0.1.0 …)". The scratch prefix was then uninstalled.
- This note is committed to `Development` only. The next merge into `main` publishes `v0.1.1`.

## 2026-12-08 · bugs.txt fixes and v0.1.1 · done (the remaining Mac checks are the owner's)

Owner request, not a PLAN.md phase: fix the bugs in `bugs.txt` (untracked, left as is), test, push both branches and release the next version. No CLI or event-schema change: U+0085 is escaped inside JSON strings, which decode to the same text.

**Fixes**
- Item 1 (same title in one batch): already refused by Phase 11's guard; confirmed with the bugs.txt repro. New: a script whose local MP3 would be the same file as an earlier one's (compared ignoring case, as a Mac's disk does) fails at parse, before credits. Different titles can share one (`Ep 5/1` and `Ep 5:1` are both `Ep 5-1.mp3`). Not caught: names that differ only by Unicode normalisation (no NFC in the standard library).
- Item 2 (U+0085): `events.Emit` escapes it as `\u0085` (the Swift half, splitting on `\n` only, was in `d9156d0`).
- Item 3 (failures outside the core's own handling): both apps now report a run or parse that ends without the core's report (exit 127 missing, 126 cannot start, killed by a signal, no `done` event): an error, running steps marked failed, stderr in the log. A failed status check shows a banner. A cancel the core could not report says "Cancelled.".
- Item 4 (quitting mid-run): macOS stops the run and Settings cores on `willTerminateNotification` and asks before quitting mid-run (`AppDelegate`); Linux stops them on `aboutToQuit` and on window close (it used to stop only the run).
- Smaller: macOS shows each result as it arrives; Open…, File→Open (Linux) and drops do nothing during a run; "Connected as" uses the name when Google sends an empty email, else "Connected.". The blocking `readToEnd()`/`waitUntilExit()` were already gone (`d9156d0`).

**Files changed**: `internal/events/events.go`, `events_test.go`, new `fuzz_test.go`; `internal/pipeline/pipeline.go`; `cmd/scriptcast/clients_test.go`; `macos/Sources/{Core,AppState,MainView,ScriptcastApp,Snapshots}.swift`; `linux/scriptcast_gui.py`, `linux/test_gui.py`; `.github/workflows/release.yml`; `docs/PLAN.md`, `README.md`, this log.

**Tests run**
- Here: `gofmt -l .` empty; `go vet` for linux and darwin; `SCRIPTCAST_REQUIRE_FFMPEG=1 go test -race -count=1 ./...` passes, 287 top-level tests (4 new), 6 opt-in live tests skipped. New: `TestEveryEventIsOneLineForAnySplitter`, `TestRunDuplicateLocalMP3`, `TestRunNextLineCharacterStaysInOneEvent`, `FuzzEmitOneLine` (60 s, about 2M inputs, no failure).
- Linux GUI, offscreen with the real core: 34 pass (11 new: killed, crashed, missing core, early cancel, batch results, Open during a run, quit and window close stopping cores, `CoreResult` and `connected_message` units, a U+0085 title through the real core).
- Mutation checks: 4 Go mutants on the MP3 guard, the U+0085 escape, and 13 on the Linux GUI; all caught.
- The built binary reproduces the bugs.txt cases: "Ep5 Hindi"/"Ep5 English" both titled "Ep 5" fail the second at parse; a U+0085 title splits into valid JSON lines even with Python's `splitlines`.
- CI on Development, `6fef8c9` (run 48045071410) and `8dc519f` (run 48045700746): every job green, no Swift warnings. The macOS self-test passed 30 of 30 runs with 35 checks each (13 new: U+0085 through parse and a dry run; AppState against stand-in cores that are missing, killed by SIGKILL, crashed without `done`, slow (quit sends SIGTERM, says Cancelled.), a two-result batch (the first result shows while running); Open… during a run; no email from Google).
- New CI step: the real Keychain round trip (`TestLiveBackend`) in a throwaway default keychain on the macOS runner: passes (backend "the macOS Keychain").

**Still the owner's (need a real Mac or accounts)**
- WhatsApp with 2 or more numbers and the WhatsApp app: does each chat keep its typed message?
- Closing the main window: the app keeps running (Window menu reopens it); decide whether it should quit instead.
- A full run from the app with Connect Google in a real browser, and the five Phase 12 checks.
- Not handled: Force Quit (SIGKILL) of the app still leaves the core running until its next output write; stopping that needs the core to watch its parent, a contract change to ask about first.

**PLAN.md edits**: parse step (local MP3 clash), CLI contract (no line-breaking characters in `--json` lines), macOS build rules (both apps' failure reporting, quitting, results, Open during a run, "Connected as").

**Release**: Development is fast-forwarded into `main`, which publishes v0.1.1.

## 2026-12-08 · Built-in Google OAuth client and v0.1.2 · done (consent-screen status is the owner's)

Owner request, not a PLAN.md phase: build the agency's Google OAuth client into releases so a new user only enters the ElevenLabs key and presses Connect Google Drive (WhatsApp optional). No code, CLI or event-schema change.

- Found: v0.1.0 and v0.1.1 had no built-in client. The repo had no Actions secrets, so the build scripts compiled without one (`status` said "OAuth client: none"; no client ID or `GOCSPX-` secret in the v0.1.1 Linux binary).
- Done: set the repo secrets `SCRIPTCAST_GOOGLE_CLIENT_ID` and `SCRIPTCAST_GOOGLE_CLIENT_SECRET` from the owner's Desktop-app `client_secret.json` (client `876186715551-q1uee0mitcsntgq6oqfub7p848okqteu`), piped to `gh secret set` on stdin.
- Checked: a local `ARCHS=amd64 scripts/build-linux.sh` with the client reports "OAuth client: built in", and the generated `internal/buildinfo` file is deleted after the build (tree clean). Defaults already need no setup for WhatsApp (click-to-chat) or email (Drive invite), and the scope defaults to `drive.file` (non-sensitive, no Google verification); both apps show "Built in" and need no import.
- Tests: `go vet ./...` clean; `go test ./...` passes.
- Files changed: `docs/SETUP.md` (when the secrets were set, how to rotate them), this log.
- Owner checks: in Google Cloud, the app must be **published** (Audience → In production) with the Drive API enabled, or only listed test users can connect and tokens expire every 7 days. Then, on a clean machine, install v0.1.2 and connect Drive without importing a JSON.

**Release**: Development is fast-forwarded into `main`, which publishes v0.1.2 with the client built in.

## 2026-12-08 · README screenshots · done

Owner request, not a PLAN.md phase. No code change.

- Added a Screenshots section to `README.md`: the main window after a run and Settings → Accounts, macOS and Linux side by side.
- Images in `docs/screenshots/`, taken from CI run 48071812708 (commit `1eba4d6`), which both apps draw offscreen with demo data (`--screenshots`). The macOS ones were cropped to remove empty space and transparent edges. Local Linux shots were not used: the native run showed the owner's real Google account.
- Tests: none needed (README and images only).

**Release**: Development is fast-forwarded into `main`, which publishes the next patch release.
