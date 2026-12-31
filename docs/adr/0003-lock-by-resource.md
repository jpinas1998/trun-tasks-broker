# 0003 · Only the jobs that use the same thing wait for each other

**State:** accepted, amended by [0005](0005-what-is-unknown-does-not-wait.md) · **Date:** 2026-12-28 · **Spec:** [0006](../specs/0006-lock-by-resource.md)

## Context

"One job per repo on each machine" was a basic decision: the worktrees of a repo share its database and its ports, and
two tests at once broke each other. Measured with the real history, that rule was 97 % of the wait before starting, and
half of those jobs shared nothing: a Vitest waited for a Django, or for another Vitest of another branch.

## Decision

Each job has what it uses. trun knows it for the usual runners: Vitest, Jest, pytest, Flutter and `tsc --noEmit` use
nothing in common; Django, Playwright, builds, scripts and anything it does not know use what is common in their
project. A project can say otherwise with `uses`. On one machine, two jobs of the same project wait for each other only
if they use the same thing or one of them writes in their folder.

What is not known beforehand is found out: if two that ran at once give a doubtful result, the one in doubt is repeated
alone and that is what counts. If there was a sign of a clash, those two no longer run at once on that machine for a
while.

"One per repo", "one per worktree" and a number still exist, as a limit on top.

## Alternatives discarded

- **Two at once for everyone** (`concurrency = 2`): less wait still, but it puts together two tests with the same
  database and nobody notices.
- **A database and a port for each job:** it has to be solved inside each project, not from outside.
- **Only what each project declares:** nobody would write it, and everything would stay as it was.

## Consequences

- With the same history, the wait goes from 41.2 h to 11.8 h. Four projects wait somewhat more at their busiest moment,
  because the others no longer leave cores free (0006, D-18).
- Some failures take twice as long to come out: the ones that are repeated alone.
- An agent sees the output of a test or a build at the end, only the one that counts.
- With more jobs at once, memory becomes a limit: below 15 % free, a machine that is running something takes no more.
