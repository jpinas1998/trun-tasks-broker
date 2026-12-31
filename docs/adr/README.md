# Architecture decisions (ADR) of trun

One per far-reaching decision, numbered with four digits (`NNNN-short-title.md`): context, decision, alternatives
discarded and consequences. A spec that changes a far-reaching decision also has its ADR. The decisions common to the
organisation are in Cosmas-Tech/.github › `adr/`.

| ADR | Decision | State |
|---|---|---|
| [0001](0001-own-channel-between-machines.md) | The machines talk over a connection of their own, not over SSH | accepted |
| [0002](0002-copy-with-its-own-git-store.md) | The code is copied with a git store of its own, outside the repository | accepted |
| [0003](0003-lock-by-resource.md) | Only the jobs that use the same thing wait for each other | accepted, amended by 0005 |
| [0004](0004-dependencies-are-cloned.md) | Dependencies are installed once and each copy has a clone | accepted |
| [0005](0005-what-is-unknown-does-not-wait.md) | What trun does not know does not wait for its project (amends 0003) | accepted |
