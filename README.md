# SkillPilot AI

**Your skills. Your next level. An AI that gets you there.**

SkillPilot is a full-stack **Go** web app for the Proxify *Go Beyond Your Stack* hackathon (medium distance, stack: **Go**).
It maps a developer's skills onto the official skill graph, works out the gaps to a target role or project,
builds a learning roadmap ordered by dependencies, tracks progress, and adapts it all through a tool-calling AI mentor.
It still works when no LLM is available.

> Challenge brief: [docs/CHALLENGE.md](docs/CHALLENGE.md) · Decision log: [.worklog/README.md](.worklog/README.md) · Agent instructions: [AGENTS.md](AGENTS.md)

## The five capabilities

| Capability | Where | How |
|---|---|---|
| **Skill profile** | *My Skills* | Profile, years of experience, learning preferences, skills with level 1–5 and years. Shows whether a level is self-reported or accepted from a milestone. |
| **Gap analysis** | *Skill Intelligence* | Pure Go `gaps.Analyze` over the skill graph: met / below target / missing, plus **implied prerequisite** gaps. Adding, removing or retargeting a requirement recalculates immediately. Includes a dependency map by stage. |
| **Learning path** | *Learning Roadmap* | Topological ordering on curated prerequisites. Each step has objectives, estimated hours, a rubric assignment and completion criteria. Steps can be reordered (prerequisite order is enforced). |
| **Progress check** | *Roadmap*, *Progress*, *Overview* | State machine (not started / in progress / completed / blocked / skipped) with prerequisite gating, a "next step" recommendation and an event log. Changing the goal creates a **new roadmap version**: completed work is carried over, and the app shows what was kept, added, dropped and preserved. |
| **Agent feature** | *AI Mentor* | One bounded tool-calling agent with 6 typed Go tools. It writes coding challenges, evaluates pasted code against rubrics, updates progress and replans. Every tool call is shown. On LLM failure you get a clearly labelled deterministic fallback. |

## Quick start

Requirements: Go 1.25+ (built with 1.27) and Docker.

```bash
docker compose up -d db          # PostgreSQL 17 on localhost:5433
go run ./cmd/server              # http://localhost:8080
```

Open <http://localhost:8080> and click **Open the demo profile**. Migrations, the taxonomy import and goal templates run automatically at startup.

Run everything in Docker instead:

```bash
docker compose --profile app up --build    # app on :8080, db on :5433
```

### Configuration

Copy `.env.example` to `.env` (it is git-ignored). Environment variables already set take precedence.

| Variable | Default | Meaning |
|---|---|---|
| `DATABASE_URL` | `postgres://skillpilot:skillpilot@localhost:5433/skillpilot?sslmode=disable` | PostgreSQL |
| `HTTP_ADDR` | `:8080` | Listen address |
| `SESSION_SECRET` | random per start | 16+ chars, signs the session cookie |
| `LLM_PROVIDER` | `none` | `none` (deterministic fallback) or `openai-compatible` |
| `LLM_BASE_URL` / `LLM_MODEL` / `LLM_API_KEY` | — | Any OpenAI-compatible `/chat/completions` endpoint with tool calling (OpenAI, OpenRouter, Ollama, LM Studio, vLLM…) |
| `LLM_TIMEOUT_SECONDS` | `30` | Per-attempt timeout |
| `LLM_MAX_RETRIES` | `2` | Retries for timeouts, 429 and 5xx only |
| `AGENT_MAX_TOOL_CALLS` | `4` | Tool executions allowed per mentor message |
| `COOKIE_SECURE` | `false` | Set `true` behind HTTPS |

Example with a local Ollama: `LLM_PROVIDER=openai-compatible LLM_BASE_URL=http://localhost:11434/v1 LLM_MODEL=llama3.1`.

## Architecture

```
cmd/server            main: config → pool → migrations → reference data → HTTP server
assets.go             go:embed of skills.json, migrations, seeds, static files
internal/
  config              env parsing + validation
  database            pgx pool, transactional migration runner, Querier
  skills              validated Graph (parents ≠ prerequisites), import, topo sort
  profile             Skill DNA store (owner-scoped)
  goals               templates → user-owned editable goals
  gaps                pure deterministic gap analysis
  roadmap             pure Plan/Replan + versioned persistence + state machine
  assignments         rubric evaluation: validated LLM JSON or heuristic
  llm                 Provider interface, OpenAI-compatible adapter, Disabled/Failing/Scripted
  agent               typed tool registry, bounded mentor loop, intent fallback
  app                 wiring
  web, web/views      chi routes, handlers, Templ components (HTMX fragments)
migrations/           001 profiles/skills/goals · 002 roadmaps/progress · 003 assignments/agent
seeds/                taxonomy.json (extensions + prerequisite edges) · goals.json (templates)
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

The domain packages never import `web`. The LLM never sees SQL, and it never gets to choose a user ID: tools take that ID from the signed session.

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

**Demo the outage path:** *Settings → Turn outage simulation on*. Your provider is swapped for one that returns HTTP 503, so the real error path runs.

## Testing

```bash
docker compose up -d db
go test ./...                 # DB tests skip if Postgres is unreachable
REQUIRE_DB=1 go test ./...    # fail instead of skip (PowerShell: $env:REQUIRE_DB='1')
go vet ./...
```

Each DB test creates and drops its own database (`internal/testdb`). Coverage includes:

- graph validation (duplicates, unknown parents, cycles), topological order, gap classification and coverage
- replanning carry-over, the transition table, and concurrent duplicate completions (exactly one event)
- the OpenAI adapter against `httptest` (retry, classification, timeout, cancellation, JSON-mode downgrade, no key leakage)
- evaluation validation and pass-rule override, tool argument validation, completion guard, the bounded loop, and every fallback path
- a full HTTP demo journey, cross-user ownership (404), forged cookies, cross-site POST rejection, and the mentor JSON API

`go test -race` needs cgo/gcc, which wasn't available on the Windows machine this was built on, so it hasn't been run.

UI templates are Templ files. After editing a `.templ`, run `go run github.com/a-h/templ/cmd/templ@v0.3.1118 generate`. The generated `*_templ.go` files are committed, so a plain `go build` works without Templ installed.

## Three-minute demo script

1. **Profile**: open the demo → *My Skills* (PHP/Laravel developer; Go is Beginner).
2. **Gaps**: *Skill Intelligence*. Coverage 48%. Raise Docker to Expert and watch coverage drop; add Kubernetes.
3. **Path**: *Generate roadmap*. Golang comes first because the other Go steps wait on it.
4. **Progress**: complete milestone 1 → the toast names the next step → *Accept level*.
5. **Agent**: *AI Mentor* → "Give me a coding challenge" → paste a solution in a ``` block → evaluation.
6. **Adapt**: switch the goal to *AI Agent Engineer* → *Replan* → v2 shows kept/added/dropped/preserved. Then *Settings → simulate outage*, ask again, and you get a labelled fallback.

## Known limitations

- Evaluations never run code. The heuristic looks for rubric evidence keywords; the LLM review judges only the text. The UI says so on every evaluation.
- Prerequisite edges and goal templates are curated by hand, and partial. They're transparent starting points, not an industry standard.
- No accounts: a profile is tied to one browser by a signed cookie.
- Fallback replies only understand a fixed set of intents (gaps, progress, challenge, explain, evaluate, replan, generate).
- No streaming of LLM output.
- Not production-hardened: no rate limiting per user, and no audit retention policy.

## Submission

- Stack: **Go** (Go 1.27, chi, pgx v5, Templ, HTMX 2, PostgreSQL 17)
- Repository URL / demo video: *to be added by the author*
- Decision log: [.worklog/README.md](.worklog/README.md)
- Agent configuration: [AGENTS.md](AGENTS.md)
