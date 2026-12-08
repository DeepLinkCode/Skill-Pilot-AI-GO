# SkillPilot AI

**Your skills. Your next level. An AI that gets you there.**

SkillPilot is a full-stack **Go** web app for the Proxify *Go Beyond Your Stack* hackathon (medium distance, stack: **Go**).
It maps a developer's skills onto the official skill graph, works out the gaps to a target role or project,
builds a learning roadmap ordered by dependencies, tracks progress, and adapts it all through a tool-calling AI mentor.
It still works when no LLM is available.

**Live app:** <https://skillpilot-ai.d1d.me>

> Challenge brief: [docs/CHALLENGE.md](docs/CHALLENGE.md) · Decision log: [.worklog/README.md](.worklog/README.md) · Agent instructions: [AGENTS.md](AGENTS.md)

## The five capabilities

| Capability | Where | How |
|---|---|---|
| **Skill profile** | *My Skills* | Profile, years of experience, learning preferences, skills with level 1–5 and years. Shows whether a level is self-reported or accepted from a milestone. **Import** from a CV, go.mod or package.json: deterministic matching with evidence, confirmed before saving. |
| **Gap analysis** | *Skill Intelligence* | Pure Go `gaps.Analyze` over the skill graph: met / below target / missing, plus **implied prerequisite** gaps. Adding, removing or retargeting a requirement recalculates immediately. Includes an SVG **skill radar** and a dependency map by stage. |
| **Learning path** | *Learning Roadmap* | Topological ordering on curated prerequisites. Each step has objectives, estimated hours, a rubric assignment and completion criteria. Steps can be reordered (prerequisite order is enforced). Export to **Markdown** or **iCalendar** (paced by weekly hours), or share a revocable **read-only link**. |
| **Progress check** | *Roadmap*, *Progress*, *Overview* | State machine (not started / in progress / completed / blocked / skipped) with prerequisite gating, a "next step" recommendation and an event log. Changing the goal creates a **new roadmap version**: completed work is carried over, and the app shows what was kept, added, dropped and preserved. |
| **Agent feature** | *AI Mentor* | One bounded tool-calling agent with 7 typed Go tools. It writes coding challenges, evaluates pasted code against rubrics, updates progress and replans. It **streams its real progress**, shows a **timeline** of every model call, retry and tool, and asks for **approval** before replanning or resetting steps. On LLM failure you get a clearly labelled deterministic fallback, and the **Failure lab** reproduces six failure modes on demand. |

### Beyond the brief

| | |
|---|---|
| **Failure lab** | *Settings*: provider down, timeout, 429, bad key, invalid output, or a drop mid-loop after a real tool call. Each runs the real error path. |
| **Learning Library** | *Learning Library*: for every milestone, curated, link-checked tutorials, docs and practice (`seeds/resources.json`, 80 links across 29 skills), plus a saved **study guide** written by the AI from those links only (key concepts, ordered plan, pitfalls, warm-up). The mentor's `get_learning_resources` tool recommends the same vetted links. With no AI, the guide is assembled from the curated list and labelled. |
| **AI providers** | *Settings → AI providers* (admins in `ADMIN_ACCOUNTS`): add any OpenAI-compatible endpoint (OpenAI, Gemini, OpenRouter, Ollama, gateways) or the native **Anthropic** Messages API, **fetch its models**, test one, and build a chain of up to 5 models across providers; outages, 429s and rejected keys fall through to the next provider. API keys are stored **AES-256-GCM encrypted** (HKDF from `SETTINGS_ENCRYPTION_KEY` or `SESSION_SECRET`, bound to the row) and only their last four characters are ever shown. Without a saved chain the `LLM_*` env settings apply. |
| **Agent eval suite** | `go run ./cmd/agenteval`: 18 scripted adversarial scenarios (prompt injection, foreign IDs, smuggled `user_id`, unknown tools, floods, loops, every failure mode). Keyless and deterministic; see [docs/AGENT_EVAL.md](docs/AGENT_EVAL.md). |
| **Human in the loop** | Replans, skips and resets proposed by the model wait for *Approve*; approval runs the same validated tool once. |
| **Observability** | A per-turn trace (model, attempt, fallback model, tool, fallback) is stored with each run and drawn as an SVG timeline. |
| **Quality gate** | CI runs gofmt, a templ drift check, vet, staticcheck, `go test -race` against PostgreSQL, the scorecard and the worklog check. |
| **Agentic practice** | [AGENTS.md](AGENTS.md), [.github/prompts](.github/prompts/), and a scrubbed full session log in [.agent-logs](.agent-logs/). |

## Quick start

Requirements: Go 1.25+ (built with 1.27) and Docker.

```bash
docker compose up -d db          # PostgreSQL 17 on localhost:5433
go run ./cmd/server              # http://localhost:8080
```

With no `AUTH0_DOMAIN` set, the app runs in **local development sign-in** mode. Open <http://localhost:8080/login> and click **Open the demo profile**. Migrations, the taxonomy import and goal templates run automatically at startup. With Auth0 configured, every page needs a real sign-in (see [Authentication](#authentication-auth0)).

Run everything in Docker instead:

```bash
docker compose --profile app up --build    # app on :8080, db on :5433
```

### Configuration

Copy `.env.example` to `.env` (it is git-ignored and never baked into the image). Variables already set in the environment take precedence.

| Variable | Default | Meaning |
|---|---|---|
| `APP_ENV` | `development` | `production` enforces Auth0, an https `APP_BASE_URL`, a 32+ char `SESSION_SECRET` and Secure cookies, or startup fails |
| `APP_BASE_URL` | `http://localhost:8080` | Canonical origin (no path); default for redirects and the OAuth callback |
| `APP_ALLOWED_ORIGINS` | empty | Extra origins that may serve the same instance (e.g. `http://localhost:8080`) |
| `TRUSTED_PROXIES` | empty | IPs/CIDRs whose `X-Forwarded-Proto/-For/-Host` are honoured; everyone else's are ignored |
| `DATABASE_URL` | `postgres://skillpilot:skillpilot@localhost:5433/skillpilot?sslmode=disable` | PostgreSQL (compose sets it for the container) |
| `POSTGRES_PASSWORD` | `skillpilot` | Database password used by docker-compose |
| `HTTP_ADDR` | `:8080` | Listen address |
| `SESSION_SECRET` | random per start (dev only) | Keys session-token hashes |
| `SESSION_IDLE_HOURS` / `SESSION_MAX_HOURS` | `24` / `168` | Sliding idle timeout and absolute lifetime |
| `AUTH0_DOMAIN` / `AUTH0_CLIENT_ID` / `AUTH0_CLIENT_SECRET` | empty | Auth0 Regular Web Application; empty domain = local sign-in (dev only) |
| `AUTH0_CALLBACK_URL` / `AUTH0_LOGOUT_URL` | `/callback` / `/` | Must be on an allowed origin; only the path is reused for the other origins |
| `AUTH0_SCOPES` | `openid profile email` | Must include `openid` |
| `AUTH0_COOKIE_SECURE` / `AUTH0_COOKIE_SAME_SITE` | `true` in production / `lax` | Cookies are always HttpOnly |
| `DEMO_ACCOUNTS` | empty | Auth0 users (verified email or `auth0\|id`) that receive the synthetic demo profile |
| `RATE_LIMIT_LOGIN_PER_MINUTE` / `RATE_LIMIT_LLM_PER_MINUTE` | `20` / `12` | Sign-in starts per IP; mentor/evaluation calls per user |
| `LOG_LEVEL` | `debug` (dev) / `info` (prod) | Logs are JSON in production |
| `LLM_PROVIDER` | `none` | `none` (deterministic fallback) or `openai-compatible` |
| `LLM_BASE_URL` / `LLM_MODEL` / `LLM_API_KEY` | — | Any OpenAI-compatible `/chat/completions` endpoint with tool calling (OpenAI, OpenRouter, Gemini, Ollama, LM Studio, vLLM…) |
| `LLM_FALLBACK_MODELS` | empty | Up to 3 models on the same endpoint, tried in order only when the primary is overloaded or unreachable (503/429/timeout) |
| `LLM_TIMEOUT_SECONDS` | `30` | Per-attempt timeout |
| `LLM_MAX_RETRIES` | `2` | Retries for timeouts, 429 and 5xx only |
| `AGENT_MAX_TOOL_CALLS` | `4` | Tool executions allowed per mentor message |

Example with a local Ollama: `LLM_PROVIDER=openai-compatible LLM_BASE_URL=http://localhost:11434/v1 LLM_MODEL=llama3.1`.

### Authentication (Auth0)

Create a **Regular Web Application** in Auth0 and register every origin that serves the app:

| Auth0 setting | Value (one per origin, comma-separated) |
|---|---|
| Allowed Callback URLs | `https://skillpilot-ai.d1d.me/callback, http://localhost:8080/callback` |
| Allowed Logout URLs | `https://skillpilot-ai.d1d.me/, http://localhost:8080/` |
| Allowed Web Origins | `https://skillpilot-ai.d1d.me, http://localhost:8080` |

Flow: `POST /login` → Universal Login (Authorization Code + PKCE S256, `state` and `nonce`) → `GET /callback`. The code is exchanged on the server and the ID token's signature, issuer, audience, expiry and nonce are verified. A server-side session is then created; only an opaque random token reaches the browser (HttpOnly, SameSite=Lax, Secure in production), and only its HMAC is stored. `POST /logout` revokes the session and ends the Auth0 session through `/v2/logout`. Accounts map to profiles by the stable `(iss, sub)` pair. Profiles created before Auth0 (anonymous cookies, old demos) are kept but not linked to anyone.

**Demo account:** create a user in Auth0 and list its verified email (or `auth0|…` ID) in `DEMO_ACCOUNTS`. On first sign-in it receives the synthetic Alex Rivera profile. *Settings → Reset demo profile* links a fresh copy and archives the old one.

### Themes

Light, Dark and System (the default) are available from the sidebar, Settings and the sign-in page. The choice is stored per account. The server renders it as `<html data-theme>`, and every colour is a design token defined once with CSS `light-dark()`, so there is no flash on load and no inline script.

## Production deployment (Docker)

```bash
cp .env.example .env    # set APP_ENV=production, APP_BASE_URL, SESSION_SECRET, AUTH0_*, POSTGRES_PASSWORD, TRUSTED_PROXIES
docker compose --profile app up -d --build
docker compose ps                          # app and db report (healthy)
docker compose logs -f app                 # structured JSON logs
docker compose --profile app restart app   # sessions and data survive (stored in the pgdata volume)
```

- The image is multi-stage: `golang:1.27-alpine` builds a static binary, which runs on `distroless/static:nonroot` (UID 65532, no shell). In compose the root filesystem is read-only, all capabilities are dropped and `no-new-privileges` is set.
- `HEALTHCHECK` runs `/skillpilot healthcheck` against `/healthz`, which reports only `status` and `database`.
- Graceful shutdown on SIGTERM (20 s drain). Restart policy `unless-stopped`; JSON-file logs are rotated (5 × 10 MB).
- All state lives in PostgreSQL on the named volume `pgdata`; the app container is stateless. Back up with `docker compose exec db pg_dump -U skillpilot skillpilot > backup.sql`.
- Secrets come only from `.env`/the environment and are excluded from the build context (`.dockerignore`).

**Behind a reverse proxy:** terminate TLS at the proxy and forward `Host` and `X-Forwarded-Proto` (and `X-Forwarded-For`). Add the proxy's address as the app sees it to `TRUSTED_PROXIES`; with Docker Desktop that is the bridge gateway, e.g. `172.18.0.1`. In production, requests that arrive on an origin that isn't allowed are redirected to `APP_BASE_URL`, and HTTPS responses carry HSTS.

**Checklist:** `APP_ENV=production` · https `APP_BASE_URL` · random `SESSION_SECRET` (32+) · rotated `AUTH0_CLIENT_SECRET` · Auth0 URLs registered for every origin · `TRUSTED_PROXIES` limited to the proxy · non-default `POSTGRES_PASSWORD` with `DB_BIND=127.0.0.1` · `DEMO_ACCOUNTS` reviewed · backups scheduled.

### Security notes

- Every page and API route except `/login`, `/callback`, `/healthz` and static files needs a valid server-side session. The API answers 401 and pages redirect to `/login?next=…`; `next` accepts only same-site paths.
- The user ID only ever comes from the session; stores filter every query by it, so changing an ID in a URL returns 404.
- CSRF: Go's `CrossOriginProtection` with every allowed origin trusted, plus SameSite cookies. XSS: Templ escaping and a strict CSP (`script-src 'self'; style-src 'self'; form-action 'self' https:`).
- Tokens, codes, cookies and secrets are never logged or returned. Auth errors show fixed messages, and panics give a generic 500 page with the stack trace only in the server log.
- The failure lab only affects the signed-in user's own provider and shows no internal details.

## Architecture

```
cmd/server            main: config → pool → migrations → reference data → HTTP server
assets.go             go:embed of skills.json, migrations, seeds, static files
internal/
  config              env parsing + validation (fails fast on insecure production config)
  auth                OIDC (Auth0) code+PKCE flow, identity mapping, server-side sessions
  database            pgx pool, transactional migration runner, Querier
  skills              validated Graph (parents ≠ prerequisites), import, topo sort
  profile             Skill DNA store (owner-scoped)
  goals               templates → user-owned editable goals
  gaps                pure deterministic gap analysis
  roadmap             pure Plan/Replan + versioned persistence + state machine
  assignments         rubric evaluation: validated LLM JSON or heuristic
  llm                 Provider interface, OpenAI-compatible + Anthropic adapters, cross-provider Chain, model listing, Simulate/Scripted
  aisettings          admin-managed providers and model chain, encrypted API keys
  agent               typed tool registry, bounded mentor loop, intent fallback, approvals, traces
  agenteval           scripted adversarial scenarios (also `cmd/agenteval`)
  library             curated references per skill + cached AI study guides with fallback
  skillimport · export  CV/go.mod skill matching · Markdown/iCalendar export and share links
  app                 wiring
  web, web/views      chi routes, auth/proxy/rate-limit middleware, handlers, Templ components
migrations/           001 profiles/skills/goals · 002 roadmaps/progress · 003 assignments/agent · 004 auth/theme · 005–012 failure lab, traces, approvals, shares, avatars, study guides, AI providers
seeds/                taxonomy.json (extensions + prerequisite edges) · goals.json (templates) · resources.json (Learning Library)
```

```mermaid
flowchart LR
  UI[Templ + HTMX UI] --> H[chi handlers]
  H --> D[Domain services<br/>profile · goals · gaps · roadmap · assignments]
  H --> M[Mentor agent]
  M -->|typed tools| D
  M --> P{llm.Provider}
  P -->|ok| OA[OpenAI-compatible API]
  P -->|error / none| FB[Deterministic intent fallback<br/>same tools]
  D --> PG[(PostgreSQL)]
```

The domain packages never import `web`. The LLM never sees SQL, and it never gets to choose a user ID: tools take that ID from the server-side session.

### Agent design

1. The prompt carries a factual context snapshot (profile, goal, gap counts, roadmap with `step_id`s) plus six tool schemas.
2. Each tool call is **strictly decoded** into a Go struct (unknown fields are rejected), validated, ownership-checked, and run against the same services the UI uses.
3. The loop is bounded by `AGENT_MAX_TOOL_CALLS` and a total time budget. After the limit, tools are withheld so the model has to answer.
4. `update_progress` may only mark a step `completed` if a passing evaluation exists.
5. Messages and `agent_runs` (mode, provider, model, tool calls with arguments/results/errors, latency) are persisted and shown.

| Tool | Effect |
|---|---|
| `analyze_skill_gaps` | read: deterministic gaps for the active goal |
| `generate_learning_path` | create roadmap if missing |
| `get_progress` | read: completion, next step, optionally all steps |
| `update_progress` | status transition (guarded) |
| `evaluate_assignment` | rubric review of a submission |
| `replan_learning_path` | new roadmap version + change summary |

### Failure handling

| Failure | Behaviour |
|---|---|
| No provider configured | Mentor and evaluator run in labelled fallback mode; all five capabilities still work |
| Timeout / 429 / 5xx | Bounded exponential backoff with jitter (honours `Retry-After`), then fallback |
| 401/403, 400 | No retry; classified message; fallback |
| Provider rejects `response_format` | One retry without JSON mode |
| Invalid / empty model output, bad evaluation JSON | Rejected by validation → heuristic evaluation or fallback reply |
| Failure after tools already ran | Tools are **not** re-run; their results are reported in the fallback reply |
| Malformed tool arguments / unknown tool | Error returned to the model as a tool result; shown in the trace |
| Database down | `/healthz` returns 503 `degraded`; handlers return a safe 500 message, details only in logs |

**Failure lab:** *Settings → Failure lab* swaps your provider for one that fails in a chosen way: provider down (503), timeout, rate limited (429), bad credentials (401), invalid output (a 200 with an empty body) or *mid-loop* (one real tool call, then a drop). The real error path runs every time, so you can watch classification, the notice, the labelled fallback and the "executed tools are never re-run" rule.

## Testing

```bash
docker compose up -d db
go test ./...                 # DB tests skip if Postgres is unreachable
REQUIRE_DB=1 go test ./...    # fail instead of skip (PowerShell: $env:REQUIRE_DB='1')
go vet ./...
```

Each DB test creates and drops its own database (`internal/testdb`). Coverage includes:

- Auth0 flow against an in-process fake OIDC provider: login, re-login, token rotation, bad nonce/audience/issuer/expiry, replayed or unbound state, cancelled login, open-redirect `next`, logout and revoked-token replay, expired sessions, demo accounts, cross-user isolation, and login rate limiting
- session store (keyed hashes, sliding and absolute expiry, single-use login flows, race-safe identity linking), trusted-proxy handling, production config validation, and theme persistence across all pages

- graph validation (duplicates, unknown parents, cycles), topological order, gap classification and coverage
- replanning carry-over, the transition table, and concurrent duplicate completions (exactly one event)
- the OpenAI adapter against `httptest` (retry, classification, timeout, cancellation, JSON-mode downgrade, no key leakage)
- evaluation validation and pass-rule override, tool argument validation, completion guard, the bounded loop, and every fallback path
- a full HTTP demo journey, cross-user ownership (404), forged cookies, cross-site POST rejection, and the mentor JSON API

**Agent evaluation suite.** `go run ./cmd/agenteval` scripts hostile and broken model behaviour and checks what the app actually did (tools run, rows changed, reply label). It covers completion without a pass, prompt injection in a submission, foreign step IDs, smuggled `user_id`, unknown tools, malformed arguments, tool floods and loops, a mid-loop drop, and every failure-lab mode. No API key needed; it also runs as a normal Go test. Latest scorecard: [docs/AGENT_EVAL.md](docs/AGENT_EVAL.md).

**Race detector and lint.** `go test -race ./...` passes. It needs cgo, so on Windows run it in a container:
`docker run --rm --network go-beyond-your-stack-starter_default -v "${PWD}:/src" -w /src -e REQUIRE_DB=1 -e TEST_DATABASE_URL=postgres://skillpilot:skillpilot@db:5432/skillpilot?sslmode=disable golang:1.27 go test -race ./...`.
`staticcheck ./...` is clean. CI ([.github/workflows/ci.yml](.github/workflows/ci.yml)) runs gofmt, a `templ generate` drift check, vet, staticcheck, the race-enabled suite against PostgreSQL, the agent scorecard, the worklog check and an image build. `make check` runs the same locally.

UI templates are Templ files. After editing a `.templ`, run `go run github.com/a-h/templ/cmd/templ@v0.3.1118 generate`. The generated `*_templ.go` files are committed, so a plain `go build` works without Templ installed.

## Three-minute demo script

The timed script, with narration and a pre-submission checklist, is in [docs/DEMO.md](docs/DEMO.md). `pwsh scripts/predemo.ps1` checks the app and repository first. In short:

1. **Profile**: *My Skills* → import a CV line → confirm.
2. **Gaps**: *Skill Intelligence*: the radar and coverage; retarget a requirement and watch it recalculate.
3. **Path**: *Generate roadmap*, open a milestone (objectives, rubric, prerequisites), export to calendar.
4. **Agent**: *AI Mentor* → coding challenge (live progress, then the timeline) → paste a solution → evaluation → completion is allowed only after a pass.
5. **Adapt**: "replan my roadmap" → *Approve* → v2 with kept / added / dropped.
6. **Failure**: *Settings → Failure lab → Fails mid-loop* → ask again → labelled fallback that keeps the executed tool.

## Known limitations

- The AI provider chain is global (one per deployment) and managed by admins; per-user model choice is not offered. Changing `SETTINGS_ENCRYPTION_KEY` (or `SESSION_SECRET` when it is the fallback) makes stored API keys unreadable, so re-enter them after a rotation.

- Learning Library links are a curated, hand-checked list (`pwsh scripts/check-resources.ps1` verifies every URL). The AI writes study guides but can only cite those links, so skills without a list fall back to their category's references.

- Evaluations never run code. The heuristic looks for rubric evidence keywords; the LLM review judges only the text. The UI says so on every evaluation.
- Prerequisite edges and goal templates are curated by hand, and partial. They're transparent starting points, not an industry standard.
- Profiles created before Auth0 (anonymous browser cookies) cannot be claimed by a signed-in account.
- The rate limiter is in-memory, per instance; use a shared store before scaling out horizontally.
- Light/Dark tokens use CSS `light-dark()` (Chrome/Edge 123+, Firefox 120+, Safari 17.5+).
- Fallback replies only understand a fixed set of intents (gaps, progress, challenge, explain, evaluate, replan, generate).
- The mentor streams its progress steps, not answer tokens: the final reply is validated as a whole before it is shown. Gemini needs tool-call `extra_content` (thought signatures) echoed back, which the adapter does.
- Skill import knows a curated alias and package list; anything else must be added by hand.
- No audit-log retention policy yet.

## Submission

- Stack: **Go** (Go 1.27, chi, pgx v5, Templ, HTMX 2, PostgreSQL 17, go-oidc + Auth0)
- Live app: <https://skillpilot-ai.d1d.me>
- Repository URL / demo video: *to be added by the author*
- Decision log: [.worklog/README.md](.worklog/README.md)
- Agent configuration: [AGENTS.md](AGENTS.md), [.github/copilot-instructions.md](.github/copilot-instructions.md), [.github/prompts](.github/prompts/)
- Agent session log (scrubbed): [.agent-logs](.agent-logs/)
- Agent evaluation scorecard: [docs/AGENT_EVAL.md](docs/AGENT_EVAL.md) · demo script: [docs/DEMO.md](docs/DEMO.md)
