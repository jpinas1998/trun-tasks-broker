# trun-tasks-broker

trun is a local broker of heavy jobs (tests, builds, scripts) for coding agents.
It shares the work out among one person's machines (Mac and Linux; Windows, later) and has a web panel.

## The specification rules

- The full specification is in `docs/SPEC.md`. It is the only source of truth of the project.
- Before implementing something, read the requirements (RF-xx, RNF-xx), the screens (P-xx) and the acceptance criteria (CA-xx) that affect it.
- Implement nothing that is not in the specification. If something is missing or ambiguous, ask before writing code.
- If a change alters the scope, a requirement or a screen, update `docs/SPEC.md` first (its change table included, section 10.6) and then the code.
- Every commit and every pull request says which RF, RNF and CA it touches.
- A milestone (H1, H2, H3, section 9.1) is only closed when all its acceptance criteria pass.

## Decisions already made

- Language: Go. A single binary `trun` that is also `trund` and `trun hook`, with the web panel embedded.
- Everything written in the repository is in English (RNF-18).
- Between machines: an encrypted connection of its own, over the local network rather than over Tailscale (`docs/adr/0001-own-channel-between-machines.md`).
- Default concurrency: on each machine, a job waits only for cores, unless another one is known to use the same thing (`docs/adr/0003-lock-by-resource.md`, amended by `docs/adr/0005-what-is-unknown-does-not-wait.md`).
- Copying the code to another machine: a git store of its own per folder in `~/.trun/objects`; the person's repository (or its `.git`) is never touched and nothing is pushed to GitHub (`docs/adr/0002-copy-with-its-own-git-store.md`).
- What is installed on another machine: once in `~/.trun/store`, and each copy has a clone of its own (`docs/adr/0004-dependencies-are-cloned.md`).

## Order of work

The milestones of section 9.1: H1 (local core), H2 (several machines and panel), H2b (Windows) and H3 (watchdog).

## Rules for agents

@AGENTS.md
