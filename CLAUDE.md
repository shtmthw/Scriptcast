# Scriptcast: rules for Claude Code

Read docs/PLAN.md and docs/PROGRESS.md before any work. Build exactly one phase per session; I start every session.
- Go: standard library only. `go vet` and `go test ./...` must pass before you stop.
- Secrets: stdin or keychain only. Never in argv, child-process env, logs, events or test fixtures.
- Every external API gets an httptest mock; base URLs are overridable by env var for tests.
- Swift: Swift 5 mode, no macros, macOS 14 target, must build with Command Line Tools only.
- Ask before adding a dependency or changing the CLI contract or event schema.

## End of every phase: stop and hand off (optional, avoid this if you are told to do so)
When the phase's "Done when" checks pass, or you are blocked and cannot make them pass:
1. Stop working. Never start the next phase in this session, even if context remains. If I ask you to, repeat the handoff line below instead.
2. Append one entry to docs/PROGRESS.md (create it if missing): date, phase, done or blocked, files changed, tests run with results, assumptions, PLAN.md edits.
3. Reply with a handoff: what changed, test results, the checks I must run myself (live accounts, Mac, KWallet), anything blocked.
4. End the reply with exactly one of these lines, numbers filled in:
   >>> Phase N complete. Commit, then start a NEW Claude Code session and paste the Phase N+1 prompt.
   >>> Phase N blocked: <reason>. Fix this, then start a NEW session to retry Phase N.

If the phase is too big to finish cleanly in one session, stop at a point where tests pass, record progress in docs/PROGRESS.md, and end with:
   >>> Phase N paused. Commit, then start a NEW session and paste the Phase N prompt to resume.
