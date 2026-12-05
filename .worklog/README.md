# Work log

Record the decisions that shaped your solution, and why you made them. Pick real choices you had to weigh, not every small step. Judges and reviewers read this alongside your code, demo and agent files.

Keep it short: a few lines per field is enough. Don't put your name or other personal details in this file.

## Linking decisions to your git history

Every decision must be traceable in your commits. Follow these three rules:

1. **Give each decision an ID**: `D1`, `D2`, `D3`, and so on, in the order you make them.
2. **Log it when you make it.** Add the entry to this file in the same commit as the first code that carries the decision out, or in an earlier commit. Don't write the log at the end.
3. **Tag every commit that carries the decision out** with a trailer on the last line of the commit message:

   ```
   Add retry wrapper for outbound HTTP calls

   Decision: D4
   ```

   A commit that carries out more than one decision gets one trailer line per decision.

Don't squash, rebase or force-push your history, because that removes the link between this log and your code.

Check your links before you submit:

```
git log --grep="Decision: D4" --oneline
git log --oneline -- .worklog/README.md
```

The first command should list the commits for that decision. The second should show this file growing over the five days, not appearing in one commit at the end.

## About your build

| | |
|---|---|
| Stack you built in | Go |
| Interface (API, CLI, UI, other) | Server-rendered web UI (in progress) |
| Coding agent(s) and model(s) | GitHub Copilot (VS Code Agent Mode) – Claude |
| LLM used in the agent feature | Not yet implemented |
| Extensions built, if any | None yet |

## Decisions

### D1. Go modular monolith with server-rendered Templ + HTMX UI

- **When:** day 1
- **Area:** architecture, interface
- **Context:** the build must be a full-stack app in Go, demoable in 3 minutes, and finished in five days by one person working in an unfamiliar stack.
- **Options considered:** (a) Go JSON API + separate JS SPA; (b) Go monolith with `html/template`; (c) Go monolith with chi, Templ components and HTMX partial updates.
- **Choice:** (c). One binary; `internal/<domain>` packages hold logic with no HTTP imports; `internal/web` is the only presentation layer.
- **Why:** keeps nearly all code in Go (an SPA would shift weight to JS), Templ gives type-checked components, HTMX gives dynamic UX without a build pipeline. Trade-off: a `templ generate` step and generated files in the repo.
- **Agent's role:** the prompt I gave the agent prescribed chi/Templ/HTMX; the agent verified the current library versions (chi v5.5, templ v0.3.1118, pgx v5.13) before adopting them and proposed the package layout.
- **Commits:** filled in after commit
- **Looking back:** —

### D2. PostgreSQL via pgx with a small embedded migration runner

- **When:** day 1
- **Area:** data, tooling
- **Context:** schema must be versioned and applied reliably at startup and in tests; migration files should ship inside the binary.
- **Options considered:** golang-migrate; goose; ~80-line runner over `embed.FS` + `schema_migrations` table.
- **Choice:** own runner: lexical order, one transaction per file, `pg_advisory_xact_lock` against concurrent starts.
- **Why:** forward-only migrations are all an MVP needs; avoids a dependency tree with many DB drivers. Trade-off: no down-migrations or dirty-state recovery.
- **Agent's role:** the agent compared the options, checked in pgx's source that argument-less `Exec` uses the simple protocol (so a multi-statement file runs in one call), and implemented the runner.
- **Commits:** filled in after commit
- **Looking back:** —

### D3. Taxonomy parents stay categories; prerequisites are a separate curated edge set

- **When:** day 1
- **Area:** data, skill graph
- **Context:** `skills.json` only has `parent_id`, which the kit describes as a taxonomy category (e.g. PostgreSQL → SQL, but also Kotlin → Android). Gap analysis and roadmap ordering need "learn X before Y", and the demo goals need a few skills the taxonomy lacks (Go testing, LLM tool calling).
- **Options considered:** (a) treat `parent_id` as prerequisite; (b) ask the LLM to infer prerequisites at runtime; (c) keep `parent_id` as category and add a curated, versioned `seeds/taxonomy.json` with prerequisite edges and a few clearly marked extension skills.
- **Choice:** (c). Official rows are imported unchanged with `source='official'`; extensions use IDs ≥ 10000 and `source='extension'`. A pure-Go `skills.Graph` validates the whole set (duplicate IDs/names, unknown parents, self-references, parent and prerequisite cycles) before any write, and the import is one transaction.
- **Why:** (a) gives wrong orderings (Kotlin is not "after Android"); (b) makes the deterministic core non-deterministic. Trade-off: the prerequisite set is hand-curated and partial, which the UI states openly.
- **Agent's role:** the agent checked `skills.json` for duplicates and dangling parents (none found), proposed separating category from prerequisite, and drafted the edge list.
- **Commits:** filled in after commit
- **Looking back:** —

### D4. Cookie-bound anonymous profiles instead of accounts; every query is owner-scoped

- **When:** day 1
- **Area:** architecture, security
- **Context:** the app is multi-user by nature (profiles, roadmaps, chat), but sign-up adds nothing to the five capabilities and a demo must start in one click.
- **Options considered:** (a) single hard-coded user; (b) email/password or OAuth accounts; (c) a server-created profile bound to an HMAC-signed, HttpOnly cookie.
- **Choice:** (c). "Start demo" creates a synthetic profile; "Create profile" makes an empty one. Every store method takes the `userID` from the verified cookie and filters by it; IDs in URLs are never trusted alone.
- **Why:** real per-user isolation with ownership checks a reviewer can test, and no credentials to store. Trade-off: losing the cookie means losing access to the profile; no cross-device login.
- **Agent's role:** the agent proposed (c) as a hackathon-sized middle ground and wrote ownership tests (user B cannot read or modify user A's goal/step).
- **Commits:** filled in after commit
- **Looking back:** —

### D5. Deterministic gap analysis with implied prerequisite gaps; goals are editable copies of templates

- **When:** day 1
- **Area:** domain logic
- **Context:** gap analysis must start from the skill graph, be explainable, and react instantly when the user adds or removes goal requirements.
- **Options considered:** (a) LLM decides what's missing; (b) compare explicit requirements only; (c) explicit requirement diff plus "implied" gaps for unmet transitive prerequisites (target: Basic), all pure Go.
- **Choice:** (c), as a pure function `gaps.Analyze(graph, userLevels, requirements)`. Demo goals (AI Engineer, Go Backend, Full-Stack Go, AI Agent Engineer) are read-only templates in `seeds/goals.json`; choosing one copies it into a user-owned goal whose requirements can be edited.
- **Why:** deterministic, unit-testable, and gives the LLM verified facts to explain rather than invent. Copying templates means edits never leak between users. Trade-off: template requirements are my own curated, transparent definitions, not an industry standard, and the UI says so.
- **Agent's role:** the agent proposed the implied-prerequisite rule and the coverage metric (Σ min(current,target) / Σ target over explicit requirements).
- **Commits:** filled in after commit
- **Looking back:** —

### D6. Roadmaps are immutable versions; replanning carries progress forward by skill

- **When:** day 1
- **Area:** data, domain logic
- **Context:** changing a goal must recalculate the roadmap without losing finished work or silently deleting history.
- **Options considered:** (a) edit the single roadmap in place (delete/insert steps); (b) regenerate from scratch on every change; (c) each plan is a new `learning_paths` version; the previous one becomes `superseded`, and steps are matched by skill so completed/in-progress work is carried into the new version.
- **Choice:** (c). The planner is a pure function (gaps → ordered step drafts via topological sort, ties broken by depth then gap size). On replan, a completed step is carried over as completed if its old target ≥ the new target; otherwise the new step starts from the old target. Carried steps keep their original content (only new skills get new content). A JSONB `change_summary` (kept / added / dropped / carried) is shown to the user. One partial unique index enforces a single active version per user.
- **Why:** history is auditable and nothing is lost; the diff explains what changed and why. Trade-off: more rows, and steps reference skills rather than stable cross-version IDs (`carried_from` links them).
- **Agent's role:** the agent proposed matching steps by skill and the "old target ≥ new target" rule for keeping a completion.
- **Commits:** filled in after commit
- **Looking back:** —

### D7. Explicit progress state machine with prerequisite gating and idempotent transitions

- **When:** day 1
- **Area:** domain logic, data
- **Context:** progress changes come from the UI, the agent's `update_progress` tool and assignment evaluation. Double clicks or retried requests must not corrupt state, and nothing may mark a step complete just because a model said so.
- **Options considered:** (a) free-form status column that is set directly; (b) a transition table in Go, with expected-status optimistic checks, prerequisite gating and an append-only `progress_events` log.
- **Choice:** (b). A step can't start until its in-path prerequisites are completed or skipped. A repeated transition to the current status is a no-op, and a stale expected status returns a conflict. Completion only suggests a skill-level increase; the user must accept it before their profile changes (`source='milestone'`).
- **Why:** the rules are testable and the same for UI and agent; the profile is never changed without the user. Trade-off: slightly more friction (an explicit accept step).
- **Agent's role:** the agent drafted the transition table and the "suggest, don't write" rule for skill levels.
- **Commits:** filled in after commit
- **Looking back:** —

---

### Example

*Delete this example before you submit.*

### D1. Use one shared formatter config instead of editor defaults

- **When:** day 1
- **Area:** tooling
- **Context:** files written by the agent and by me were formatted differently, which made diffs noisy.
- **Options considered:** rely on editor defaults; add a formatter with a config file in the repo.
- **Choice:** a formatter with a config file, run before every commit.
- **Why:** clean diffs make the agent's changes easier to review. Trade-off: one extra setup step.
- **Agent's role:** I asked the agent to add the config and reformat the repo, then checked that only whitespace changed.
- **Commits:** `a1b2c3d`, `e4f5a6b`
- **Looking back:** same choice. I'd set it up before the first commit next time.

## Anything else

Optional: known limitations, shortcuts you took because of the five-day window, or what you'd build next.
