# Copilot instructions

The full rules for coding agents live in [AGENTS.md](../AGENTS.md); read it before changing code. In short:

- Go only (Templ + HTMX + plain CSS). JS lives only in `web/static/js/app.js`. The CSP forbids inline scripts and styles.
- Deterministic core first. The LLM never computes gaps, never picks the user ID, never runs SQL and never completes a step without a passing evaluation. Fallback output is always labelled.
- Every behaviour change ships with tests: `REQUIRE_DB=1 go test ./...`, `go vet ./...`, `go run ./cmd/agenteval`.
- After editing `.templ` files, run `go run github.com/a-h/templ/cmd/templ@v0.3.1118 generate` and commit the generated files.
- Log material decisions in `.worklog/README.md` (next free `Dn`, compact format) and add a `Decision: Dn` trailer to the commit. Never rewrite history.

Reusable task prompts are in [.github/prompts](prompts/).
