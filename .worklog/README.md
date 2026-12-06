# Work log

Record the decisions that shaped your solution, and why you made them. Pick real choices you had to weigh, not every small step. Judges and reviewers read this alongside your code, demo and agent files. Keep it short: a few lines per field is enough. Don't put your name or other personal details in this file. Decisions are linked to commits by `Decision: Dn` trailers (check with `scripts/verify-worklog.ps1`).

## About your build

| | |
|---|---|
| Stack you built in | Go |
| Interface (API, CLI, UI, other) | Server-rendered web UI (Templ + HTMX) plus a small JSON API (`/api/v1/*`); Auth0 sign-in from day 2 |
| Coding agent(s) and model(s) | GitHub Copilot (VS Code Agent Mode) – Claude |
| LLM used in the agent feature | Any OpenAI-compatible model via `LLM_*` (live: Gemini 2.5 Flash with fallbacks); a labelled deterministic fallback when none works. |
| Extensions built, if any | LLM outage simulation switch; versioned roadmap history with change summaries; rubric-based assignment evaluation with heuristic fallback; dependency map; JSON API |

## Decisions

### D1. Go modular monolith with server-rendered Templ + HTMX UI

- **When:** day 1
- **Area:** architecture, interface
- **Context:** the build must be a full-stack app in Go, demoable in 3 minutes, and finished in five days by one person working in an unfamiliar stack.
- **Options considered:** (a) Go JSON API + separate JS SPA; (b) Go monolith with `html/template`; (c) Go monolith with chi, Templ components and HTMX partial updates.
- **Choice:** (c). One binary; `internal/<domain>` packages hold logic with no HTTP imports; `internal/web` is the only presentation layer.
- **Why:** keeps nearly all code in Go (an SPA would shift weight to JS), Templ gives type-checked components, HTMX gives dynamic UX without a build pipeline. Trade-off: a `templ generate` step and generated files in the repo.
- **Agent's role:** the prompt I gave the agent prescribed chi/Templ/HTMX; the agent verified the current library versions (chi v5.5, templ v0.3.1118, pgx v5.13) before adopting them and proposed the package layout.
- **Commits:** `22e6fd1`

### D2. PostgreSQL via pgx with a small embedded migration runner

- **When:** day 1
- **Area:** data, tooling
- **Context:** schema must be versioned and applied reliably at startup and in tests; migration files should ship inside the binary.
- **Options considered:** golang-migrate; goose; ~80-line runner over `embed.FS` + `schema_migrations` table.
- **Choice:** own runner: lexical order, one transaction per file, `pg_advisory_xact_lock` against concurrent starts.
- **Why:** forward-only migrations are all an MVP needs; avoids a dependency tree with many DB drivers. Trade-off: no down-migrations or dirty-state recovery.
- **Agent's role:** the agent compared the options, checked in pgx's source that argument-less `Exec` uses the simple protocol (so a multi-statement file runs in one call), and implemented the runner.
- **Commits:** `22e6fd1`

### D3. Taxonomy parents stay categories; prerequisites are a separate curated edge set

- **When:** day 1
- **Area:** data, skill graph
- **Context:** `skills.json` only has `parent_id`, which the kit describes as a taxonomy category (e.g. PostgreSQL → SQL, but also Kotlin → Android). Gap analysis and roadmap ordering need "learn X before Y", and the demo goals need a few skills the taxonomy lacks (Go testing, LLM tool calling).
- **Options considered:** (a) treat `parent_id` as prerequisite; (b) ask the LLM to infer prerequisites at runtime; (c) keep `parent_id` as category and add a curated, versioned `seeds/taxonomy.json` with prerequisite edges and a few clearly marked extension skills.
- **Choice:** (c). Official rows are imported unchanged with `source='official'`; extensions use IDs ≥ 10000 and `source='extension'`. A pure-Go `skills.Graph` validates the whole set (duplicate IDs/names, unknown parents, self-references, parent and prerequisite cycles) before any write, and the import is one transaction.
- **Why:** (a) gives wrong orderings (Kotlin is not "after Android"); (b) makes the deterministic core non-deterministic. Trade-off: the prerequisite set is hand-curated and partial, which the UI states openly.
- **Agent's role:** the agent checked `skills.json` for duplicates and dangling parents (none found), proposed separating category from prerequisite, and drafted the edge list.
- **Commits:** `592bfb1`

### D4. Cookie-bound anonymous profiles instead of accounts; every query is owner-scoped

- **When:** day 1
- **Area:** architecture, security
- **Context:** the app is multi-user by nature (profiles, roadmaps, chat), but sign-up adds nothing to the five capabilities and a demo must start in one click.
- **Options considered:** (a) single hard-coded user; (b) email/password or OAuth accounts; (c) a server-created profile bound to an HMAC-signed, HttpOnly cookie.
- **Choice:** (c). "Start demo" creates a synthetic profile; "Create profile" makes an empty one. Every store method takes the `userID` from the verified cookie and filters by it; IDs in URLs are never trusted alone.
- **Why:** real per-user isolation with ownership checks a reviewer can test, and no credentials to store. Trade-off: losing the cookie means losing access to the profile; no cross-device login.
- **Agent's role:** the agent proposed (c) as a hackathon-sized middle ground and wrote ownership tests (user B cannot read or modify user A's goal/step).
- **Commits:** `7abd837`

### D5. Deterministic gap analysis with implied prerequisite gaps; goals are editable copies of templates

- **When:** day 1
- **Area:** domain logic
- **Context:** gap analysis must start from the skill graph, be explainable, and react instantly when the user adds or removes goal requirements.
- **Options considered:** (a) LLM decides what's missing; (b) compare explicit requirements only; (c) explicit requirement diff plus "implied" gaps for unmet transitive prerequisites (target: Basic), all pure Go.
- **Choice:** (c), as a pure function `gaps.Analyze(graph, userLevels, requirements)`. Demo goals (AI Engineer, Go Backend, Full-Stack Go, AI Agent Engineer) are read-only templates in `seeds/goals.json`; choosing one copies it into a user-owned goal whose requirements can be edited.
- **Why:** deterministic, unit-testable, and gives the LLM verified facts to explain rather than invent. Copying templates means edits never leak between users. Trade-off: template requirements are my own curated, transparent definitions, not an industry standard, and the UI says so.
- **Agent's role:** the agent proposed the implied-prerequisite rule and the coverage metric (Σ min(current,target) / Σ target over explicit requirements).
- **Commits:** `7abd837`

### D6. Roadmaps are immutable versions; replanning carries progress forward by skill

- **When:** day 1
- **Area:** data, domain logic
- **Context:** changing a goal must recalculate the roadmap without losing finished work or silently deleting history.
- **Options considered:** (a) edit the single roadmap in place (delete/insert steps); (b) regenerate from scratch on every change; (c) each plan is a new `learning_paths` version; the previous one becomes `superseded`, and steps are matched by skill so completed/in-progress work is carried into the new version.
- **Choice:** (c). The planner is a pure function (gaps → ordered step drafts via topological sort, ties broken by depth then gap size). On replan, a completed step is carried over as completed if its old target ≥ the new target; otherwise the new step starts from the old target. Carried steps keep their original content (only new skills get new content). A JSONB `change_summary` (kept / added / dropped / carried) is shown to the user. One partial unique index enforces a single active version per user.
- **Why:** history is auditable and nothing is lost; the diff explains what changed and why. Trade-off: more rows, and steps reference skills rather than stable cross-version IDs (`carried_from` links them).
- **Agent's role:** the agent proposed matching steps by skill and the "old target ≥ new target" rule for keeping a completion.
- **Commits:** `b8a12e1`

### D7. Explicit progress state machine with prerequisite gating and idempotent transitions

- **When:** day 1
- **Area:** domain logic, data
- **Context:** progress changes come from the UI, the agent's `update_progress` tool and assignment evaluation. Double clicks or retried requests must not corrupt state, and nothing may mark a step complete just because a model said so.
- **Options considered:** (a) free-form status column that is set directly; (b) a transition table in Go, with expected-status optimistic checks, prerequisite gating and an append-only `progress_events` log.
- **Choice:** (b). A step can't start until its in-path prerequisites are completed or skipped. A repeated transition to the current status is a no-op, and a stale expected status returns a conflict. Completion only suggests a skill-level increase; the user must accept it before their profile changes (`source='milestone'`).
- **Why:** the rules are testable and the same for UI and agent; the profile is never changed without the user. Trade-off: slightly more friction (an explicit accept step).
- **Agent's role:** the agent drafted the transition table and the "suggest, don't write" rule for skill levels.
- **Commits:** `b8a12e1`

### D8. One bounded tool-calling agent over typed Go tools; the session decides identity

- **When:** day 1
- **Area:** agent setup
- **Context:** the agent feature must change the experience, use tools safely and be explainable. The model must never touch SQL, other users' data or internal state.
- **Options considered:** (a) prompt-only chatbot with the profile pasted in; (b) several specialised "agents" passing messages; (c) one mentor loop with six typed tools (`analyze_skill_gaps`, `generate_learning_path`, `get_progress`, `update_progress`, `evaluate_assignment`, `replan_learning_path`).
- **Choice:** (c). Tools are built with a generic `newTool[In, Out]` that strict-decodes arguments (unknown fields rejected), validates them and calls the same domain services as the UI. The user ID always comes from the signed session, never from model arguments. The loop stops after `AGENT_MAX_TOOL_CALLS` executions. Every call (arguments, result, error, duration) is saved in `agent_runs` and shown in the chat. `update_progress` can only set `completed` if a passed evaluation exists for that step.
- **Why:** one well-bounded agent is easier to test and explain than several; typed tools make bad model output an error, not an action. Trade-off: the model can't do anything the tools don't expose.
- **Agent's role:** the agent designed the generic tool wrapper and the "completion needs a passed evaluation" guard. The prompt I gave it required a single agent and named the six tools.
- **Commits:** `903fc9d`

### D9. Provider-agnostic LLM interface with bounded retries and a deterministic fallback that is clearly labelled

- **When:** day 1
- **Area:** agent setup, failure handling
- **Context:** the app must work with no API key, survive timeouts, 429s, 5xx and invalid output, and never present simulated output as AI.
- **Options considered:** (a) call one vendor SDK directly; (b) `llm.Provider` interface + OpenAI-compatible HTTP adapter + scripted mock, with retries in the adapter and a deterministic fallback in the agent.
- **Choice:** (b). The adapter classifies errors (timeout, rate-limited, unavailable, auth, bad request, invalid output), retries only transient ones with backoff (honouring `Retry-After`), and retries once without `response_format` if a provider rejects JSON mode. The agent has a total LLM budget. On failure *before* any tool ran, a keyword intent router calls the same tools and writes a templated answer. If tools already ran, they are not run again and their results are reported. Every reply is saved with `mode = llm | fallback` and the UI shows a badge plus the reason. Settings can simulate an outage, which runs the real error path.
- **Why:** core flows stay deterministic; the LLM only adds value. The demo doesn't depend on credentials. Trade-off: fallback replies are less fluent and only understand a fixed set of intents.
- **Agent's role:** the agent proposed not re-running side-effecting tools after a mid-loop failure, and the outage simulation for the demo.
- **Commits:** `903fc9d`

### D10. Rubric-based assignment evaluation: validated LLM review, heuristic fallback, app-owned pass rule

- **When:** day 1
- **Area:** agent setup, domain logic
- **Context:** users paste code or text for an assignment. The review must be structured, safe to persist, and must not let a model alone mark milestones complete. Running user code is out of scope.
- **Options considered:** (a) free-text LLM review; (b) execute code in a sandbox; (c) JSON review against the step's rubric, validated strictly, with a keyword-evidence heuristic as fallback.
- **Choice:** (c). The model output must match `{score, passed, strengths, issues, recommendations, next_action}` with bounded lengths. The app recomputes `passed = score ≥ 70` and ignores the model's value. Identical resubmissions (same SHA-256) return the stored evaluation. A pass enables, but doesn't perform, completing the step. The UI labels results "AI review" or "Heuristic check — code not executed".
- **Why:** structured and auditable; failures degrade gracefully. Trade-off: neither path proves the code runs, which the UI says on every evaluation.
- **Agent's role:** the agent proposed recomputing `passed` server-side and deduplicating by content hash.
- **Commits:** `903fc9d`

### D11. Server-rendered pages with HTMX fragment swaps; one handler set serves full pages and partials

- **When:** day 1
- **Area:** interface
- **Context:** seven sections with many small interactions (add skill, change status, edit goal requirements, chat). The UI must stay in Go and every button must really work.
- **Options considered:** (a) separate JSON API + JS-rendered views; (b) full page reload for every action; (c) Templ components rendered both as full pages and as HTMX fragments, chosen by the `HX-Request` header; mutations return the updated component plus an `HX-Trigger` toast.
- **Choice:** (c). Forms are real `<form method="post">` elements with `hx-post`, so they also work without JS (the handler redirects on non-HTMX requests). A strict CSP (`script-src 'self'`) rules out inline scripts. The only custom JS is a ~40-line `app.js` for toasts and chat scroll. Go 1.25's `http.CrossOriginProtection` provides CSRF defence without tokens.
- **Why:** one rendering path, no client state to sync, works without JS. Trade-off: each interaction is a server round trip, and some handlers re-render more than the minimum.
- **Agent's role:** the agent chose progressive enhancement and the CrossOriginProtection middleware after checking it exists in the installed Go version's `net/http`.
- **Commits:** `e6a7a26`

### D12. Fresh repository history; starter docs kept under `docs/`

- **When:** day 1
- **Area:** tooling, repository
- **Context:** I worked in a local clone of the starter repo, but the rules require building in my own repository with the first commit after kick-off.
- **Options considered:** (a) commit on top of the upstream clone's history; (b) a new folder with a fresh repo; (c) re-initialise git in place and import the starter files unchanged as the first commit.
- **Choice:** (c), chosen by me when the agent asked. The upstream `.git` was moved aside, not deleted. Later the starter `README.md` and `STACK_TIERS.md` moved to `docs/` so the root README can describe the project, and `skills.json` and the worklog template stayed in place.
- **Why:** clean, auditable history that starts with the unchanged kit files. Trade-off: no link back to upstream history.
- **Agent's role:** the agent noticed the clone still pointed at the upstream remote and asked how to proceed instead of committing there. I picked the option.
- **Commits:** `195242c` (starter import), `f3c7356`
- **Looking back:** same choice.

### D13. Auth0 sign-in with server-side sessions; identity is (iss, sub)

- **When / area:** day 2 · security, architecture
- **Context:** day 2 turns the cookie-bound profiles of D4 into real multi-user accounts. Secrets must stay on the server, and every existing core flow must keep working unchanged.
- **Options considered:** (a) Auth0 SDK for SPAs with tokens in the browser; (b) the existing signed user-ID cookie plus an OIDC login; (c) Authorization Code + PKCE on the server (go-oidc + x/oauth2), an opaque random session token in an HttpOnly cookie, and only its HMAC stored in `auth_sessions`.
- **Choice:** (c). State, nonce and the PKCE verifier are stored server-side, single-use and bound to the browser by a short-lived cookie. The ID token's signature, issuer, audience, expiry and nonce are checked, then all tokens are discarded. Profiles are linked through `user_identities (issuer, subject)`, never by email. Sessions have an idle timeout and an absolute one, the token is rotated on login, and logout revokes the row and calls Auth0 `/v2/logout`. All pages need a session; the API returns 401.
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

## Anything else

- **Verified:** `REQUIRE_DB=1 go test ./...` and `go vet ./...` (all pass), Docker build and run, browser walk-throughs, the Auth0 flow against a fake OIDC provider (day 2), every page in Light/Dark/System on desktop and mobile, and live Gemini replies with tool calls (day 3). **Not verified:** `go test -race` (needs cgo, unavailable here).
- **Shortcuts / next:** curated prerequisites and templates; evaluations never run code; fallback intents are fixed. Next: sandboxed Go runs, streaming, a shared rate limiter. Agent session logs stay in VS Code; a scrubbed export will go under `.agent-logs/`.
