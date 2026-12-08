# Scriptcast setup for the agency

Do this once. Editors then only install the app and connect their accounts in Settings. Start the Google and Meta parts early: Google app publishing and Meta business setup can each take days.

## 1. Google Drive: an OAuth client

Scriptcast signs in to Google as an installed desktop app (loopback redirect with PKCE). Each install needs a Google Cloud OAuth client of type **Desktop app**.

1. In the [Google Cloud console](https://console.cloud.google.com/), create a project, for example "Scriptcast".
2. **APIs & Services → Library**: enable the **Google Drive API**.
3. **Google Auth Platform → Branding**: app name "Scriptcast", a support email and a developer contact.
4. **Audience**: choose External (or Internal, if every editor is in the agency's Google Workspace).
5. **Data access**: add the scope `https://www.googleapis.com/auth/drive.file`. It lets Scriptcast see only the folders and files it creates, and it is non-sensitive, so Google asks for no verification.
6. **Publish the app** (Audience → Publish app). While the app is in Testing, refresh tokens expire 7 days after consent and only listed test users (at most 100) can sign in; Scriptcast then says "Google connection expired, reconnect in Settings" every week.
7. **Clients → Create client → Desktop app**, name it "Scriptcast desktop", and download the JSON.

Then choose how editors get the client:

- **Built into releases (agency default):** in the GitHub repository, **Settings → Secrets and variables → Actions**, add `SCRIPTCAST_GOOGLE_CLIENT_ID` and `SCRIPTCAST_GOOGLE_CLIENT_SECRET` from the JSON. Release builds bake them in; they are never committed. Google treats desktop-app secrets as non-confidential, but keep them out of the repository anyway. Set on Dec 8, 2026 (client `876186715551-q1uee0mitcsntgq6oqfub7p848okqteu.apps.googleusercontent.com`), first shipped in v0.1.2; earlier releases have no built-in client. To set or rotate them from the downloaded JSON without the values touching a command line: `jq -j .installed.client_id client_secret.json | gh secret set SCRIPTCAST_GOOGLE_CLIENT_ID` and `jq -j .installed.client_secret client_secret.json | gh secret set SCRIPTCAST_GOOGLE_CLIENT_SECRET`, then merge into `main`.
- **Imported:** each editor uses **Settings → Accounts → Import client_secret.json…** (or `scriptcast auth google --client-json client_secret.json`).

The "Full Drive access" toggle switches to the `drive` scope, which is restricted: for use beyond your own test users, Google requires verification. Leave it off unless Scriptcast must write into folders people made by hand.

Shared drives: Scriptcast sends `supportsAllDrives=true` everywhere, but Google's docs do not say whether `drive.file` reaches a shared-drive folder the app did not create. Before relying on it, run the live test with `SCRIPTCAST_LIVE_DRIVE_PARENT` set to a shared-drive folder ID (see "Live checks" below).

## 2. ElevenLabs: an API key

In ElevenLabs, **Developers → API Keys → Create**, restricted to:

- Text to Speech: access
- Voices: read
- User: read (for the credits line; without it Scriptcast just hides credits)

Paste it in **Settings → Accounts** and press **Test the key**, or `printf '%s' "$KEY" | scriptcast secret set elevenlabs_api_key`.

## 3. WhatsApp

**Click-to-chat (default)** needs nothing: Scriptcast opens WhatsApp (the macOS app, or WhatsApp Web on Linux) with the message typed, and the editor presses Send.

**Automatic (WhatsApp Cloud API)** sends an approved template message with no click:

1. A [Meta Business account](https://business.facebook.com/) and, at [developers.facebook.com](https://developers.facebook.com/), an app of type Business with the **WhatsApp** product added.
2. **WhatsApp → API Setup** shows a free test phone number and its **Phone number ID**. Add your own number to the test number's recipient list (Meta sends a code to confirm it).
3. A permanent token: **Business settings → Users → System users → Add**, give the system user the app and the WhatsApp account, then **Generate new token** with expiry "Never" and the permission `whatsapp_business_messaging` (add `whatsapp_business_management` to manage templates from the API). The token on the App Dashboard is short-lived; don't use it.
4. A template: **WhatsApp Manager → Message templates → Create**. Category **Utility**, name `voiceover_ready`, language **English (en)**, body:

   ```text
   The voiceover for {{1}} is ready. Open the folder: {{2}}
   ```

   `{{1}}` is the title and `{{2}}` the folder link. Wait for "Approved".
5. In Scriptcast **Settings → WhatsApp**: Mode **Automatic**, the Phone number ID, the token (Save), template `voiceover_ready`, language `en`, Graph API version `v26.0`. Press **Save**, then **Send test** to your number.

To check the token and number before the template is approved, set the template to `hello_world` and the language to `en_US`: every account has this sample, and Scriptcast sends it with no variables.

For real use, add and verify the agency's own business number in WhatsApp Manager. Template messages are billed per delivered message; check Meta's rate card for Bangladesh before switching Automatic on.

## 4. Email

**Drive share invite (default)** needs nothing: Google emails each recipient an invite to the folder with the message.

**SMTP** sends a plain email from your own address instead:

- Gmail: turn on 2-Step Verification, create an [app password](https://myaccount.google.com/apppasswords), then host `smtp.gmail.com`, port `587`, user your Gmail address, password the app password, From `Agency <you@gmail.com>`.
- Microsoft 365: an admin must allow SMTP AUTH for the mailbox; host `smtp.office365.com`, port `587`.

Port 465 uses TLS from the start; any other port must offer STARTTLS. Scriptcast refuses to send the password unencrypted.

## 5. Settings every editor checks

- **General → Default country code**: `880` for Bangladesh, so numbers like `01712345678` work. Numbers written with `+880…` or `00880…` never need it.
- **General → Sharing**: Automatic shares with each email address as a viewer, and turns on "anyone with the link" only when a WhatsApp recipient needs it.
- **Arch Linux with KDE Plasma:** System Settings → KDE Wallet → turn on **Use KWallet for the Secret Service interface**, then log out and in. Without it, Scriptcast keeps keys in a 0600 file and shows a warning.

## 6. Releases

- **Automatic, on every merge into `main`:** once every CI job passes, CI publishes the next patch version: the highest `vX.Y.Z` tag plus one (`v0.1.0` first, then `v0.1.1`, `v0.1.2`, …). It builds `Scriptcast-macos.zip`, `scriptcast-darwin-universal.tar.gz`, `scriptcast-linux-amd64.tar.gz`, `scriptcast-linux-arm64.tar.gz` and `SHA256SUMS`, publishes them as the latest release, then runs the one-line installer to check it installs that version. The release notes list the changes since the previous release.
- **Update an installed copy:** run the one-line install command again. It installs the latest release over the old one (quitting the macOS app first) and prints `Updated … (was scriptcast vX.Y.Z …)`. Settings and keys are kept.
- **New minor or major version:** `git tag v0.2.0 && git push origin v0.2.0` publishes v0.2.0; the next merge into `main` releases v0.2.1.
- **Draft (private):** GitHub → Actions → ci-and-release → Run workflow, tick `draft_release` (leave the tag empty for the next version). It builds every asset into a draft release that only the repository owner sees. A later merge into `main` that picks the same version publishes that draft with fresh assets.
- Merges that land while a release is running wait for it; if several are waiting, only the newest runs, and its release includes them all.
- The Arch `PKGBUILD` is versioned by hand (`pkgver`); set it to a published release and run `updpkgsums` before publishing it to the AUR.

## 7. Live checks

These use real accounts, so they run only when you ask:

```sh
SCRIPTCAST_LIVE_ELEVENLABS=1 go test ./internal/eleven -run Live -v      # about 200 credits
SCRIPTCAST_LIVE_GOOGLE=1 go test ./internal/google -run TestLiveTwoRunsSameTitle -v
SCRIPTCAST_LIVE_GOOGLE=1 SCRIPTCAST_LIVE_GOOGLE_REVOKE=1 go test ./internal/google -run TestLiveRevokedTokenGivesReauth -v
SCRIPTCAST_LIVE_WHATSAPP_TO=+8801XXXXXXXXX go test ./internal/deliver -run Live -v
SCRIPTCAST_LIVE_SECRETS=1 go test ./internal/secrets -run Live -v        # Keychain or KWallet round trip
```
