---
description: Run the LLM failure drill: every failure-lab mode, the eval suite and a live check, then report.
mode: agent
---

Verify that SkillPilot copes with LLM failure, end to end. Do not change code unless a check fails.

1. `REQUIRE_DB=1 go test ./internal/llm ./internal/agent ./internal/agenteval` must pass.
2. `go run ./cmd/agenteval` must report every scenario passing. Paste the TOTAL line.
3. Start the app (`go run ./cmd/server`). For each mode in *Settings → Failure lab* (provider down, timeout, rate limited, bad credentials, invalid output, mid-loop), ask the mentor "What am I missing for my goal?" and confirm that:
   - the reply is labelled **Fallback**, and its notice names the failure in plain words;
   - the timeline under the reply shows the failed model call in red, followed by the fallback span;
   - for *mid-loop*, the already-executed `get_progress` is reported, not re-run.
4. Submit an assignment while the lab is on. The result must say "Heuristic check — code not executed".
5. Switch the lab off and check that a normal reply is labelled **AI** and shows the model name.

Report a table with one row per mode: label, notice, timeline OK, and notes.
