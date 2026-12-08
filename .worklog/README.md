# Work log

Record the decisions that shaped your solution, and why you made them. Pick real choices you had to weigh, not every small step. Judges and reviewers read this alongside your code, demo and agent files. Keep it short: a few lines per field is enough. Don't put your name or other personal details in this file. Decisions are linked to commits by `Decision: Dn` trailers (check with `scripts/verify-worklog.ps1`).

## About your build

| | |
|---|---|
| Stack you built in | Go |
| Interface (API, CLI, UI, other) | Server-rendered web UI (Templ + HTMX) plus a small JSON API (`/api/v1/*`); Auth0 sign-in from day 2 |
| Coding agent(s) and model(s) | GitHub Copilot (VS Code Agent Mode) – Claude |
| LLM used in the agent feature | Any OpenAI-compatible or Anthropic model, chosen in Settings (live: Gemini 3.5 Flash-Lite → Claude Sonnet → gateway auto model); a labelled deterministic fallback when none works. |
| Extensions built, if any | Learning Library (curated references + cached AI study guides); Failure lab (6 LLM failure modes); adversarial agent eval suite; approval for destructive agent actions; per-turn trace timeline; live progress streaming (SSE); CV / go.mod / package.json skill import; SVG skill radar; Markdown and iCalendar export; read-only share links; versioned roadmaps with change summaries; rubric evaluation with heuristic fallback; dependency map; JSON API; CI with race detector |

## Decisions

### D1. Go modular monolith with server-rendered Templ + HTMX UI

- **When / area / context:** day 1 · architecture, interface. A full-stack Go app, demoable in 3 minutes, built in five days by one person in an unfamiliar stack.
- **Options / choice / why / agent:** (a) Go API + JS SPA; (b) monolith with `html/template`; (c) **chosen**: monolith with chi, Templ and HTMX; `internal/<domain>` holds logic with no HTTP imports, `internal/web` is the only presentation layer. Nearly all code stays Go, Templ is type-checked, HTMX needs no build pipeline; trade-off: a `templ generate` step and generated files in git. My prompt prescribed the stack; the agent verified current versions (chi v5.5, templ v0.3.1118, pgx v5.13) and proposed the layout. Commits: `22e6fd1`

### D2. PostgreSQL via pgx with a small embedded migration runner

- **When / area / context:** day 1 · data, tooling. Schema must be versioned, applied at startup and in tests, and shipped inside the binary.
- **Options / choice / why / agent:** golang-migrate; goose; **chosen**: an ~80-line runner over `embed.FS` + `schema_migrations` (lexical order, one transaction per file, `pg_advisory_xact_lock`). Forward-only is enough for an MVP and avoids a large driver tree; trade-off: no down-migrations. The agent checked in pgx's source that argument-less `Exec` runs a multi-statement file in one call. Commits: `22e6fd1`

### D3. Taxonomy parents stay categories; prerequisites are a separate curated edge set

- **When / area / context:** day 1 · data, skill graph. `skills.json` only has `parent_id`, a category (PostgreSQL → SQL, but also Kotlin → Android); ordering needs "learn X before Y", and demo goals need a few missing skills.
- **Options / choice / why / agent:** (a) treat `parent_id` as prerequisite (wrong orderings); (b) LLM infers prerequisites (non-deterministic); (c) **chosen**: official rows imported unchanged, plus a curated `seeds/taxonomy.json` with prerequisite edges and extension skills (IDs ≥ 10000, `source='extension'`). A pure `skills.Graph` validates duplicates, unknown parents and cycles before a single-transaction import. Trade-off: the edge set is partial, which the UI states. The agent checked `skills.json` for problems (none) and drafted the edges. Commits: `592bfb1`

### D4. Cookie-bound anonymous profiles instead of accounts; every query is owner-scoped

- **When / area / context:** day 1 · architecture, security. The app is multi-user, but sign-up adds nothing to the five capabilities and the demo must start in one click.
- **Options / choice / why / agent:** (a) one hard-coded user; (b) password/OAuth accounts; (c) **chosen**: a server-created profile bound to an HMAC-signed HttpOnly cookie. Every store method takes `userID` from the verified cookie and filters by it; URL IDs are never trusted alone. Real isolation, no credentials; trade-off: losing the cookie loses the profile (replaced by D13). The agent proposed it and wrote cross-user ownership tests. Commits: `7abd837`

### D5. Deterministic gap analysis with implied prerequisite gaps; goals are editable copies of templates

- **When / area / context:** day 1 · domain logic. Gaps must start from the graph, be explainable and update instantly when requirements change.
- **Options / choice / why / agent:** (a) LLM decides; (b) explicit requirements only; (c) **chosen**: pure `gaps.Analyze` over explicit requirements plus "implied" gaps for unmet transitive prerequisites (target Basic). Demo goals in `seeds/goals.json` are read-only templates copied into user-owned, editable goals. Deterministic and testable, so the LLM explains facts instead of inventing them; trade-off: templates are my curated definitions, as the UI says. The agent proposed implied gaps and the coverage metric (Σ min(current,target) / Σ target). Commits: `7abd837`

### D6. Roadmaps are immutable versions; replanning carries progress forward by skill

- **When / area / context:** day 1 · data, domain logic. Goal changes must recalculate the roadmap without losing finished work or history.
- **Options / choice / why / agent:** (a) edit in place; (b) regenerate from scratch; (c) **chosen**: each plan is a new `learning_paths` version (old one `superseded`, one active per user via a partial unique index). A pure planner topologically sorts gaps; on replan, steps match by skill, a completion is kept if old target ≥ new target, carried steps keep their content (`carried_from`), and a `change_summary` (kept/added/dropped/carried) is shown. Auditable, nothing lost; trade-off: more rows. The agent proposed skill matching and the target rule. Commits: `b8a12e1`

### D7. Explicit progress state machine with prerequisite gating and idempotent transitions

- **When / area / context:** day 1 · domain logic, data. Progress changes come from the UI, the agent and evaluations; retries must not corrupt state, and no model may complete a step on its own say-so.
- **Options / choice / why / agent:** (a) a free-form status column; (b) **chosen**: a transition table in Go with expected-status checks, prerequisite gating and an append-only `progress_events` log. A repeated transition is a no-op, a stale one a conflict; completion only *suggests* a level increase that the user must accept (`source='milestone'`). Same rules for UI and agent; trade-off: one extra click. The agent drafted the table and the "suggest, don't write" rule. Commits: `b8a12e1`

### D8. One bounded tool-calling agent over typed Go tools; the session decides identity

- **When / area / context:** day 1 · agent setup. The agent must change the experience and use tools safely; the model must never touch SQL, other users' data or internal state.
- **Options / choice / why / agent:** (a) prompt-only chatbot; (b) several specialised agents; (c) **chosen**: one mentor loop over six typed tools built with generic `newTool[In, Out]` (strict decoding, unknown fields rejected, `Validate()`), calling the same services as the UI. The user ID comes from the session, the loop stops at `AGENT_MAX_TOOL_CALLS`, every call is saved in `agent_runs` and shown, and `update_progress` may only complete a step with a passed evaluation. Easy to test and explain; trade-off: the model can only do what tools expose. My prompt required one agent and named the tools; the agent designed the wrapper and the guard. Commits: `903fc9d`

### D9. Provider-agnostic LLM interface with bounded retries and a deterministic fallback that is clearly labelled

- **When / area / context:** day 1 · agent setup, failure handling. The app must work with no key, survive timeouts, 429s, 5xx and invalid output, and never present simulated output as AI.
- **Options / choice / why / agent:** (a) one vendor SDK; (b) **chosen**: an `llm.Provider` interface, an OpenAI-compatible adapter that classifies errors and retries only transient ones (honouring `Retry-After`, dropping `response_format` if rejected), and a turn budget. On failure before any tool ran, a keyword intent router calls the same tools and writes a templated answer; after a mid-loop failure, executed tools are reported, not re-run. Replies store `mode = llm | fallback` with a badge and reason. Trade-off: fallback understands fixed intents only. The agent proposed the no-re-run rule and the outage switch. Commits: `903fc9d`

### D10. Rubric-based assignment evaluation: validated LLM review, heuristic fallback, app-owned pass rule

- **When / area / context:** day 1 · agent setup, domain logic. Reviews of pasted work must be structured and safe to store, and a model alone must not complete milestones. Running user code is out of scope.
- **Options / choice / why / agent:** (a) free-text review; (b) sandboxed execution; (c) **chosen**: strict JSON against the step rubric (`score, strengths, issues, recommendations, next_action`, bounded lengths), with a keyword-evidence heuristic as fallback. The app recomputes `passed = score ≥ 70`, identical resubmissions (SHA-256) return the stored result, and a pass only *enables* completion. Labels: "AI review" or "Heuristic check — code not executed". The agent proposed the server-side pass rule and hash dedupe. Commits: `903fc9d`

### D11. Server-rendered pages with HTMX fragment swaps; one handler set serves full pages and partials

- **When / area / context:** day 1 · interface. Seven sections with many small interactions; the UI must stay in Go and every button must work.
- **Options / choice / why / agent:** (a) JSON API + JS views; (b) full reloads; (c) **chosen**: Templ components rendered as pages or HTMX fragments (by `HX-Request`), mutations returning the component plus an `HX-Trigger` toast. Real `<form method="post">` elements work without JS; strict CSP (`script-src 'self'`) and Go 1.25 `http.CrossOriginProtection` for CSRF. One rendering path, no client state; trade-off: a round trip per action. The agent chose progressive enhancement after checking the API exists in the installed Go. Commits: `e6a7a26`

### D12. Fresh repository history; starter docs kept under `docs/`

- **When / area / context:** day 1 · tooling, repository. I worked in a clone of the starter, but the rules require my own repository with the first commit after kick-off.
- **Options / choice / why / agent:** (a) commit on upstream history; (b) a new folder; (c) **chosen by me** when the agent asked: re-initialise git in place (old `.git` moved aside) and import the kit unchanged as the first commit; later the starter README and `STACK_TIERS.md` moved to `docs/`. Clean, auditable history; trade-off: no upstream link. The agent noticed the upstream remote and asked instead of committing. Commits: `195242c`, `f3c7356`. Looking back: same choice.

### D13. Auth0 sign-in with server-side sessions; identity is (iss, sub)

- **When / area:** day 2 · security, architecture
- **Context:** day 2 turns the cookie-bound profiles of D4 into real multi-user accounts. Secrets must stay on the server, and every existing core flow must keep working unchanged.
- **Options considered:** (a) Auth0 SDK for SPAs with tokens in the browser; (b) the existing signed user-ID cookie plus an OIDC login; (c) Authorization Code + PKCE on the server (go-oidc + x/oauth2), an opaque random session token in an HttpOnly cookie, and only its HMAC stored in `auth_sessions`.
- **Choice:** (c). State, nonce and the PKCE verifier are stored server-side, single-use and bound to the browser by a short-lived cookie. The ID token's signature, issuer, audience, expiry and nonce are checked, then all tokens are discarded. Profiles are linked through `user_identities (issuer, subject)`, never by email. The avatar is the provider's photo (Google, GitHub), then Gravatar for a verified email, then initials; only those image hosts are in the CSP. Sessions have an idle timeout and an absolute one, the token is rotated on login, and logout revokes the row and calls Auth0 `/v2/logout`. All pages need a session; the API returns 401.
- **Why:** sessions can be revoked and nothing usable leaks from the database or the browser. Domain stores already filter by `userID`, so isolation comes for free. Trade-off: a database read per request, and one new dependency (go-oidc).
- **Agent's role:** the agent tested the whole flow against an in-process fake OIDC provider (bad nonce, audience, issuer, expiry, replayed state, cancelled login, open-redirect `next`).
- **Commits:** see `Decision: D13` trailers

### D14. Old profiles stay unlinked; demo accounts are opt-in Auth0 users

- **When / area:** day 2 · data, migration
- **Context:** the database already held anonymous cookie profiles and demo profiles. The demo must keep working, but must never be handed to a real account by mistake.
- **Options considered:** (a) assign old profiles to whoever signs in first; (b) delete them; (c) leave them in place without an identity, so no account can reach them.
- **Choice:** (c), using an additive migration (004) that changes no rows. A first sign-in creates a new, empty profile. Accounts listed in `DEMO_ACCOUNTS` (verified email or exact `auth0|id`) instead get the synthetic demo profile. "Reset demo" links a fresh copy and keeps the old one. Anonymous `/demo` and `/start` exist only when no identity provider is configured (development).
- **Why:** no data is lost or misassigned. Trade-off: pre-day-2 anonymous profiles cannot be claimed.
- **Agent's role:** the agent proposed linking demo accounts by verified email or subject, and the archive-on-reset rule.
- **Commits:** see `Decision: D14` trailers

### D15. One instance for localhost and the HTTPS proxy; strict production config

- **When / area:** day 2 · deployment, security
- **Context:** the same container must serve `http://localhost:8080` and the public HTTPS domain behind nginx over Tailscale. OAuth callbacks, cookies and redirects all depend on the origin the browser used.
- **Options considered:** (a) always trust `X-Forwarded-*`; (b) hard-code the public domain; (c) an allow-list of origins (`APP_BASE_URL`, `APP_ALLOWED_ORIGINS`), with forwarded headers honoured only from `TRUSTED_PROXIES`.
- **Choice:** (c). The callback and logout URLs follow the request's allowed origin. With `APP_ENV=production` startup fails without Auth0, a 32+ character `SESSION_SECRET`, an https base URL and Secure cookies. Production also redirects unknown origins to the canonical URL, sends HSTS, rate-limits sign-in per IP and LLM calls per user, logs JSON, and shows generic error pages. The health check hides config, and the container runs as non-root on a read-only filesystem with a `healthcheck` subcommand.
- **Why:** spoofed headers from untrusted peers are ignored, and a misconfigured deploy fails loudly instead of silently running insecure. Trade-off: every origin must also be registered in Auth0, and the in-memory rate limiter is per instance.
- **Agent's role:** the agent probed the live proxy first (Tailscale peer, `X-Forwarded-Proto: https`) and found Docker Desktop reports host traffic as the bridge gateway.
- **Commits:** see `Decision: D15` trailers

### D16. One token-based theme system rendered by the server: Light, Dark and System

- **When / area / context:** day 3 · interface, accessibility. Every page was hard-wired to dark; users need Light, Dark and System modes that persist per account and don't flash on load, under a CSP without inline scripts or styles.
- **Options considered:** (a) a second stylesheet for light mode; (b) a JS snippet in `<head>` reading `localStorage` (blocked by the CSP and can flash); (c) one stylesheet of tokens using CSS `light-dark()`, with the server writing `<html data-theme>` from `users.theme`.
- **Choice / why / agent:** (c). `system` maps to `color-scheme: light dark`, so the OS decides with no script. The sidebar, Settings and sign-in switch posts `/theme` (saved to the profile, or a cookie when signed out). Components use only tokens; also a CSS-only mobile menu, skip link, focus styles and content-hashed asset URLs. One source of truth, no flash, no CSP exception, core flows untouched; `light-dark()` needs a 2024+ browser. The agent checked every page in both themes and at 390 px, fixing a mobile overflow and stale cached CSS. Commits: `Decision: D16` trailers.

### D17. Gemini compatibility: thought signatures, model fallback chain, Markdown replies

- **When / area / context:** day 3 · agent setup, failure handling. With a real Gemini key every reply was a fallback: the model returned 503 "high demand", and tool loops then failed with HTTP 400 because Gemini's per-call `thought_signature` wasn't echoed back.
- **Options / choice / why / agent:** (a) drop tools for Gemini; (b) a Gemini-only adapter; (c) **chosen**: keep the OpenAI-compatible adapter, echo each call's opaque `extra_content`, and add `LLM_FALLBACK_MODELS` (transient errors only, one retry each). Replies name the model, render via an escaping Markdown renderer, and the chat shows an animated "thinking" bubble. Core capabilities and the fallback label are unchanged. The agent traced the cause from the logs and Gemini's raw response. Commits: `Decision: D17`.

### D18. Submissions follow their assignment across roadmap versions; one type scale

- **When / area / context:** day 3 · data, interface. A user's solution "disappeared" after an evaluation: the editor was empty, the code was never shown, and after a replan (new step rows) the evaluations and the "passed" guard were attached to the superseded step.
- **Options / choice / why / agent:** (a) copy submissions on replan; (b) **chosen**: a recursive `carried_from` lineage query that follows a step back while its assignment JSON is identical, so history is never duplicated or moved. Evaluations now return their submission, shown under the score and pre-filled for revision. CSS sizes moved to `--fs-*` tokens on a 16px base. The agent traced it to the replan model and checked 7 pages × 3 widths × 2 themes for overflow and text < 12px. Commits: `Decision: D18`.

### D19. Failure lab: six simulated LLM failures that run the real error path

- **When / area / context:** day 3 · failure handling, demo. Judges score how the agent copes with LLM failure, but the one outage switch only showed a 503, not timeouts, 429s, bad keys, junk output or a failure after a tool already ran.
- **Options / choice / why / agent:** (a) fault flags inside the HTTP adapter; (b) a fake upstream server; (c) **chosen**: `llm.Simulate(mode)`, a provider that fails as `unavailable`, `timeout` (honours the deadline), `rate_limited`, `auth`, `invalid_output` (a 200 with an empty body, caught by our own validation) or `mid_loop` (one real read-only tool call, then a drop). Stored per user in `users.llm_failure_mode` (migration 005, old boolean kept in sync) and picked on Settings. No production code path is bypassed. The agent proposed `mid_loop` to prove executed tools are never re-run; a table test drives every mode through the mentor. Commits: `Decision: D19`.

### D20. Every mentor turn records a timeline: model calls, provider attempts, tools, fallback

- **When / area / context:** day 3 · agent setup, observability. Tool calls were logged, but not *why* a turn was slow or how it recovered: retries, fallback models and the switch to the deterministic path were invisible to users and reviewers.
- **Options / choice / why / agent:** (a) OpenTelemetry with an exporter (new infra for one screen); (b) more log lines; (c) **chosen**: a tiny `llm.Trace` carried in the context. The agent loop, the HTTP adapter (each attempt and model) and the tools add spans with only names, timings and error kinds, never prompts or keys. They are stored as `agent_runs.trace` (migration 006), returned by the API and drawn as a server-rendered SVG timeline under each reply (attributes only, so the CSP holds). The agent made parent spans reserve their slot first so retries nest under their call. Commits: `Decision: D20`.

### D21. A scripted, adversarial evaluation suite for the mentor (`cmd/agenteval`)

- **When / area / context:** day 3 · agent setup, testing. "The agent is safe" was a claim spread over unit tests; reviewers needed one place that shows what happens when the *model* misbehaves, not only when the network does.
- **Options / choice / why / agent:** (a) LLM-as-judge evals against a live model (costly, flaky, needs a key); (b) more ad-hoc tests; (c) **chosen**: `internal/agenteval`, 16 scenarios where `llm.Scripted`/`llm.Simulate` play a hostile or broken model (completion without a pass, injection in a submission, foreign step IDs, smuggled `user_id`, `run_sql`, bad JSON, floods, loops, a mid-loop drop, every failure-lab mode). Each checks *effects*: tool outcomes, database state, reply label. It runs as a Go test and as a scorecard command (`docs/AGENT_EVAL.md`). Deterministic and keyless; trade-off: it tests our guards, not the model's judgement. The agent wrote the scenarios and extracted `testdb.Provision` so the command reuses the test harness. Commits: `Decision: D21`.

### D22. The mentor proposes destructive changes; the user approves them

- **When / area / context:** day 3 · agent setup, safety. The agent could replan the whole roadmap, or skip or reset a step, on the model's word alone. Starting a step is harmless, and completion already needs a passed evaluation (D8), but these other changes discard visible progress.
- **Options / choice / why / agent:** (a) a confirmation prompt the model must relay (unenforceable); (b) remove those tools from the agent; (c) **chosen**: a tool can declare `confirmWhen`. The registry then validates and ownership-checks the call, but stores it in `agent_actions` (migration 007) instead of running it, and tells the model `awaiting_user_approval`. The chat shows Approve / Reject; approval runs the very same tool once (single-use, owner-scoped, 24 h expiry). The fallback path proposes in the same way. Trade-off: one extra click for replans. The agent chose to keep starting and completing immediate, and added an eval scenario for "replan without consent". Commits: `Decision: D22`.

### D23. CI as the quality gate: race detector, staticcheck, generated-code drift, agent scorecard

- **When / area / context:** day 3 · tooling, code quality. Judges score idiomatic Go, but checks only ran when I remembered, and `go test -race` had never run (no cgo on Windows).
- **Options / choice / why / agent:** (a) golangci-lint with many linters (noisy, slow to tune); (b) rely on local runs; (c) **chosen**: one GitHub Actions job with a PostgreSQL service running gofmt, a `templ generate` diff check, `go vet`, pinned staticcheck, `go test -race`, the agent scorecard (written to the job summary) and the worklog check, plus an image build. A `Makefile` mirrors it. The agent ran the race suite in a `golang:1.27` container on the compose network (all pass) and fixed the four staticcheck findings (an overwritten logger argument, two dead assignments, an unused helper). Commits: `Decision: D23`.

### D24. Skill import from a CV, go.mod or package.json: deterministic matching, user confirms

- **When / area / context:** day 3 · onboarding, domain logic. Building Skill DNA one skill at a time is the slowest part of a first visit, and the profile is the input to every capability.
- **Options / choice / why / agent:** (a) let the LLM read the CV and write skills (it may invent levels, which the rules forbid); (b) a big NLP library; (c) **chosen**: `internal/skillimport`, a pure matcher over taxonomy names plus curated aliases and known Go module / npm package names. "N years" in the same clause sets a starting level (otherwise Basic), and lower-case "go" is ignored as a verb. The result is a review table showing the evidence for each row; nothing is saved until the user confirms, and then all rows are saved in one transaction (all valid or none). No AI is involved, so it works offline and never invents data; trade-off: synonyms outside the list are missed. The agent wrote boundary-aware longest-match scanning and its tests. Commits: `Decision: D24`.

### D25. A server-rendered SVG skill radar instead of a chart library

- **When / area / context:** day 3 · interface. Gap analysis was tables and bars; a reviewer watching a 3-minute video needs one picture of "where I am vs. where the goal is".
- **Options / choice / why / agent:** (a) Chart.js (a JS dependency and inline config, against the CSP and the "JS only in app.js" rule); (b) a canvas drawn in `app.js`; (c) **chosen**: Go computes the polygon geometry (`views/radar.go`) for the goal's explicit requirements, and Templ emits plain SVG attributes, so no script and no CSP exception are needed. It updates with every HTMX recalculation and themes through CSS tokens; each point and label has a `<title>`, plus a text description for screen readers. Trade-off: hand-written geometry (about 80 lines, tested). The agent kept implied prerequisites off the radar, since they are listed under the chart, and checked widths 390 to 1440 for overflow. Commits: `Decision: D25`.

### D26. Roadmap export (Markdown, iCalendar) and revocable read-only share links

- **When / area / context:** day 3 · product, privacy. A roadmap that lives only inside the app is easy to forget; learners want it in their notes and calendar, and to show a mentor or manager without giving them an account.
- **Options / choice / why / agent:** (a) a PDF export (adds a dependency); (b) public profile pages (exposes skills and history); (c) **chosen**: pure `internal/export` renders Markdown (escaped, one line per field) and RFC 5545 iCalendar (unfinished milestones back to back, paced by `hours_per_week`, folded at 75 octets on rune boundaries). Share links are 256-bit random tokens; only an HMAC is stored (migration 008), there is one link per user, and a new link or Revoke kills the old one. The public page loads no session, sets `noindex` and `no-referrer`, is rate-limited, and shows only the goal and milestone status, plus the display name if the user opts in. The agent wrote tests showing the public page leaks no profile, skills or navigation, and that replaced and revoked links return 404. Commits: `Decision: D26`.

### D27. Stream the agent's real progress (SSE), not fake tokens

- **When / area / context:** day 3 · interface, agent UX. A tool-calling turn takes 2–8 s. The thinking bubble cycled canned labels, so during a retry or a model switch the user saw nothing true.
- **Options / choice / why / agent:** (a) token streaming from the provider (breaks the tool loop's validated, all-or-nothing reply, and Gemini's OpenAI layer streams tool calls unevenly); (b) WebSockets (a new dependency); (c) **chosen**: `llm.Progress` callbacks in the context. The agent loop and the adapter report real steps (reading the profile, asking the model, a retry with its delay, a switch to a fallback model, each tool, the switch to the deterministic fallback), and `POST /mentor/stream` sends them as Server-Sent Events, ending with the rendered reply. `app.js` reads the stream with `fetch` (CSP `connect-src 'self'`); without fetch streams the form still posts to `/mentor`. The final answer is still validated as a whole. The agent found and fixed a bug where disabling the textarea before reading `FormData` sent an empty message. Commits: `Decision: D27`.

### D28. Agent files in the repo: instructions, reusable prompts and a scrubbed session log

- **When / area / context:** day 3 · agentic practice, review. Judges review the agent configuration and session logs, but the logs live in the CLI's state folder and contain paths, emails, IDs and secrets.
- **Options / choice / why / agent:** (a) submit no logs (then the practice isn't reviewed); (b) hand-copy excerpts (selective, not credible); (c) **chosen**: `scripts/export-agent-log.py` turns `events.jsonl` into Markdown with the pasted master prompts, every agent reply, shortened tool calls and the agent's compaction summaries. It replaces paths, emails, IDs, IPs, `.env` secret values, tokens and user/host names with placeholders, and drops tool results and images. `AGENTS.md` gained the new rules, `.github/copilot-instructions.md` points to it, and `.github/prompts/` holds three reusable prompts (add a mentor tool, the failure drill, log a decision). The agent scanned the export for every `.env` secret value and PII pattern (none found) before it was committed. Commits: `Decision: D28`.

### D29. A timed demo script, a pre-demo smoke check and a submission checklist

- **When / area / context:** day 3 · demo, submission. Judges score a video of at most 3 minutes, so each capability gets about 25 seconds, and a live failure mid-recording would hide the work.
- **Options / choice / why / agent:** (a) improvise the recording; (b) a seeded "demo mode" with canned answers (looks like AI but isn't, which the rules forbid); (c) **chosen**: `docs/DEMO.md` has a timed script (what to click, a one-line narration, and the LLM-failure moment at 2:25) plus a pre-submission checklist. `scripts/predemo.ps1` checks health, security headers, share-link 404s, that `.env` is untracked and leak-free, worklog links, a clean tree, and the tests and scorecard. Demo reset already gives a repeatable state. The agent wrote the script around features a judge can verify on screen, and put the fallback first in "if something goes wrong". Commits: `Decision: D29`.

### D30. Learning Library: curated, link-checked references per milestone plus cached AI study guides

- **When / area / context:** day 3 · product, agent feature. Learners kept asking the mentor "what should I read?", and an LLM asked for links invents or mis-remembers URLs. References were needed per roadmap milestone, available any time, not only inside a chat.
- **Options / choice / why / agent:** (a) let the LLM search or recall links (hallucinated or dead URLs); (b) a static docs page per technology (not tied to the roadmap); (c) **chosen**: `seeds/resources.json`, 80 hand-picked official docs, tutorials, courses and practice sites for 29 skills, validated against the taxonomy at startup (https only, known kinds) and checked with `scripts/check-resources.ps1`. The *Learning Library* page lists them in roadmap order; skills without a list use their category's. A **study guide** per milestone is written by the LLM from the milestone facts and numbered references; it may cite only those numbers (shown as titles, out-of-range numbers dropped), is validated strictly, and is cached by milestone content (migration 011), so it survives replans. With no AI, or with invalid output, the guide is assembled from the curated list and labelled "Curated (no AI)". A read-only `get_learning_resources` tool gives the mentor the same links, and chat Markdown now renders https links only. The agent found that Gemini's thinking used up a 1,200-token budget, and raised it after reproducing the failure. Commits: `Decision: D30`.

### D31. Admin-managed AI providers with a cross-provider fallback chain and encrypted API keys

- **When / area / context:** day 3 · agent setup, security. Google retired Gemini 2.5 Flash, and changing the model meant editing `.env` and restarting. A failover chain was locked to one vendor, so an outage at that vendor took every fallback down with it.
- **Options / choice / why / agent:** (a) keep env-only config (a restart per change, one vendor); (b) a third-party LLM router library; (c) **chosen**: *Settings → AI providers*, admin-only (`ADMIN_ACCOUNTS`, checked on the server). Admins add OpenAI-compatible endpoints, or the native Anthropic Messages API through a new adapter that maps tool use, roles and the overloaded status 529; fetch each provider's models (`GET /models`, both shapes, used for autocomplete); test a model; and save a chain of up to 5 models across providers (migration 012). `llm.Chain` moves on for transient or auth failures only, and reports "falling back to X on Y" in the live progress and trace. Keys are encrypted with AES-256-GCM using a key derived by HKDF from `SETTINGS_ENCRYPTION_KEY`/`SESSION_SECRET`, with the row ID as associated data; they are never rendered or logged, and only `••••last4` is shown. Without a saved chain the env settings apply (now `gemini-3.5-flash-lite`). The agent probed the gateway first (both API shapes), found that Gemini's `/models` rejects a `limit` parameter, and kept the Gemini key out of its transcript by seeding that provider server-side. Commits: `Decision: D31`.

## Anything else

- **Verified:** `REQUIRE_DB=1 go test ./...`, `go vet`, `staticcheck` and `go test -race ./...` (Linux container); the agent scorecard (18/18); the Docker build behind the public HTTPS proxy; the Auth0 flow against a fake OIDC provider; every page in Light, Dark and System at 390–1440 px; live Gemini replies with tools, approvals and streamed progress. **Not verified:** a CI run on GitHub's runners (the repository isn't pushed yet).
- **Shortcuts / next:** curated prerequisites, templates and import aliases; evaluations never run code; fallback intents are fixed; the rate limiter is per instance. Next: sandboxed Go runs for submissions, and a shared limiter.
