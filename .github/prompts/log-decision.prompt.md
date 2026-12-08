---
description: Record a material decision in the hackathon worklog and prepare the commit trailer.
mode: agent
---

Record the decision "${input:title}" in `.worklog/README.md`.

- Use the next free ID (`Dn`, sequential; never reuse or renumber existing ones) and place it before "## Anything else".
- Use the compact format of D13 and later: a `When / area / context` bullet, then an `Options / choice / why / agent` bullet. Name 2–3 real options, the choice and its trade-off, and what the agent (not the human) contributed.
- Keep the file under 200 lines. If it would go over, condense the wording of older entries without changing their meaning, IDs or order.
- No names, emails, paths or account IDs.
- Add the trailer line `Decision: Dn` to the commit message of the first commit that implements it, then run `scripts/verify-worklog.ps1`.
