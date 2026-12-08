# Scriptcast build plan: Script → ElevenLabs → Drive → WhatsApp/Mail

Dec 8, 2026 · matt

## Goal and scope

Scriptcast turns a video script (`.txt`) into an ElevenLabs voiceover, files the MP3 and script in a Google Drive folder named after the title, and sends the folder link to a WhatsApp number or email. It ships as a native macOS app (Tahoe 26) and an Arch Linux app, each installed with one shell command. "Scriptcast" is a working name.

The four steps, from the handwritten flow:

1. **Input:** a script `.txt` plus the recipient's WhatsApp number or email.
2. **Voice:** the script runs through the user's ElevenLabs account, with the voice named in the file or picked in the GUI.
3. **Drive:** the MP3 and the script go into a new or existing Drive folder named after the script's title (title = video/topic), inside the client's folder (added in Phase 11; see "Client folders").
4. **Deliver:** the folder link goes to the WhatsApp number or email.

Primary users are the agency's editors on Macs, who are not developers. So: a prebuilt app with no Xcode needed, plain-language errors, and every account connected from a Settings window.

**In v1:** several `.txt` files in one run; long scripts split automatically; re-running a title updates its files instead of duplicating them; a local MP3 copy saved next to the script.

**Not in v1:** Windows, audio editing, scheduling, a shared server, unofficial WhatsApp automation (reasons in the WhatsApp section).

## Architecture

One Go core runs every step; the apps are thin native shells.

```mermaid
flowchart LR
    mac["<b>macOS app</b><br/>SwiftUI, Tahoe 26"]
    arch["<b>Arch Linux app</b><br/>Qt (PySide6), KDE"]
    term["<b>Terminal or cron</b><br/>Same CLI, headless"]

    subgraph core["scriptcast core (Go binary)"]
        direction TB
        s1["1. Parse script, recipients"] --> s2["2. Voiceover via ElevenLabs"]
        s2 --> s3["3. Drive folder and upload"]
        s3 --> s4["4. Send link: WhatsApp, mail"]
        s4 ~~~ infra["OAuth with PKCE, secrets store<br/>Emits one JSON event per line"]
    end

    eleven["<b>ElevenLabs API</b><br/>Voices, text-to-speech"]
    drive["<b>Google Drive API</b><br/>OAuth, folders, sharing"]
    wa["<b>WhatsApp</b><br/>Cloud API or wa.me link"]
    mail["<b>Email</b><br/>Drive invite or SMTP"]
    keys["<b>Keychain or Secret Service</b><br/>API key, tokens, passwords"]

    mac <--> core
    arch <--> core
    term <--> core
    core -- HTTPS --> eleven
    core --> drive
    core --> wa
    core --> mail
    core <--> keys
```

*architecture · 3 front ends, 1 core, 4 services*

Each app spawns the core, passes secrets on stdin, and reads one JSON event per line. Only the core talks to the outside services and the keychain.

### Why this shape

- One pipeline, one OAuth flow and one secrets layer, so both apps behave the same and tests cover the logic once.
- Go cross-compiles static binaries (`CGO_ENABLED=0`) for darwin arm64/amd64 and linux amd64/arm64 from any machine.
- SwiftUI is the native toolkit on macOS. Qt follows Breeze on KDE Plasma, your desktop.
- Standard library only: fewer packages to trust and nothing to vendor.
- The CLI runs headless for free (cron, SSH, batch jobs).

**Rejected:** Electron, Tauri or Wails (web views, not native); Fyne (non-native look); writing the pipeline twice in Swift and Python (two copies to keep in sync).

## Script file format

A script is a UTF-8 `.txt` with an optional header above a line containing only `---`. Without a header, the whole file is the script and the title is the file name minus `.txt`.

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

- Keys are case-insensitive. Known keys: `title`, `voice`, `model`, `language`, `whatsapp`, `email`.
- The top block counts as a header only if every line before `---` is blank or a known `key: value`. Otherwise the whole file is script, so a body that contains `---` is safe.
- Strip a UTF-8 BOM, turn CRLF into LF, trim trailing whitespace.
- `title` overrides the file name and becomes the Drive folder name. An empty title is an error.
- `voice` is a voice name or a 20-character voice ID. A voice picked in the GUI wins only when the user changes the picker away from "From file".
- `whatsapp` and `email` take comma-separated lists. They prefill the GUI fields, which stay editable.
- `language` is an ISO 639-1 code, sent as `language_code` only to models that accept it (not `eleven_multilingual_v2`).
- Ship `examples/Sample Episode.txt` with every key filled in.

## The flow of each step

Each script runs four steps in order. A failure stops that script, names the failed step and its cause, and the rest of the batch carries on.

1. **Parse**
   - Read the file and parse the header (previous section). Count characters as Unicode code points, then check that count against the character-cost header ElevenLabs returns.
   - Normalise recipients. A number starting with `0` needs the "Default country code" setting (for example `880`). Without it, fail with a message that says exactly that.
   - Before spending credits, show an estimate: characters, number of requests, credits left (`GET /v1/user/subscription`; skip quietly if the key lacks permission).
   - A title already used by an earlier script of the same run (ignoring case) fails here: both would land in `<client>/<title>`.
   - So does a local MP3 path already used by an earlier script of the run, compared ignoring case (a Mac's default disk does), when the local copy is on: different titles can share one file, because `/`, `\` and `:` become `-` in local names (`Ep 5/1` and `Ep 5:1` are both `Ep 5-1.mp3`). (Added after v0.1.0, bugs.txt item 1.)
   - After the Google check, find or create the client folder (once per run, then cached; see Drive below), so a Drive problem costs no credits.
2. **Voiceover (ElevenLabs)**
   - Resolve the voice. A 20-character ID is used as is. A name is matched case-insensitively against the account's voices: exact, then the part before `" - "`, then a unique prefix. Ambiguous names fail and list the matches.
   - Split the text under the model's per-request limit, capped at 5,000 characters per request for steadier calls. Split on paragraphs, then sentence ends (`.` `!` `?` and the danda `।`), then words.
   - Send chunks in order. Pass the last three `request-id` values as `previous_request_ids` so the voice stays continuous (skip on `eleven_v3`).
   - Retry 429 and 5xx up to 3 times with backoff, honouring `Retry-After`. A 401 means a bad API key.
   - Join the chunks: drop ID3 tags and the Xing/Info/VBRI header frame from each chunk, then concatenate the audio frames. Otherwise some players report only the first chunk's length.
   - Save `<title>.mp3` next to the script (setting, on by default).
3. **Drive** (layout `<parent>/<client>/<title>/`, from Phase 11; see "Client folders")
   - The client folder: a folder directly under the configured parent (default: My Drive root), not in the trash, tagged with the public Drive property `scriptcast_kind=client`, whose name matches the run's `--client` ignoring case and white space. All tagged folders under the parent are listed (every page) and the oldest match is used, with a warning when there are several. None: create it with the tag. Untagged folders never count. It is looked up once per run, in the parse step, and never shared.
   - Find the title folder by exact name inside the client folder, or create it. When a run creates it and a folder with the same title sits directly under the parent (from before client folders), warn that the link is new; the old folder is left alone.
   - Upload `<title>.mp3` and `<title>.txt` with resumable upload. If a file of that name is already in the folder, add a new revision instead of a duplicate.
   - Share by setting, on the title folder only. Default `auto`: each email recipient gets viewer access; if any WhatsApp recipient exists, also turn on "anyone with the link can view", because a phone number has no Google identity. Other modes: `anyone_with_link`, `private`.
   - Output: the client folder's name and ID, and the title folder's ID and `https://drive.google.com/drive/folders/<id>` (the link that is sent).
4. **Deliver**
   - Email, default: a Drive share invite. The permission call with `sendNotificationEmail=true` and a custom message makes Google send the email, so no mail setup or extra scope is needed. Optional SMTP mode sends a custom email instead.
   - WhatsApp: Cloud API template (fully automatic) or click-to-chat (WhatsApp opens with the message typed; the user presses Send). See the WhatsApp section.
   - Message template uses `{title}` and `{link}`. Default: `The voiceover for "{title}" is ready: {link}`.
   - Report each recipient as sent, opened (click-to-chat, waiting for Send) or failed with the reason.

## Connecting accounts

The user connects all accounts in the app's Settings window. Secrets live only in the OS keychain: never in command arguments, logs, events or the config file.

| Account | How the user connects | What is stored, where |
|---|---|---|
| ElevenLabs | Paste the API key, press Test (lists voices). Recommend a restricted key: text-to-speech, voices read, user read. | API key, keychain |
| Google Drive | Press "Connect Google Drive", approve in the browser, return to "Connected as name@gmail.com" (from Drive `about.get`). | Token JSON, keychain; client ID, config |
| WhatsApp (Cloud API mode) | Paste phone number ID, permanent token, template name and language. Press "Send test". | Token, keychain |
| Email (SMTP mode, optional) | Host, port, user, app password, from address. Press "Send test". | Password, keychain |

### Google sign-in (installed-app OAuth)

- Every install needs a Google Cloud OAuth client of type "Desktop app" with the Drive API enabled. Support two sources: client ID and secret baked into release builds through `-ldflags -X` from CI secrets (never committed), or a `client_secret.json` the user imports in Settings. Baked-in is the agency default.
- Flow: listen on `127.0.0.1` on a random port; open the browser to Google with PKCE (S256), a random `state`, `access_type=offline` and `prompt=consent`; check `state`; exchange the code; store tokens. Time out after 5 minutes; Cancel kills the process.
- Scope: `drive.file` only. It is non-sensitive, and the app sees only files and folders it created. A same-named folder the user made by hand stays invisible, so the app makes its own. An optional "Full Drive access" toggle switches to the `drive` scope, which is restricted and needs Google verification for public use.
- While the Google Cloud app is in Testing, refresh tokens expire 7 days after consent. Publish the app to avoid weekly reconnects. The core turns `invalid_grant` into "Google connection expired, reconnect in Settings".
- Disconnect revokes the token at Google and deletes it from the keychain.

### Secret storage

- **macOS:** login Keychain through `/usr/bin/security`. Write by piping `add-generic-password -U -s Scriptcast -a <name> -w <base64 value>` into `security -i` on stdin, so the secret never appears in `ps`. Read with `find-generic-password -w`. Read back after every write to confirm it stuck.
- **Arch:** Secret Service through `secret-tool` (libsecret), which reads the value from stdin. On Plasma 6, KWallet serves this API once "Use KWallet for the Secret Service interface" is on in System Settings ([Arch wiki](https://wiki.archlinux.org/title/KDE_Wallet)). gnome-keyring or KeePassXC also work.
- **No Secret Service:** fall back to a 0600 file in `~/.config/scriptcast/`, and show a warning banner in the GUI.
- **Headless override:** `SCRIPTCAST_SECRET_<NAME>` environment variables, read-only.

## How automated WhatsApp messaging works

Fully automatic sending needs Meta's official WhatsApp Cloud API and one pre-approved template message. The zero-setup option opens WhatsApp with the message already typed, and the user taps Send. Build both, and default to click-to-chat until the agency's Meta account is ready.

| Option | How it sends | Setup | Cost | Risk | Verdict |
|---|---|---|---|---|---|
| Cloud API (official) | Core POSTs a template to `graph.facebook.com/v26.0/<phone-number-id>/messages` | Meta business account, an app, a WhatsApp business number, a permanent token, one approved template | Per delivered template message | None | **Build:** "Automatic" mode |
| Click-to-chat link | Opens `whatsapp://send?phone=…&text=…` or `https://wa.me/<digits>?text=…` | None | Free | None; one tap per recipient | **Build:** default mode |
| Unofficial WhatsApp Web scripting (whatsapp-web.js, Baileys) | Pairs a personal WhatsApp by QR and drives it | QR pairing, Node sidecar | Free | Against WhatsApp's terms; the number can be banned; breaks on WhatsApp updates | **Don't build** |
| Twilio or another provider | Same Cloud API rules behind a vendor | Vendor account plus Meta approval | Meta fee plus markup | None | Not needed |

### Cloud API rules the design follows

- A 24-hour customer service window opens only when the recipient messages the business. Outside it, only pre-approved templates are delivered, so the core always sends a template ([Meta: sending messages](https://developers.facebook.com/documentation/business-messaging/whatsapp/messages/send-messages)).
- `to` takes the plus sign and country code, such as `+8801712345678`. Without the plus, Meta prepends the business number's own country code, which can misdeliver.
- Template to create in WhatsApp Manager, category Utility, language English: `The voiceover for {{1}} is ready. Open the folder: {{2}}`. `{{1}}` is the title, `{{2}}` the folder link. Alternative: a URL button with a dynamic suffix, `https://drive.google.com/drive/folders/{{1}}`.
- Use a System User permanent token from Business settings. The App Dashboard token is short-lived.
- Graph API version is a setting, default `v26.0` (the version in Meta's current examples).
- Pricing: templates are billed per delivered message since July 1, 2025. From October 1, 2026, utility templates inside an open window are billed again ([Meta pricing](https://developers.facebook.com/documentation/business-messaging/whatsapp/pricing)). Check the Bangladesh rate card before turning Automatic mode on.

Request the core sends:

```json
{"messaging_product": "whatsapp", "to": "+8801712345678", "type": "template",
 "template": {"name": "voiceover_ready", "language": {"code": "en"},
  "components": [{"type": "body", "parameters": [
    {"type": "text", "text": "Agentic AI Ep 3 - Tool Calling"},
    {"type": "text", "text": "https://drive.google.com/drive/folders/<id>"}]}]}}
```

### Click-to-chat behaviour

- **macOS:** if `/Applications/WhatsApp.app` exists, `open "whatsapp://send?phone=<digits>&text=<urlencoded>"`; otherwise open the wa.me link.
- **Arch:** `xdg-open` the wa.me link, which lands in WhatsApp Web (WhatsApp has no official Linux app).
- Phone digits for links: country code plus number, no plus sign.
- Report the status as "opened, press Send".

## API facts to build against

These facts were checked against vendor docs on the date above. Rows marked **verify** come from memory; Claude Code should confirm them in the phase that uses them.

| API | Fact | Source |
|---|---|---|
| ElevenLabs | `POST https://api.elevenlabs.io/v1/text-to-speech/{voice_id}?output_format=mp3_44100_128`, header `xi-api-key`, body `text`, `model_id` (default `eleven_multilingual_v2`). Response body is the audio. | [TTS reference](https://elevenlabs.io/docs/api-reference/text-to-speech/convert) |
| ElevenLabs | MP3 formats run from `mp3_22050_32` to `mp3_44100_192`; 192 kbps needs Creator tier or higher, so default to 128. | [TTS reference](https://elevenlabs.io/docs/api-reference/text-to-speech/convert) |
| ElevenLabs | `language_code` is ignored by models that lack it and is not supported on multilingual v2. | [TTS reference](https://elevenlabs.io/docs/api-reference/text-to-speech/convert) |
| ElevenLabs | `previous_request_ids`: at most 3, newest last, under 2 hours old, not on `eleven_v3`. `previous_text` is ignored when IDs are sent. | [Request stitching](https://elevenlabs.io/docs/eleven-api/guides/how-to/text-to-speech/request-stitching) |
| ElevenLabs | The `request-id` response header carries the ID. The stitching guide's code reads it (`headers.get("request-id")`) and mentions a `character-cost` header; the TTS reference lists no response headers. Docs checked Dec 8, 2026. **verify live** with `TestLiveHindiTwoParagraphs` (Phase 3) | [Request stitching](https://elevenlabs.io/docs/eleven-api/guides/how-to/text-to-speech/request-stitching) |
| ElevenLabs | Characters per request: `eleven_v4` 100,000; `eleven_flash_v2_5` 40,000; `eleven_flash_v2` 30,000 (English only); `eleven_multilingual_v2` 10,000; `eleven_v3` 5,000. All but `eleven_flash_v2` support Hindi. | [Models](https://elevenlabs.io/docs/models) |
| ElevenLabs | Read limits at runtime from `GET /v1/models`, a bare JSON array (`maximum_text_length_per_request`; `max_characters_request_subscribed_user` is deprecated, read only as a fallback). Voices from `GET /v2/voices`: `page_size` at most 100, follow `next_page_token` while `has_more`. Credits from `GET /v1/user/subscription`: `character_limit` minus `character_count`. Checked Dec 8, 2026. | [Models](https://elevenlabs.io/docs/api-reference/models/list), [Voices](https://elevenlabs.io/docs/api-reference/voices/search), [Subscription](https://elevenlabs.io/docs/api-reference/user/subscription/get) |
| ElevenLabs | Error bodies look like `{"detail":{"status":"quota_exceeded","message":"…"}}` (also `invalid_api_key`, `missing_permissions`, `voice_not_found`); newer ones may use `code` instead of `status`. The API reference documents only 422 validation errors, so the client parses both shapes, plain `detail` text and FastAPI lists. **verify** on a live error | From memory |
| Google | Apps in Testing: refresh tokens expire 7 days after consent; at most 100 test users. | [Production readiness](https://developers.google.com/identity/protocols/oauth2/production-readiness/overview) |
| Google | `drive.file` is a recommended non-sensitive scope covering files the app creates or opens. Unverified warnings apply to sensitive and restricted scopes. | [Drive auth](https://developers.google.com/drive/about-auth) |
| Google | Endpoints: `accounts.google.com/o/oauth2/v2/auth`, `oauth2.googleapis.com/token`, `oauth2.googleapis.com/revoke`. Desktop clients use a loopback redirect `http://127.0.0.1:<port>` (deprecated only for Android, iOS and Chrome clients) plus PKCE: `S256` or `plain`, verifier 43 to 128 characters. `client_secret` is marked optional; the core sends it when it has one. A refresh answer may omit `refresh_token`. `invalid_grant` means re-consent. Checked Dec 8, 2026. | [OAuth for desktop apps](https://developers.google.com/identity/protocols/oauth2/native-app) |
| Google | Revoke takes the token as a parameter (the doc's sample puts it in the query); the core sends it in the form body so it stays out of URLs. 200 means revoked, 400 an error. Revoking one token removes the project's whole grant for that user. **verify live** with `TestLiveRevokedTokenGivesReauth` (Phase 4) | [OAuth for desktop apps](https://developers.google.com/identity/protocols/oauth2/native-app) |
| Google | Drive v3: simple and multipart uploads are for files of 5 MB or less; resumable above that (the core always uses resumable). A 10-minute MP3 at 128 kbps is 9.6 MB. The session URI comes back in `Location` and lasts a week. Chunks are multiples of 256 KiB. `308 Resume Incomplete` has a `Range` header and no `Location`, so it is not a redirect. After an interruption, `PUT` with `Content-Range: bytes */TOTAL` asks for the status; 404 means start again. A new revision is `PATCH /upload/drive/v3/files/{id}?uploadType=resumable`. Checked Dec 8, 2026. | [Upload file data](https://developers.google.com/workspace/drive/api/guides/manage-uploads), [files.update](https://developers.google.com/workspace/drive/api/reference/rest/v3/files/update) |
| Google | `about.get` requires `fields`. In `q`, escape `'` as `\'` and `\` as `\\`. `permissions.create`: `sendNotificationEmail` defaults to true for users and groups and is not allowed for `anyone`; `allowFileDiscovery` applies only to `anyone`/`domain`. `supportsAllDrives=true` is required on files.* and permissions.* for shared-drive items; the core sends it on every call. Checked Dec 8, 2026. | [about.get](https://developers.google.com/workspace/drive/api/reference/rest/v3/about/get), [Search terms](https://developers.google.com/workspace/drive/api/guides/ref-search-terms), [permissions.create](https://developers.google.com/workspace/drive/api/reference/rest/v3/permissions/create), [Shared drives](https://developers.google.com/workspace/drive/api/guides/enable-shareddrives) |
| Google | The `'root' in parents` alias for the My Drive root is not in the current search docs. Sharing with an address that has no Google account fails unless a notification email is sent (`invalidSharingRequest`). **verify live** (both from memory; the first is covered by `TestLiveTwoRunsSameTitle`) | From memory |
| Google | Custom properties (Phase 11): `properties` is visible to all apps, `appProperties` only to the app that set it. Search with `properties has { key='k' and value='v' }`. Limits: 124 bytes per property (key plus value, UTF-8), 30 public properties per file. files.list: `pageSize` at most 1000; the service "may return fewer than this value"; keep reading while `nextPageToken` is present, and Google's examples list `nextPageToken` in `fields`. Checked Dec 8, 2026. Not confirmed in the docs read: that files.create takes `properties` (the guide's examples use files.update), and whether `nextPageToken` comes back when `fields` leaves it out (the core asks for it). **verify live** with `TestLiveTwoRunsSameTitle`, which now creates a tagged client folder and finds it again through the property query | [Search terms](https://developers.google.com/workspace/drive/api/guides/ref-search-terms), [Custom properties](https://developers.google.com/workspace/drive/api/guides/properties), [files.list](https://developers.google.com/workspace/drive/api/reference/rest/v3/files/list), [Search for files](https://developers.google.com/workspace/drive/api/guides/search-files) |
| Meta | Template-only outside the 24-hour window, + country code in `to`, per-message billing: see the WhatsApp section. | [Sending messages](https://developers.facebook.com/documentation/business-messaging/whatsapp/messages/send-messages) |
| Meta | `POST https://graph.facebook.com/<version>/<phone-number-id>/messages`, `Authorization: Bearer <token>`, JSON body with `messaging_product`, `recipient_type: individual`, `to`, `type: template`, `template.name`, `template.language.code`, `template.components[].parameters[]` (`type: text`, positional). Success: `contacts[].input`/`wa_id` and `messages[].id` (`wamid…`), plus `message_status` only for paced templates; it means accepted, not delivered (delivery comes by webhook). The send-messages examples now use `v27.0`; the core's default stays `v26.0` (a setting). Checked Dec 8, 2026. | [Sending messages](https://developers.facebook.com/documentation/business-messaging/whatsapp/messages/send-messages), [Template fundamentals](https://developers.facebook.com/documentation/business-messaging/whatsapp/templates/overview) |
| Meta | Errors: `{"error":{"message","type","code","error_data":{"details"},"fbtrace_id"}}`; build on `code` (`error_subcode` is deprecated). Codes the core maps: 0, 3, 10, 190, 200–299, 131005, 131045, 133010 and 100 "does not exist" → `whatsapp_auth`; 132000, 132001, 132005, 132007, 132012, 132015, 132016 → `whatsapp_template`; 131021 → `phone_invalid`. Docs say retry 4, 80007, 130429, 131000, 131056 (the core retries these and a bare 429, 3 times); nothing else is retried, since a lost answer may mean the message went out. Checked Dec 8, 2026. | [Error codes](https://developers.facebook.com/documentation/business-messaging/whatsapp/support/error-codes) |
| Meta | Test numbers: 131030 "Recipient phone number not in allowed list" for numbers not added in the App Dashboard, and the sample `hello_world` template is language `en_US` with no variables. Neither is on the pages above. **verify live** with `TestLiveWhatsAppTemplate` (Phase 5) | From memory |

## Core CLI contract

The `scriptcast` binary is the only thing that touches the network or the keychain; both GUIs call it. With `--json`, stdout carries one JSON object per line and nothing else, and human logs go to stderr. No line holds a character that any line splitter treats as a break: encoding/json escapes control characters, U+2028 and U+2029, and the core also escapes U+0085 as `\u0085` (added after v0.1.0: Swift's `bytes.lines` and Python's `str.splitlines` split there, and an event with it in a title vanished).

| Command | Purpose |
|---|---|
| `scriptcast run --client NAME [--voice V] [--model M] [--whatsapp N,…] [--email A,…] [--dry-run] [--no-open] [--json] FILE…` | Run the pipeline on one or more scripts, filed under the client's Drive folder. `--client` is required, for `--dry-run` too; the apps pass `--client=<name>` before `--` |
| `scriptcast clients [--json]` | The client folders under the Drive parent, sorted by name ignoring case (the apps' suggestions). Data: `{"clients":[{"name","id","url"}]}` |
| `scriptcast parse FILE… [--json]` | Title, header values, characters, request count, warnings (GUI preview); one result per file |
| `scriptcast voices --json` · `models --json` · `quota --json` | Fill the pickers and the credits line |
| `scriptcast auth google [--client-json PATH] [--json]` · `auth google --logout` | Connect or disconnect Drive |
| `scriptcast status --json` | What is connected, secrets backend, version |
| `scriptcast secret set NAME` (value on stdin) · `secret delete NAME` | The only way GUIs write secrets |
| `scriptcast config show --json` · `config set key=value …` | Non-secret settings |
| `scriptcast test whatsapp NUMBER [--json]` · `test email ADDRESS [--json]` | Send a test message through the configured mode |
| `scriptcast version` | Version and commit |

Exit codes: `0` all scripts succeeded, `1` at least one failed, `2` usage or config error (including `client_invalid`). SIGTERM cancels cleanly within 2 seconds (the GUI Cancel button).

Events, one per line:

```json
{"type":"step","job":0,"step":"tts","state":"running","message":"Request 2 of 4","progress":0.5}
{"type":"warning","message":"No Secret Service found; secrets are in a 0600 file"}
{"type":"auth_url","url":"https://accounts.google.com/o/oauth2/v2/auth?..."}
{"type":"error","job":0,"step":"drive","code":"google_reauth","message":"Google connection expired, reconnect in Settings"}
{"type":"result","job":0,"data":{"title":"...","client":"Acme Media","client_folder_id":"...","folder_url":"...","mp3_path":"...","characters":4213,"deliveries":[{"channel":"whatsapp","to":"+8801712345678","status":"sent","detail":"wamid..."}]}}
{"type":"done","ok":true}
```

- `type`: `step`, `log`, `warning`, `auth_url`, `error`, `result`, `done`.
- `step`: `parse`, `tts`, `drive`, `deliver`. `state`: `pending`, `running`, `done`, `failed`, `skipped`.
- Error `code` values the GUIs map to buttons: `eleven_auth`, `eleven_quota`, `voice_not_found`, `google_not_connected`, `google_reauth`, `drive_error`, `phone_invalid`, `whatsapp_auth`, `whatsapp_template`, `smtp_auth`, `client_invalid` (Phase 11: a missing, blank or refused `--client`; job-less, exit 2, nothing called).
- `run` results carry `client` (the client folder's actual name; in a dry run, the normalised name typed) and `client_folder_id` (left out in a dry run). `folder_url` is the title folder.
- No event ever contains a secret. Redact tokens out of upstream error bodies.

Config file: `~/Library/Application Support/Scriptcast/config.json` on macOS, `~/.config/scriptcast/config.json` on Arch. Mode 0600. Keys: `eleven_model`, `eleven_voice`, `eleven_output_format`, `google_client_id`, `drive_parent_folder`, `drive_full_access`, `share_mode`, `save_local_copy`, `whatsapp_mode`, `wa_phone_number_id`, `wa_template`, `wa_template_lang`, `wa_api_version`, `default_country_code`, `email_mode`, `smtp_host`, `smtp_port`, `smtp_user`, `smtp_from`, `message_template`.

Secret names: `elevenlabs_api_key`, `google_client_secret`, `google_token`, `whatsapp_token`, `smtp_password`.

## macOS app (SwiftUI)

A native SwiftUI app that builds with the Xcode Command Line Tools alone, so neither CI nor source installs need full Xcode.

### Build rules

- Deployment target macOS 14, runs on Tahoe 26.x. Compile with `-swift-version 5` so Swift 6 strict-concurrency checks can't break the build.
- No macros: `ObservableObject` with `@Published`, not `@Observable`. Keep the Swift layer thin; logic stays in the Go core.
- No `.xcodeproj`. `scripts/build-macos.sh` runs `swiftc -parse-as-library -O -target <arch>-apple-macos14.0 Sources/*.swift` once per arch and merges with `lipo`, then does the same for the Go core.
- Bundle: `Scriptcast.app/Contents/MacOS/Scriptcast` (GUI), `Contents/Helpers/scriptcast` (core), `Info.plist`, `Resources/AppIcon.icns`. Sign ad hoc with `codesign --force --deep -s -`. (Changed in Phase 7: `Contents/MacOS/scriptcast` is the same file as `Contents/MacOS/Scriptcast` on the default case-insensitive APFS, so the core overwrote the GUI.)
- Find the core at `Bundle.main.bundleURL` + `Contents/Helpers/scriptcast`.
- Run it with `Process` + `Pipe`. Read both pipes with `readabilityHandler`, split stdout on `\n` only, decode each line as an event, and take the exit status from `terminationHandler`. Write secrets to stdin, then close it. Never call `waitUntilExit()`, `readToEnd()` or `bytes.lines` from a Swift task. (Changed after Phase 12: `waitUntilExit()` after an `await` hung the self-test on CI, and `bytes.lines` also splits at U+0085.)
- Both apps (added after v0.1.0, bugs.txt):
  - A run or parse that ends without the core's own report (core missing, exit 127; cannot start, 126; killed by a signal; no final `done` event) shows an error saying so, marks running steps failed and puts the core's stderr in the log. A status check that fails that way shows a banner.
  - Quitting stops the core: SIGTERM to the run and any Settings action on `NSApplication.willTerminateNotification` (macOS) or `aboutToQuit` and window close (Linux). Quitting mid-run asks first.
  - Each `result` event is shown as it arrives, so the first link of a batch can be copied before the last script finishes.
  - Open…, its menu item and drops do nothing during a run.
  - "Connected as" uses the email, else the account name, else just "Connected." (the core always sends `email`, empty when Google gives none).

### Main window, top to bottom

1. Scripts: drop zone plus "Open…" (multiple `.txt`). Each row shows title, characters, voice and recipients from the header. Directly under it, the Client field (Phase 12; see "Client folders").
2. Voice picker filled from `voices --json`, with "From file" as the first item. Model picker.
3. Recipients: WhatsApp and Email fields, prefilled from the header.
4. Estimate line, for example "4,213 characters · 1 request · 82,000 credits left".
5. Run and Cancel.
6. Four step rows with SF Symbols (`circle`, spinner, `checkmark.circle.fill`, `xmark.octagon.fill`) and a detail line each.
7. Result: folder link, Copy link, Open in browser, Show MP3 in Finder. A collapsible log underneath.

Settings (⌘,) has four tabs. **Accounts:** ElevenLabs key, Google connect/disconnect, client JSON import. **WhatsApp:** mode, phone number ID, token, template, language, Send test. **Email:** mode and SMTP fields. **General:** message template, Drive parent folder, sharing mode, default country code, local copy.

Error codes open the right fix: `google_reauth` shows "Reconnect Google", `eleven_auth` jumps to the Accounts tab.

Gatekeeper: an ad-hoc signed app fetched with `curl` carries no quarantine flag, so it opens. The same zip downloaded in a browser gets blocked, so tell users to install with the one-liner. Developer ID signing and notarization ($99 a year) only matter if the app spreads beyond the agency.

## Arch Linux app (Qt) and PKGBUILD

The Linux GUI is Python plus PySide6 (Qt 6). Qt picks up the Breeze theme on KDE Plasma, so it looks native there, and it still works on GNOME. It has the same screens and Settings tabs as the macOS app.

- One module, `linux/scriptcast_gui.py`. Call the core with `QProcess`, buffering `readyReadStandardOutput` into lines, so the UI never blocks.
- Look for the core next to the GUI first, then on `PATH`.
- Runtime packages: `pyside6`, `python`, `libsecret` (for `secret-tool`), `xdg-utils`. Build package: `go`.
- Package layout: core at `/usr/bin/scriptcast`, GUI at `/usr/share/scriptcast/`, launcher `/usr/bin/scriptcast-gui`, `.desktop` file and SVG icon in the standard paths. The installer puts the same files under `~/.local`.
- `packaging/arch/PKGBUILD` builds from a tagged source tarball. Follow the [Arch Go package guidelines](https://wiki.archlinux.org/title/Go_package_guidelines) for build flags, so the package is ready for the AUR later.
- KDE: secrets need "Use KWallet for the Secret Service interface" switched on (Plasma 6 runs `ksecretd`). The installer and the app both probe for it and show that hint when it is missing.
- Headless screenshot test in CI: `QT_QPA_PLATFORM=offscreen`, `widget.grab().save(...)` for the main window and each Settings tab.

## One-line installer and CI releases

One command installs on both platforms, typed in zsh or bash:

```sh
curl -fsSL https://raw.githubusercontent.com/shtmthw/scriptcast/main/install.sh | bash
```

### install.sh behaviour

- Must run on macOS's built-in bash 3.2: no associative arrays, no `${var,,}`, no `mapfile`.
- The whole script sits inside `main()`, called on the last line, so a cut-off download runs nothing.
- Detect OS and arch with `uname -s` and `uname -m`.
- Fast path: download the release asset from `https://github.com/<repo>/releases/latest/download/<asset>` plus `SHA256SUMS`. Verify with `shasum -a 256` (macOS) or `sha256sum` (Linux), and abort on mismatch.
- **macOS:** unzip with `ditto -x -k`, move `Scriptcast.app` to `/Applications` (fall back to `~/Applications`), link the core to `~/.local/bin/scriptcast`, then open the app.
- **Arch:** run `sudo pacman -S --needed --noconfirm pyside6 libsecret xdg-utils`. `--noconfirm` is required because stdin is the piped script, and a pacman prompt would swallow the rest of it. Install under `~/.local`, register the `.desktop` file, probe the Secret Service.
- Fallback when no release exists yet, or `SCRIPTCAST_FROM_SOURCE=1`: fetch the source tarball from `codeload.github.com` and build locally. macOS needs the Command Line Tools (run `xcode-select --install`, then rerun) and Go; if Go is missing, download the official tarball to a temp dir and check its SHA-256. Arch gets `go` from pacman.
- Settings: `SCRIPTCAST_REPO`, `SCRIPTCAST_REF`, `SCRIPTCAST_FROM_SOURCE`, and `--uninstall`. Added in Phase 9 for tests: `SCRIPTCAST_RELEASE_URL` (where the assets are), `SCRIPTCAST_PREFIX` (Linux, default `~/.local`), `SCRIPTCAST_APP_DIR` (macOS) and `SCRIPTCAST_NO_OPEN`.
- On other Linux distros, warn and try the generic path.

### CI: `.github/workflows/release.yml`

Use only `actions/checkout`, `actions/setup-go` and the preinstalled `gh` CLI, to keep third-party actions out of the supply chain.

- Every push and PR: `go vet`, `go test ./...`, Linux build, and a macOS runner build of the app. The macOS job is the only place Swift compiles, so it must run on every change.
- Release builds: core for darwin arm64 and amd64 merged with `lipo`; Swift built for both arches into a universal app; ad-hoc sign; zip with `ditto`. Linux amd64 and arm64 tarballs (core, GUI, `.desktop`, icon, `LICENSE`). Write `SHA256SUMS`, then publish.
- Every push to `main` (a merge) publishes the next patch release after all CI jobs pass (added after Phase 12): `scripts/next-version.sh` takes the highest `vMAJOR.MINOR.PATCH` tag and adds one to the patch (`v0.1.0` when there is none). A pushed `v*` tag publishes that version, which is how a new minor or major starts. Runs on `main` go one at a time, so two merges never pick the same version. After publishing, the job runs `install.sh` against `releases/latest` and checks that it installs the new version.
- The four assets (Phase 9): `Scriptcast-macos.zip`, `scriptcast-darwin-universal.tar.gz` (the core alone, for headless Macs), `scriptcast-linux-amd64.tar.gz`, `scriptcast-linux-arm64.tar.gz`, plus `SHA256SUMS`. Jobs pass assets through the release with `gh` (no artifact actions): create a draft, upload from the macOS and Linux jobs, add `SHA256SUMS`, then publish (pushes to `main` and `v*` tags). A manual run with `draft_release`, or a push to another branch whose message contains `[draft release]`, stops at the draft. A published release is never overwritten by a `main` run.
- CI also runs the Linux GUI tests offscreen (against a fake core and the real one), the macOS app's `--selftest` (the app and the core agree on the JSON; 30 runs through `scripts/ci-selftest.sh`, which fails a run still going after 60 seconds and prints a sample of its threads), both apps' `--screenshots` (base64 in the log), and the installer against a local server on Ubuntu and under macOS's `/bin/bash` 3.2, installing once and then again to check that the same command updates in place.
- Google client ID and secret come from repo secrets into `-ldflags` for release builds only.

## Repo layout

One Go module, `github.com/shtmthw/scriptcast`, with no third-party dependencies. OAuth, Drive, ElevenLabs, Graph and SMTP all use `net/http` and the standard library.

```text
scriptcast/
  CLAUDE.md                   rules for Claude Code (see Build phases)
  LICENSE                     MIT
  docs/PLAN.md                this plan
  docs/SETUP.md               Google Cloud, ElevenLabs key, Meta WhatsApp setup for the agency
  go.mod
  cmd/scriptcast/             CLI entry and subcommands
  internal/
    buildinfo/                version, baked-in Google client (ldflags)
    config/                   paths, load/save, defaults
    secrets/                  keychain (macOS), secret-tool (Linux), file fallback, env override
    events/                   JSON-lines and human output
    script/                   header parser, recipients
    eleven/                   voices, models, quota, chunker, TTS with stitching
    mp3/                      tag and Xing stripping, joining
    google/                   OAuth loopback + PKCE, token refresh, Drive REST
    deliver/                  phone normalising, WhatsApp Cloud API, click-to-chat, SMTP
    pipeline/                 runs the four steps, batch, cancel
  macos/Sources/*.swift       SwiftUI app (Snapshots.swift: --screenshots and --selftest for CI)
  macos/Info.plist
  linux/scriptcast_gui.py     PySide6 app
  linux/scriptcast-gui        launcher (finds ../share/scriptcast/scriptcast_gui.py)
  linux/scriptcast.desktop
  linux/test_gui.py           GUI tests (fake core, real core)
  assets/icon.svg, AppIcon.icns, icon-256.png
  packaging/arch/PKGBUILD
  scripts/build-macos.sh, build-linux.sh, make-icons.py, ci-selftest.sh, next-version.sh
  install.sh
  examples/Sample Episode.txt
  .github/workflows/release.yml
```

## Build phases for Claude Code

Run one phase per Claude Code session, in order. Each phase ends when its checks pass; Claude Code then stops and tells you to commit and open a new session. Phases 1 to 6 are the Go core and can all be tested on Arch; Mac checks need the CI macOS runner or an agency Mac.

Put this in `CLAUDE.md` at the repo root:

```markdown
Read docs/PLAN.md and docs/PROGRESS.md before any work. Build exactly one phase per session; I start every session.
- Go: standard library only. `go vet` and `go test ./...` must pass before you stop.
- Secrets: stdin or keychain only. Never in argv, child-process env, logs, events or test fixtures.
- Every external API gets an httptest mock; base URLs are overridable by env var for tests.
- Swift: Swift 5 mode, no macros, macOS 14 target, must build with Command Line Tools only.
- Ask before adding a dependency or changing the CLI contract or event schema.

## End of every phase: stop and hand off (mandatory)
When the phase's "Done when" checks pass, or you are blocked and cannot make them pass:
1. Stop working. Never start the next phase in this session, even if context remains. If I ask you to, repeat the handoff line below instead.
2. Append one entry to docs/PROGRESS.md (create it if missing): date, phase, done or blocked, files changed, tests run with results, assumptions, PLAN.md edits.
3. Reply with a handoff: what changed, test results, the checks I must run myself (live accounts, Mac, KWallet), anything blocked.
4. End the reply with exactly one of these lines, numbers filled in:
   >>> Phase N complete. Commit, then start a NEW Claude Code session and paste the Phase N+1 prompt.
   >>> Phase N blocked: <reason>. Fix this, then start a NEW session to retry Phase N.

If the phase is too big to finish cleanly in one session, stop at a point where tests pass, record progress in docs/PROGRESS.md, and end with:
   >>> Phase N paused. Commit, then start a NEW session and paste the Phase N prompt to resume.
```

**Prompt for every phase:** Read docs/PLAN.md, CLAUDE.md and docs/PROGRESS.md. Implement Phase N only. Write the tests named in "Done when" first, make them pass, then stop and hand off as CLAUDE.md says.

- **Phase 0: repo.** Create `shtmthw/scriptcast`, export this doc as Markdown to `docs/PLAN.md`, add `CLAUDE.md`.
- **Phase 1: core skeleton.** Config, secrets (with fake backends for tests), events, CLI parsing, plus the `version`, `status`, `config` and `secret` commands.
  *Done when:* tests pass; `secret set` through stdin round-trips in the macOS Keychain and in KWallet on Arch; `ps` never shows a secret.
- **Phase 2: parser, chunker, MP3 joiner.**
  *Done when:* table tests cover header, no header, `---` inside the body, BOM, CRLF, Hindi danda splits; two ffmpeg-made MP3s join into one whose ffprobe duration equals the sum within 0.1 s.
- **Phase 3: ElevenLabs client.** Voices, models, quota, chunked TTS with stitching and retries. Confirm the verify rows for ElevenLabs.
  *Done when:* the mock checks that `previous_request_ids` holds at most 3 IDs, newest last, and none on `eleven_v3`; a live two-paragraph Hindi script produces one playable MP3.
- **Phase 4: Google OAuth and Drive.** Loopback PKCE, refresh, revoke, folder find/create, resumable upload, revision update, permissions. Confirm the Google verify rows.
  *Done when:* mock tests pass; two live runs with the same title leave one folder with two files and a second revision each; a revoked token produces `google_reauth`.
- **Phase 5: delivery.** Phone normalising, click-to-chat, Cloud API template, Drive invite email, SMTP.
  *Done when:* unit tests cover `+880…`, `00880…`, `017…` with and without a default country code; Meta's test number delivers the template to your phone.
- **Phase 6: pipeline.** `run`, `parse`, JSON events, batches, cancel.
  *Done when:* an end-to-end test against all mocks passes; SIGTERM during TTS exits within 2 s with an error event.
- **Phase 7: macOS app.** SwiftUI app and `build-macos.sh`.
  *Done when:* the CI macOS job builds it; on a Mac, a full run works from the GUI and Settings connects Google.
- **Phase 8: Arch app.** PySide6 GUI, `build-linux.sh`, `PKGBUILD`.
  *Done when:* `makepkg -si` installs it; it looks right under Breeze; KWallet holds the secrets; offscreen screenshots are saved in CI.
- **Phase 9: installer, releases, docs.** `install.sh`, `release.yml`, README and `docs/SETUP.md`.
  *Done when:* tag `v0.1.0` produces a release with four assets plus `SHA256SUMS`; the one-liner installs on a fresh macOS user account and on Arch.
- **Phase 10: hardening.** Fuzz the parser, walk the security checklist, and do a real agency run with a 10-minute Hindi script.
- **Phases 11 and 12: client folders.** The core, then the Client field in both apps. See "Client folders" below.

## Client folders (Phases 11 and 12)

Added 2026-12-08. **Approved by the owner:** the CLI and event-schema changes listed in this section. This covers CLAUDE.md's "ask before changing the CLI contract or event schema" for exactly these changes and nothing else.

Work on a branch `client-folders` made from `Development`. Merge it into `Development` only after Phase 12 passes. Between the two phases the apps can't run yet (the core requires `--client`, and the field arrives in Phase 12). Never tag a release from the branch.

### Drive layout

```text
<drive_parent_folder, or My Drive>/
└── <client>/                  private: never shared, never sent
    └── <title>/               the link sent to editors; shared by share_mode
        ├── <title>.mp3
        └── <title>.txt
```

### Rules

1. **Where the client comes from.** One "Client" field per run in each app, applying to every script in the run. CLI: `run --client NAME`, required for real runs and for `--dry-run`. A missing, blank or invalid name is a usage error: exit 2, a job-less error event with code `client_invalid`, and no network call, so nothing is spent.
2. **Normalising the name.** Trim it and collapse each run of whitespace into one space. Reject it if it is empty, holds any control character (including U+0085, U+2028 and U+2029), or is longer than 100 characters. Use the normalised form everywhere.
   - *Exact rule, as built in Phase 11 (`google.NormalizeClientName`; the apps must match it in Phase 12):* first reject text that is not valid UTF-8, and any control character (Unicode Cc, which covers U+0000–U+001F, U+007F and U+0080–U+009F, so U+0085 too) **except tab**, plus U+2028 and U+2029. Then split on Unicode white space (Go `unicode.IsSpace`: space, tab, U+00A0, U+1680, U+2000–U+200A, U+202F, U+205F, U+3000) and join the pieces with one ASCII space, which also trims. Reject an empty result, and one longer than 100 code points. So a tab collapses like a space, and a line break is refused.
3. **Which folder is a client folder.** A folder directly under the parent, not in the trash, carrying the Drive custom property `scriptcast_kind=client`. Use public `properties`, not `appProperties`, so the tag survives switching the OAuth client.
   - Match names case-insensitively after normalising (`strings.EqualFold`). The standard library has no Unicode NFC, so names that differ only by Unicode normalisation won't match. Note that in a code comment.
   - Several matches: use the oldest one and emit a warning.
   - No match: create the folder with the property.
   - A folder without the property is never a client folder, even if the name matches. That covers old top-level title folders and folders the user made by hand.
4. **Title folder.** Find or create it by exact name inside the client folder, as today. Files and revisions behave as today. The local MP3 still goes next to the script.
5. **Sharing.** Share permissions and Drive invites go on the title folder only. The client folder never gets a permission. The fake fails the test (records a violation) if one is ever created.
6. **When the client folder is looked up.** Once per run, right after the existing `connectDrive` check in the first job's parse step and before any voiceover, then cached. A failure there fails every job at parse with Google's error code. That costs no credits.
7. **Duplicate titles in one run.** If two scripts in a run have the same title (case-insensitive, after trimming), every one after the first fails at parse, before any credits. Message: `Another script in this run is also titled "<title>": both would use the folder <client>/<title> and the later one would replace the earlier one's files. Change one title: line, or run them separately.` Running the same title again in a *later* run still updates its folder, as today.
8. **Old folders.** Top-level `<title>` folders from before this change stay as they are; nothing moves them. When a run *creates* `<client>/<title>`, check whether a folder with that title sits directly under the parent. If one does, warn: `An older folder "<title>" exists outside any client; this run uses <client>/<title>, so the link is new.`

### Contract changes (edit "Core CLI contract" to match)

- `scriptcast run --client NAME [other flags] FILE…`. The apps pass `--client=<name>` (the `=` form), before `--`.
- New command: `scriptcast clients [--json]`. It lists the client folders under the parent.
  - Result data: `{"clients":[{"name":"Acme Media","id":"…","url":"https://drive.google.com/drive/folders/…"}]}`, sorted case-insensitively.
  - The list is paginated with `nextPageToken` and `pageSize` 100. The existing `search` reads only one page of 10, so add a paginated variant.
  - Google not connected: `google_not_connected`, exit 2. Expired token: `google_reauth`, exit 1.
- Result data of `run` gains `client` and `client_folder_id`.
  - `client` is the client folder's actual name. When the typed name matched with different case, it's the existing name.
  - A dry run sets `client` to the normalised name and leaves `client_folder_id` out.
  - These are new keys only. Older app builds ignore them.
- New error code: `client_invalid`.
- Also update in PLAN.md: the Drive step in "The flow of each step", the events list, and the result example. In README.md: "Command line" and the Drive description.

### Phase 11: core

Likely files: `internal/google/drive.go` and `publish.go`; `internal/google/googletest/googletest.go` and `query.go`; `internal/pipeline/pipeline.go`; `internal/events/events.go`; `cmd/scriptcast/run.go`, a new `cmd/scriptcast/clients.go`, and `app.go` (register the command and its help line). Also two small test-only changes so the apps' test hooks pass the flag:
- `macos/Sources/Snapshots.swift`: add `--client "Self Test"` to SelfTest's dry run.
- `linux/scriptcast_gui.py`: a `self.client` attribute, passed as `--client=…` when set. `linux/test_gui.py` sets it, and its expected argument lists include it.

What to build:
- In Drive: create folders with `properties`, a paginated folder listing, and `EnsureClientFolder(ctx, name, parent)` following rule 3. `PublishRequest` gains `Client`; `PublishResult` gains `ClientFolderID` and `ClientName`. Publish does client folder, then title folder, then uploads, then sharing (title folder only).
- In the Google fake: store `properties` on create and return them in listings. Support `properties has { key='…' and value='…' }` in the query parser. Record a violation if `permissions.create` targets a folder tagged `scriptcast_kind=client`.
- In the pipeline: add `Options.Client`, cache the client folder lookup (rule 6), add the duplicate-title guard (rule 7) and the old-folder warning (rule 8), and fill the result fields.

*Done when:*
- Table tests cover the name rules: spaces, tabs, case, control characters, U+0085, empty, 100 and 101 characters.
- Drive tests cover:
  - an exact match;
  - a match that differs in case (the existing folder is reused, with a log line);
  - no match (a folder is created with the property);
  - a same-named folder *without* the property (ignored, and a new client folder created);
  - two matches (the oldest is used, with a warning);
  - more than 10 clients (the listing paginates).
- An end-to-end test against all the fakes runs `--client "Acme Media"` with two scripts that have different titles. It produces `Parent/Acme Media/{T1,T2}/{.mp3,.txt}`, both links point at the title folders, and permissions and invites land only on title folders. A second run with `--client "  acme   media "` reuses the same client folder. With `drive_parent_folder` set, the client folder sits under it.
- CLI tests:
  - No `--client`, `--client=`, or `--client` with a control character gives exit 2 and `client_invalid`, with zero calls to the ElevenLabs and Google fakes. This holds for `--dry-run` too.
  - `clients --json` lists only tagged folders under the parent, sorted. Without Google it gives `google_not_connected`.
- The duplicate-title test: two scripts titled "Ep 5" in one run. The second fails at parse, the fake ElevenLabs sees exactly one text-to-speech job, and the exit code is 1.
- `go vet ./...`, `gofmt -l .` (empty) and `go test -race ./...` pass. The CI macOS self-test passes, and so do the Linux GUI tests with the real core.
- PLAN.md (contract, events, Drive step) and README are updated, and docs/PROGRESS.md has its entry.

### Phase 12: Client field in both apps

**macOS** (`AppState.swift`, `MainView.swift`, `Core.swift`, `Snapshots.swift`):
- State and types:
  - `@Published var client = ""` and `@Published var clients: [ClientFolder] = []`.
  - New types: `ClientFolder` (name, id, url) and `ClientsData` (clients).
  - `RunResult` gains `client: String?` and `clientFolderId: String?`.
- Main window: a "Client" section directly under Scripts.
  - A `TextField` (prompt "Client name, e.g. Acme Media") plus a `Menu` (chevron) listing `clients`. Picking one fills the field. The menu is disabled when the list is empty.
  - A caption under the field uses the same normalising and case-insensitive match as the core:
    - Empty: "The link goes to Drive folder <client> / <title>."
    - Matches an existing folder: "Existing client folder." If the case differs: "Uses the existing folder "Acme Media"."
    - No match, with the list loaded: "New client: this folder is created on the first run."
    - List not available (Google not connected, or the call failed): no caption about whether it exists.
- Run and Check are disabled while the normalised client is empty, with help text "Type the client name". The field is disabled while running.
- Run arguments add `--client=<client>` before `--`.
- The field keeps its value while the app is open. It is **not** saved across launches, so each session starts empty and a new client can't inherit the last one's name.
- `refreshClients()` runs `clients --json`:
  - on launch, when `status.connected.google` is true;
  - after Connect Google succeeds;
  - after each real (not dry) run.

  On failure, set `clients = []` and add a log line. No error banner.
- Result card: the heading shows "<client> / <title>".
- SelfTest: `clients --json` without Google gives exit 2 and `google_not_connected`. The dry run's result has `client == "Self Test"`.
- Snapshots: the demo state has client "Acme Media" and two suggestions. Check the main-window screenshot in the CI log.

**Linux** (`linux/scriptcast_gui.py`, `linux/test_gui.py`):
- An editable `QComboBox` filled from `clients --json`, with the same caption, the same rules for disabling Run and Check, `--client=` before `--`, the same refresh points, and no saving across launches. Replace Phase 11's `self.client` attribute with the widget.
- Tests: the fake core's `clients` answer fills the combo box. Run and Check are disabled when the field is empty or only spaces. The run arguments include `--client=Acme Media` before `--`. The real-core test passes with the field set.

*Done when:*
- Every CI job is green, and the screenshots show the Client field.
- Owner checks on a Mac with a real Drive:
  1. A run with a new client creates `Parent/<client>/<title>`.
  2. A second run with the client typed in different case reuses that folder.
  3. After the run, the client appears in the menu.
  4. The editor's link opens the title folder.
  5. Signed in as a different Google account, the client folder itself won't open.

**Prompt for each phase** (as usual): Read docs/PLAN.md, CLAUDE.md and docs/PROGRESS.md. Implement Phase N only. Write the tests named in "Done when" first, make them pass, then stop and hand off as CLAUDE.md says.

## Security checklist

Walk this list in Phase 10, and again before every release. Walked on Dec 8, 2026 (Phase 10); the evidence is in docs/PROGRESS.md.

- [x] Secrets move only through stdin or the keychain. They never appear in argv, child-process env, logs, events or crash output, and tokens are redacted from upstream error text. *(Both process spawners filter `SCRIPTCAST_SECRET_*`; the GUIs write secrets to stdin, tested in `linux/test_gui.py`; the build scripts pass the Google client in a deleted generated file, not argv; redaction tests for ElevenLabs, Google, WhatsApp and SMTP.)*
- [x] OAuth uses PKCE S256, a random `state` compared in constant time, a listener bound to `127.0.0.1` only, a single use, and a 5-minute timeout. *(Phase 4 tests.)*
- [x] `drive.file` is the default scope; full Drive access only behind an explicit toggle. *(`drive_full_access` defaults to false; a warning when it is on but the token lacks the scope.)*
- [x] Sharing grants the least access: viewer per email; link sharing only when a WhatsApp recipient needs it. The GUI shows which sharing was applied. *(`result.sharing`, including Drive invites, is shown in both apps.)*
- [x] Release downloads are checked against `SHA256SUMS`; the installer lives in `main()`; nothing pipes into `sudo bash`; `sudo` is used only for pacman. *(A tampered checksum installs nothing; tested here and in CI.)*
- [x] The Google client secret is injected at build time from CI secrets and never committed, even though Google treats desktop-app secrets as non-confidential. *(Repository secrets `SCRIPTCAST_GOOGLE_CLIENT_ID/SECRET`; the generated file is in `.gitignore` and removed by a trap; `git grep` finds no secret-shaped strings.)*
- [x] Config and fallback secrets file are 0600 in 0700 directories; the plaintext fallback shows a warning. *(Phase 1 tests; both apps show the banner with the KWallet hint.)*
- [x] Every HTTP client has timeouts, uses TLS, and never sets `InsecureSkipVerify`. *(Three clients, all with dial, TLS, header and overall timeouts and TLS 1.2 minimum; plain http only to loopback for tests; SMTP requires STARTTLS or port 465 except to loopback and checks certificates.)*
- [x] Scripts over 1 MB are refused. Titles are sanitised for local file names (`/`, NUL); Drive names keep the raw title. *(`SafeFileName`; fuzzing added: a non-UTF-8 file name can no longer become a title.)*
- [x] Least-privilege credentials: an ElevenLabs key limited to TTS, voices and user read; a WhatsApp token from a system user with messaging permission only. *(Documented in docs/SETUP.md; enforced by the accounts, not the code.)*

## Risks and open decisions

The biggest schedule risk is outside the code: Google app publishing and Meta business setup can each take days. Start both on day one.

| Risk | Effect | Mitigation |
|---|---|---|
| Google Cloud app stays in Testing | Drive disconnects every 7 days | Fill in branding and publish early; until then, a clear "Reconnect Google" prompt |
| Meta business setup, number or template approval is slow | No automatic WhatsApp | Click-to-chat is the default and needs nothing |
| App is unsigned | A browser-downloaded zip is blocked by Gatekeeper | Install only through the one-liner; Developer ID later if needed |
| Swift only compiles on macOS | Swift bugs surface late | CI macOS job on every push; keep Swift thin |
| Reruns of the same script | Credits spent twice | Open decision: cache by hash of text, voice and model, and reuse the local MP3 |
| ElevenLabs or Meta API changes | Calls break | Base URLs and API version in config; verify rows checked in their phase |

### Open decisions for you

- Final app name ("Scriptcast" is a placeholder).
- Whose Google Cloud and Meta accounts: yours or the agency's. Agency-owned keeps working if you move on, and it is their data.
- Default country code: set `880` out of the box, or leave it empty and require it in Settings.
- Should files go to a Shared Drive the whole team sees? The core sends `supportsAllDrives=true` everywhere (required for shared-drive items), but Google's docs do not say `drive.file` reaches shared-drive folders the app did not create. **verify live** with `SCRIPTCAST_LIVE_DRIVE_PARENT` set to a shared-drive folder before choosing this.
- Rerun cache: build it in v1 or later.

## Sources

- [ElevenLabs: models](https://elevenlabs.io/docs/models)
- [ElevenLabs: Create speech (TTS reference)](https://elevenlabs.io/docs/api-reference/text-to-speech/convert)
- [ElevenLabs: Stitching multiple requests](https://elevenlabs.io/docs/eleven-api/guides/how-to/text-to-speech/request-stitching)
- [Google: OAuth production readiness](https://developers.google.com/identity/protocols/oauth2/production-readiness/overview)
- [Google: Drive API scopes](https://developers.google.com/drive/about-auth)
- [Google: OAuth 2.0 for desktop apps](https://developers.google.com/identity/protocols/oauth2/native-app)
- [Google: Drive upload file data](https://developers.google.com/workspace/drive/api/guides/manage-uploads)
- [Google: Drive shared drives support](https://developers.google.com/workspace/drive/api/guides/enable-shareddrives)
- [Meta: Sending messages](https://developers.facebook.com/documentation/business-messaging/whatsapp/messages/send-messages)
- [Meta: WhatsApp Cloud API error codes](https://developers.facebook.com/documentation/business-messaging/whatsapp/support/error-codes)
- [Meta: WhatsApp template fundamentals](https://developers.facebook.com/documentation/business-messaging/whatsapp/templates/overview)
- [Meta: WhatsApp pricing](https://developers.facebook.com/documentation/business-messaging/whatsapp/pricing)
- [Arch wiki: KDE Wallet](https://wiki.archlinux.org/title/KDE_Wallet)
