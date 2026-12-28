# Development cycle

How a change is built in trun, whether a person or an agent does it: always the same phases, in the same order, each
with what it leaves written, and a gate and a review that decide when to go back. It is the common cycle of Cosmas-Tech
(harness `cosmas-harness`, `harness.toml` at the root). In Claude Code the skill `ciclo` of the plugin `cosmas-harness`
drives it; with another agent, this document is followed. This document rules: the skill sums it up as steps. What
belongs to the project (hard rules, layers, domain) is in `AGENTS.md` and in what it links to.

```
origin → analysis → specification → review of the spec (1 or 2 rounds; the 3rd, for something serious) → report and OK
                                                                                  │
                                     ┌────────────────────────────────────────────┘
                                     ▼
                                development → tests → gate ──red──┐
                                     ▲                  │ green   │
                                     └──── fixes ◄──────┤◄────────┘
                                                                                  ▼
                                                            review with agents ──findings──► fixes
                                                                                  │ clean (or 3 rounds: to the person)
                                                                                  ▼
                                                                      documentation and closing
```

## When

- **With a spec**: every new feature or change of behaviour that the team is going to notice.
- **Without a spec**: a small fix, a refactor or a change that is only internal. They follow the same cycle (origin,
  doubts in one block, gate, review, closing) without phase 2; the card or the final message is the record.

## 0 · Prepare, and origin

- New branch from `main` with the format `type/scope-description` (kebab-case). Clean tree: if there are uncommitted
  changes of somebody else, they are neither mixed in nor set aside on one's own account (`stash`, `reset`): ask, or work
  in a separate worktree.
- The work comes from one of two places:
  - **A Trello card**, only if `harness.toml` has `[trello] board`. The card is read (or the one with the highest
    priority on the pending list is chosen and confirmed). Its title and description are checked against the card format
    (`<priority> - [DOMAIN] verb + object`, context, expected behaviour, rules and limits, an end with priority and
    origin): if it does not comply, the corrected version is proposed and the OK awaited. What is missing is not made up:
    ask or, with a spec, it goes to "Decisiones".
  - **A request in the chat.** If there is a board, look first for a card that already covers it and, if there is none,
    the proposed card goes in the block of doubts (with a spec, along with the report) and is created with the OK. With no
    board, the spec is the record (and for a change without a spec, the final message).
- States of the card (real names in `[trello] lists`): pending (**TODO**) → **In progress** when development starts →
  **In review** when the review starts → **Done** on closing. Comments left, with the date `YYYY-MM-DD` and a title in
  bold: **Plan** (on starting), **Implemented / Validated** (on closing) and **Later review** (if the review corrected
  something). The description is not touched after the OK.
- Number of the spec: the next free one in `docs/specs/README.md`.

## 1 · Analysis

Understand before writing anything: the request in the words of whoever asks (and the whole document it starts from), what
`AGENTS.md` says has to be read for what is being touched, the code as it is today (`file:line` of models, services, views,
screens, texts and tests), the patterns that already exist and are reused, possible duplication (what already does the
same is used or generalised in the same change), permissions and isolation, and, if they matter, the real data.

**With a spec, the person stops only once**: at the OK of phase 2, with everything already thought through. Before that,
they are only asked, in one block, about what prevents the spec from being written (what they want, not how it is solved).
Everything else is decided with the code or with a sensible default and noted down in "Decisiones", so that they see it.

**Without a spec, all the doubts in a single block**, at the end of the analysis and before touching code: numbered, each
with its options and the recommended one first (edge cases and errors, permissions by role, visible texts, defaults, data
that already exists, migrations, everything "pending validation"). With the block goes the **plan**: branch, files by
layer, patterns reused, new names, tests, documentation and expected commits. If there are no doubts, say why.

If a new doubt that changes the scope comes up halfway, stop and ask.

**It leaves**: "Análisis" of the spec.

## 2 · Specification

Copy `docs/specs/_plantilla.md` to `docs/specs/<number>-<name>.md`, add it to the index and fill it in: scope (and what is
left out), rules `R-n`, acceptance criteria `CA-n` (given … when … then …), design by layer, test plan (each `CA-n` with
its test), impact, open questions and the optional sections that the project declares in `[specs] extra_sections`.
`harness specs check` has to pass.

Everything that is decided without the request saying so goes in **"Decisiones"**, with its reason and the other options:
it is what the person cannot see any other way. The spec stays in `borrador` until the OK.

### The review of the spec, before programming

1. **A reviewer without context reads it** (agent `spec-reviewer`): it gets the request in the person's words, the path of
   the spec and the round number. It does not get the conversation or what whoever wrote it thinks. Each round has a new
   one. Without subagents, it is done in a separate pass with the `spec-reviewer` list, and the report says so.
2. **Each finding is checked** in the spec and in the code. One that does not hold is discarded. For the others the
   recommended option is accepted, written in the rule or criterion it affects and noted down in "Decisiones" as
   `ronda n`. If there is a reason for another option, that one is chosen and the reason given. The ones that touch money,
   permissions or who sees what, data that already exists, messages to clients or something that cannot be undone are
   `delicada`.
3. **What widens the request is not accepted on one's own**: it goes as `idea`, out of the scope.
4. **Up to `[specs] review_rounds` rounds** (3 if nothing else is said). There is a second one if the first brought
   something serious or important, and a third **only if the second brought something serious**, with its reason in the
   record. Each round, one row `ronda n` in the record: what it found, what was accepted and what was discarded. If the
   last one still brings something serious, the report says so.
5. **The report**: `harness specs report <number>` writes it from the spec, and it is shown to the person as it is, in the
   message itself: how each round went and all the decisions, the delicate ones first.
6. **The OK**: nothing is programmed until the person answers. If they change a decision, the rule is corrected, the
   decision becomes `la persona` and, if the change drags other rules along, that is said. Then a row `aprobación` in the
   record with their words, and the spec becomes `aprobada`. If they had already asked to go on without stopping, the
   report is shown all the same, that permission is noted down and work goes on; their answer is only awaited for what
   cannot be undone later.

`harness specs check` demands the decisions explained, one round and the `aprobación` from spec number `[specs]
reviewed_from` on. It checks that the OK is noted down, not who gave it: noting down one that did not exist is lying to
the person.

**It leaves**: a spec `aprobada`, in the index, with its decisions and the OK in the record.

## 3 · Development

Spec in `en desarrollo` (and the card in In progress, with the comment **Plan**). Exactly what the spec says is built,
layer by layer, with the rules of `AGENTS.md`: logic in its layer, a single copy of each thing, names of the domain, texts
and documentation in the same diff. A deviation from the plan is a question, not a decision. If while building it turns
out that the spec is wrong, it is corrected first and noted down in the record and in "Decisiones" (`al programar`): the
spec always describes what is built. If it is delicate, ask. "Solución" is filled in while building.

Atomic commits as each piece is finished, **always by the user** (their git identity): Conventional Commits in English
with a scope, a single line of ≤100 characters, no body, **no co-authorship and no attribution to an AI**
(`Co-Authored-By`, "Generated with"…), even if a session reminder asks for the opposite. Never `--author`, never
`git config`. If they prefer, the person makes the commit.

## 4 · Tests

Each `CA-n` with the test that the plan says (the plan is updated if it changes). What tries to break it is tested too:
another space or client (404), each role, the data already in production, the server's error. What cannot be automated goes
as `manual: what and how`. A test that already failed on `main` is proved to be so (the same test in a clean worktree) and
is not blamed on the change.

**A fix looks for its kind.** In every `fix`: a test that fails with the code from before, and a search for the same fault
in the rest of the repo, written in the final message and in the PR as "Other cases: `<search command>` → N found, M
fixed", or "Other cases: the only one, because <reason>". The command has to find the fixed case too; the reviewer repeats
it. The second time for the same kind another patch will not do: a common piece, or a test that goes over all the places
and fails with a new one.

**Before claiming, the proof.** A conclusion goes with its command and its output. A zero is not an answer until the query
is seen to be able to give something else (list first the values there are). "Serious" goes with how many people and how
many times. A file with secrets is only looked at by its names (`cut -d= -f1`).

## 5 · Gate and iteration

```bash
harness gate feature    # what pre-push does plus the build, over the branch and what is not committed
```

What comes out red is fixed following its QUÉ/CÓMO/DÓNDE (what, how, where) and it is run again. **Never** `--no-verify`,
nor a `noqa` to cover up, nor raising a baseline, nor touching `core.hooksPath`. With the gate in green, the run is noted
down in the record (phase `puerta`) and the spec becomes `en revisión` (the card, In review).

## 6 · Review with agents

Read-only subagents, launched **at once** and without being told the conclusion of whoever developed it, each with the
scope (branch against `main` plus what is not committed), the path of the spec and one line about what was done.

| Agent (plugin `cosmas-harness`) | Axis | When |
|---|---|---|
| `reviewer` | the repo's rubric (`.github/revision-ia.md`, `AGENTS.md`) and the quality of the code | always |
| `spec-checker` | agreement with the spec: each rule and criterion done and tested, nothing out of scope | whenever there is a spec |
| `docs-sync` | documentation up to date with the code | always |
| `ux-reviewer` | it is understood, one knows what happened, it can be fixed | the diff touches something that is seen |
| `ui-reviewer` | patterns of the interface, brand, mobile, accessibility | changes to the frontend |
| `flow-reviewer` | steps, clicks, fields and decisions of each task, before and after | flows and forms |

Without subagents (Codex, Gemini…), each agent is used as a checklist, in a separate pass. They answer by severity (🔴
blocking, 🟠 to be fixed, 🟡 minor) with `file:line`. Each finding is **confirmed in the code** before touching it (one that
cannot be reproduced is discarded, and that is said); the 🔴 and 🟠 are fixed, and the cheap 🟡; what is a product decision is
asked. After fixing, the gate again and only the reviewers whose ground changed. There is another round only if the
previous one brought 🔴/🟠, and **three at most**: if they go on, stop and tell the person. Each round, in the record, with
which findings were real, false or already known.

## 7 · Documentation and closing

- The documentation that the change leaves out of date is updated in the same diff: `AGENTS.md`, `docs/`, the contract, the
  help, `.env.example`, `.github/revision-ia.md`. A far-reaching decision has its ADR in `docs/adr/`.
- "Resultado" written, questions closed, spec `implementada` (and in the index); `harness specs check` and the gate in
  green one last time.
- Audit of the branch's commits (`git log main..HEAD`, or the script of the skill `ciclo`): the user as author, one line,
  ≤100, Conventional Commits, no attribution to AI.
- Card: comment **Implemented / Validated** (commits, validation with its result, documentation touched, "No push and no
  PR") and to Done.
- To the person: what was done in their words, how the gate ended, what the review said, what is left open or is theirs to
  decide.
- **No push and no PR unless asked for.** If asked for: a title in Conventional Commits, the description of the template
  and the spec quoted in "References".

## Definition of done

- [ ] Spec reviewed without context and with the person's OK before programming (if it has a spec).
- [ ] What was asked for done, with each `CA-n` tested (or `manual:` explained) and the spec `implementada`.
- [ ] `harness gate feature` and `harness specs check` in green, skipping nothing and raising no baselines.
- [ ] Review with agents with no 🔴/🟠 pending (or what is left, told to the person).
- [ ] Documentation, contract, help and ADR up to date in the same diff.
- [ ] Commits by the user, atomic and with no attribution to AI; no push and no PR unless asked for.
- [ ] Card in Done with its comments (if there is a board).

## What does not go in git

The **logbook** (sessions, discoveries and company decisions) can live outside git, as until now. The **specs and the ADRs
go in git**, in the same diff as the code.
