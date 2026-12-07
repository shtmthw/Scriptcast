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
