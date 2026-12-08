# Three-minute demo script

A timed run-through that shows all five capabilities, then how the agent behaves when the LLM fails. Every step uses real data and real tools; nothing is pre-recorded or mocked in the UI.

**Before recording** (2 minutes):

- Run `pwsh scripts/predemo.ps1` (or check `/healthz` by hand). It must print all `OK`.
- Sign in with the demo account, then open *Settings → Reset demo profile* for a clean, repeatable state.
- *Settings → Failure lab → Off*. Use Light or Dark theme, browser at 100% zoom, a window about 1440 px wide, and notifications muted.
- Keep two tabs ready: the app, and the repo on GitHub (for the last 10 seconds).

| Time | Show | Say (one line) |
|---|---|---|
| **0:00–0:20** | Overview → *My Skills*. Paste the CV line `6 years of Go and PostgreSQL; 2 years of React` into *Import*, then *Detect skills*. | "Skill DNA: self-reported levels, and an import that matches the skill graph in Go, with evidence and no AI. Nothing is saved until I confirm." |
| **0:20–0:45** | *Skill Intelligence*: the radar and coverage. Raise **Go Web Services** to *Expert* and watch coverage and the radar update. | "Gap analysis is deterministic Go over the official taxonomy plus curated prerequisites. Edits recalculate instantly." |
| **0:45–1:10** | *Learning Roadmap* → *Generate*. Open step 1 and point at its objectives, hours, rubric and the *Waiting for: Golang* labels on later steps. Click *Calendar (.ics)*. | "A dependency-ordered path. Prerequisites gate the order, every milestone has a rubric assignment, and it exports to your calendar at your weekly pace." |
| **1:10–1:40** | *AI Mentor*: "Give me a coding challenge for my next step". Point at the live progress lines, then open the **Timeline** under the reply. | "One bounded tool-calling agent. You see its real steps as they happen, and afterwards a timeline of every model call and tool." |
| **1:35–1:40** | *Learning Library*: point at the curated references for milestone 1 and the saved **AI study guide** ("links only from our checked list"). | "For every milestone, vetted tutorials and docs, plus a study guide the AI writes from them, saved for later." |
| **1:40–2:05** | Paste a solution in a ``` block (e.g. the word-frequency program), then submit. Ask "Mark it complete". | "It evaluates against the rubric, and the app, not the model, decides pass at 70. It can only complete a step after a passing evaluation." |
| **2:05–2:25** | Ask "My priorities changed, replan my roadmap". Show the **Needs your approval** card → *Approve* → *Open roadmap* → v2 with kept / added / dropped. | "Destructive changes are proposals; I approve them. Replanning creates a new version and carries finished work forward." |
| **2:25–2:50** | *Settings → Failure lab → Fails mid-loop* → *Apply*. Ask the mentor "What am I missing?" again. Show the **Fallback** label, the notice, and the red span in the timeline. | "When the LLM fails, here mid-conversation after a tool already ran, it says so, keeps what ran, never re-runs it, and answers deterministically. Six failure modes, all scripted in an eval suite." |
| **2:50–3:00** | GitHub: green CI badge and run summary with the agent scorecard, then `docs/AGENT_EVAL.md`. | "Race-tested Go, staticcheck clean, and 18 adversarial agent scenarios that run with no API key." |

**If something goes wrong live:** the app keeps working with no LLM at all. Switch the Failure lab to *Provider down* and every flow above still runs, clearly labelled as fallback.

## Pre-submission checklist

- [ ] `REQUIRE_DB=1 go test ./...`, `go vet ./...` and `staticcheck ./...` pass; the CI run on `main` is green.
- [ ] `go run ./cmd/agenteval -md docs/AGENT_EVAL.md` shows every scenario passing, and the file is committed.
- [ ] `scripts/verify-worklog.ps1` passes (every `Dn` has a commit trailer; all hashes resolve).
- [ ] `.agent-logs/` is re-exported after the last session and scanned for paths, emails, IDs and secrets.
- [ ] `git grep` finds no `.env` value; `.env` is not tracked.
- [ ] The production URL serves `/healthz` → `ok`; Auth0 login works there with the demo account.
- [ ] The demo video is at most 3:00, shows all five capabilities and one LLM failure, and has audible narration.
- [ ] The README *Submission* section has the repository URL and the video link.
