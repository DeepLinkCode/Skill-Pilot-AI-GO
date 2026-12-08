# Agent session logs

The scrubbed transcript of the coding-agent session that built SkillPilot AI: GitHub Copilot in VS Code agent mode, driven by Claude models.

| File | What it covers |
|---|---|
| [session-01-build.md](session-01-build.md) | The whole build, from the day-1 MVP through Auth0, themes and Docker (day 2) to the Gemini fix, the failure lab, eval suite, approvals, CI, import, radar, export, streaming and the demo kit (day 3). It includes the pasted master prompts, every agent reply, a shortened list of tool calls, and the agent's own context-compaction summaries. |

**How it was produced:** `scripts/export-agent-log.py` reads the CLI's `events.jsonl` and writes Markdown.

- **Replaced with placeholders:** absolute paths, emails, account and object IDs, IP addresses, every secret value from `.env`, token-like strings, and the local user and machine names.
- **Omitted:** tool *results* and images, because they can echo files or environment variables.
- **Not edited:** nothing else. Mistakes, dead ends and corrections are left in on purpose.

**How the agent was steered:**

- [AGENTS.md](../AGENTS.md) gives the hard rules.
- [.github/copilot-instructions.md](../.github/copilot-instructions.md) summarises them for Copilot.
- [.github/prompts](../.github/prompts/) holds reusable task prompts (adding a mentor tool, the LLM failure drill, logging a decision).
- Decisions and the agent's role in each are in [.worklog/README.md](../.worklog/README.md).
