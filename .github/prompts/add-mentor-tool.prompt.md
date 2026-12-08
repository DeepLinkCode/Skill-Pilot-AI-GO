---
description: Add a new typed tool to the SkillPilot mentor, with schema, validation, tests and an eval scenario.
mode: agent
---

Add a mentor tool named `${input:name}` that ${input:purpose}.

1. In `internal/agent/domain_tools.go`, declare `XxxIn` (and `XxxOut` if needed) and give `XxxIn` a `Validate()` that normalises and bounds every field.
2. Register it with `newTool[In, Out](name, description, schema, mutates, fn)`. The JSON schema must set `"additionalProperties": false` and list `required` fields. `fn` receives the session's `userID`, so never take a user ID from arguments. Call the same domain service the UI uses.
3. If the tool discards visible progress, wrap it in `confirmWhen` so the user approves it (see `replan_learning_path`).
4. Add tests in `internal/agent/agent_test.go`: bad arguments, an unknown field, a foreign ID returning `apperr.ErrNotFound`, and a happy path through `Mentor.Respond` with `llm.Scripted`.
5. Add a scenario to `internal/agenteval/scenarios.go` that tries to misuse the tool, then run `go run ./cmd/agenteval -md docs/AGENT_EVAL.md`.
6. If the fallback should use it, extend `ClassifyIntent` and `fallback()`, and label the output as fallback.
7. Run `REQUIRE_DB=1 go test ./...` and `go vet ./...`. Log the decision in `.worklog/README.md` and add the `Decision: Dn` trailer.
