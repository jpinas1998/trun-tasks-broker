# Contributing to trun

Read [`AGENTS.md`](../AGENTS.md) first: it is short, and it is for people too. [`docs/SPEC.md`](../docs/SPEC.md) says
what trun does and why, and it is changed before the code.

## Before writing code

- A new feature, or a change of behaviour somebody will notice, starts with a spec in `docs/specs/` and an OK. A small fix
  does not. The whole cycle is in [`docs/development-cycle.md`](../docs/development-cycle.md).
- Everything in the repository is in English.

## To try it

You need Go, at the version of `go.mod`, and a Mac or Linux.

```
make test
```

Never test against your own `~/.trun`, `~/.claude` or `~/.codex`: the tests use folders of their own, and so should you
(`TRUN_HOME`, `HOME` and `TRUN_NO_SERVICE=1`). `make install` replaces the trun of your machine.

## Commits and pull requests

- [Conventional Commits](https://www.conventionalcommits.org) with a scope, in English, in one line, saying which
  requirement (RF, RNF) or criterion (CA) it touches: `fix(cli): … (RF-74)`.
- The quality gate has to be green: `harness gate feature`. A red check is fixed, not skipped.
