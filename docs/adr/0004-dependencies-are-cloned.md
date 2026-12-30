# 0004 · Dependencies are installed once and each copy has a clone

**State:** accepted · **Date:** 2026-12-29 · **Spec:** [0012](../specs/0012-shared-dependencies.md)

## Context

Each worktree that sends jobs to another machine has its own copy there, and each copy installed its own dependencies. Ten
worktrees of one project had ten identical `node_modules` of 1.3 GB. 0007 (D-7) left out sharing them because cloning took as
long as installing, and because two branches could be mixed.

## Decision

Each machine keeps every environment it installs in `~/.trun/store`, named by the content of what the installation depends on.
A copy that needs one that is already there receives a clone: its files are its own, but the disk only stores what changes.
Between different projects, the packages whose content is identical are cloned too.

On macOS a whole folder is cloned with a single call to `clonefile`. Its manual advises against it for folders and recommends
going file by file, but that takes 12.7 s for 76,000 files, and this, 1 s. That is why the files are counted afterwards and, if
any is missing, the copy installs its own.

What is installed is only shared if it cannot carry code of a branch. In doubt, each copy installs its own, as before.

## Alternatives discarded

- **A link from each copy to the same folder:** the tools write inside `node_modules`, and one job would break the others.
- **Hard links,** as pnpm does: a job that rewrites a file changes it for everyone. They are the way out for the Linux disks that
  cannot clone, which for now install in each copy.
- **Changing the installer of each project** for one with a store of its own: it would no longer be the installation that works on
  the person's machine.

## Consequences

- A new worktree has its dependencies in a second instead of installing them, and hardly takes up any disk.
- What a folder takes up is no longer the sum of its files: the clean-up counts what is shared once, and deletes an environment
  with all its clones.
- The variables of the command and of the session no longer reach the installation: they would change what everyone receives.
- An installation that reads something trun does not see would reach the other worktrees. `share = false` is the way out.
