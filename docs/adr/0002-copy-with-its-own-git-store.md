# 0002 · The code is copied with a git store of its own, outside the repository

**State:** accepted · **Date:** 2026-12-25 · **Spec:** [0003](../specs/0003-jobs-on-other-machines.md)

## Context

A job that runs on another machine needs the project just as it is on disk: what is saved but not committed, the new files
and the exact bytes. The person's repository cannot be touched, as an agent may be using it at the same time, and only
what changes should travel.

## Decision

A git directory per folder, in `~/.trun/objects/<fingerprint>.git`, with the folder as its work tree (`--git-dir` and
`--work-tree`). It is kept between jobs so that only what changes is read again.

- Its `info/attributes` turns off filters, line endings and `ident` (`* -text -filter -ident -working-tree-encoding`), with
  `core.ignorecase` and `core.autocrlf` set to `false`, no hooks and the repo's `info/exclude`. What git tracks even
  though it ignores it is added by force.
- A loose commit travels, with no parent: `git pack-objects --thin` against the last copy the destination has. There,
  `read-tree --reset -u` and a deletion of our own of what is left over, which respects dependencies and caches.
- Before each copy, the names that do not come out just so when listing the folder are taken out of the index: on a Mac,
  the old name of a file renamed only in its capitals still answers.
- If the project uses git, the copy has a `.git` of its own, made again on each job: the index of the store, its objects
  read-only (`alternates`), what is ignored here and the branch here, with no commit at all. `git ls-files` answers the
  same as here. With a made-up commit, a build would store a number that is not its own without a warning; this way it
  fails.
- The one that reads the project and writes the outputs is the `trun` command, with the permission of your terminal, never
  `trund`: macOS protects Documents, Desktop and Downloads, and a service cannot read them without asking for permission.

## Alternatives discarded

- **`git stash create` or another index of the repository itself:** it writes objects in the person's `.git` and applies
  its filters, so it does not arrive byte for byte.
- **rsync:** not every system has it, and it goes over the whole project on both sides each time.
- **Pushing to GitHub:** half-done code would leave the machines.

## Consequences

- A folder without git is copied just the same, and any version of git will do.
- The store takes up disk on the machine that launches, and the copies, on the ones that run: they clean themselves up
  (0003, R-15).
- A command that looks at the history cannot run on another machine (0003, R-8), and there `git diff` compares with the
  copy, not with the last commit.
