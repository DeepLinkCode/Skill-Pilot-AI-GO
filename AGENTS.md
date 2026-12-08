# AGENTS.md: instructions for coding agents working on SkillPilot AI

## Product

SkillPilot AI is an adaptive developer-learning app: Skill DNA profile → deterministic gap analysis on the skill graph →
dependency-ordered roadmap → progress tracking with versioned replanning → a bounded tool-calling AI mentor.
All five hackathon capabilities (see `docs/CHALLENGE.md`) must keep working **with no LLM configured**.

## Hard constraints

- **Go only** for application code. UI = Templ + HTMX + plain CSS. JS is limited to `web/static/js/app.js`.
- No SPA frameworks, Node build steps, Redis, vector DBs or microservices.
- `skills.json` is the official taxonomy. Do not edit it. Additions go in `seeds/taxonomy.json` (IDs ≥ 10000, `source='extension'`).
- `parent_id` is a taxonomy category, **not** a prerequisite. Prerequisites live only in `seeds/taxonomy.json`.
- The LLM never computes gaps, never runs SQL, never picks the user ID, and never marks a step complete without a passing evaluation.
- Never label fallback/heuristic output as AI. Every reply/evaluation stores its `mode`/`source`.

## Layout

See README "Architecture". Rules:

- `internal/<domain>` packages must not import `internal/web`.
- Pure logic (`gaps.Analyze`, `roadmap.Plan`, `roadmap.Replan`, `roadmap.CheckTransition`) stays free of I/O.
- Store methods take `userID` first and filter by it; return `apperr.ErrNotFound` for foreign rows.
- The user ID only ever comes from the server-side session (`internal/auth`); identities are matched by (issuer, subject), never email.
- Never log or return tokens, codes, secrets or cookie values. Auth failures show fixed messages from `loginMessages`.
- Multi-row writes use `pgx.BeginFunc`. SQL is parameterised; never build SQL from input.
- New tools: `newTool[In, Out]` in `internal/agent/domain_tools.go`, with a strict JSON schema, a `Validate()` on the input, and tests.
  Tools that discard visible progress are wrapped in `confirmWhen`, so the user approves them (`agent_actions`).
- Agent observability: LLM calls, provider attempts and tools record `llm.Trace` spans (names, timings and error kinds only)
  and report `llm.Progress` lines for streaming. Never put prompts, keys or raw provider output in either.
- AI provider API keys entered in Settings are encrypted with `aisettings` (AES-GCM, row-bound AAD) and never returned,
  rendered or logged; only `key_hint` is shown. Provider changes are admin-only (`ADMIN_ACCOUNTS`), checked on the server.
- Learning Library links live only in `seeds/resources.json` (validated at startup; check URLs with `scripts/check-resources.ps1`).
  LLM output may cite them by number but never add URLs; keep `ParseLLMGuide` and the curated fallback in sync.
- Failure handling is demonstrable: add every new failure mode to `llm.Simulate` (Settings → Failure lab) and to `internal/agenteval`.

## Conventions

- `gofmt`, `go vet ./...` clean. Errors are wrapped with context; user-facing messages come from `web.statusFor` / `llm.UserMessage`.
- After editing `.templ` files: `go run github.com/a-h/templ/cmd/templ@v0.3.1118 generate`, and commit the generated files.
- CSP is `script-src 'self'; style-src 'self'`: no inline scripts, styles or `hx-on`.
- Production config must fail at startup rather than fall back to insecure defaults (`config.LoadFrom`).
- Migrations are forward-only, numbered `NNN_name.sql`, and run in one transaction each.

## Testing

```
docker compose up -d db
REQUIRE_DB=1 go test ./...
go vet ./...
go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./...
go run ./cmd/agenteval            # scripted adversarial scorecard; no API key needed
```

CI (`.github/workflows/ci.yml`) also runs `go test -race` and a `templ generate` drift check.

Add tests for every behaviour change: unit tests for pure logic, `internal/testdb` for stores, `httptest` for handlers,
and `llm.Scripted` for agent flows. A new agent guard also gets an `internal/agenteval` scenario. Do not claim tests passed unless they ran.

## Worklog and git (hackathon rules)

- Material decisions go in `.worklog/README.md` using the official template: sequential IDs `D1, D2…`, never reused or reordered.
- Log a decision in the same commit as its first implementation, or earlier.
- Every implementing commit ends with `Decision: Dn` trailer lines (one per decision).
- Never squash, rebase, amend published commits or force-push. Stage only relevant files. Never commit `.env` or secrets.
- Verify links with `scripts/verify-worklog.ps1`.
- Session logs: export with `scripts/export-agent-log.py <events.jsonl> .env .agent-logs/<name>.md`, then scan the output for
  paths, emails, IDs and secrets before committing. Reusable task prompts live in `.github/prompts/`.

## Status

All five capabilities implemented and tested (see README). Remaining work is listed in the worklog's "Anything else".
