# Results of 0012 · Dependencies installed once and reused by every copy

Measured on 2026-12-30 on a MacBook Air M2 (8 cores, 8 GB, macOS 27.3) with the real caefy: 103,000 files in
`node_modules`, Prisma in its `postinstall`. The machine that sends and the one that receives are both this one, with a
`TRUN_HOME` for each. The tests used are not in the repository, because they read a project of its own.

| CA | What it asks for | Measured |
|---|---|---|
| CA-4 | what a job writes is seen by nobody else | passes |
| CA-20 | 10 worktrees with 6 schemas take up less than 3 GB | 1.7 GB; with one installation each it would be 13 GB |
| CA-20 | in a new copy, in less than 8 s | from 3.8 to 5.5 s in the nine; installing them, 17 s |
| CA-20 | a branch with one more package adds less than 500 MB | 442 MB; 223 of its 264 packages (1.3 GB) are already there |
| CA-20 | comparing and swapping takes less than 10 s | from 4.1 to 5.2 s |
| CA-15, CA-23 | an environment that has 1.3 GB in common with another: what is announced, within 10 % | 165 MB announced, 180 MB recovered |
| CA-15 | the last one that is left, whole | 1,711 MB announced, 1,720 MB recovered |
| CA-23 | the other one passes its tests afterwards | passes |

What the disk recovers is measured in an APFS volume of its own, where nobody else writes, once it stops giving back.

- **Compacting the git stores is apart.** `trun prune` also compacts them, and with this caefy it gave back 75 MB more, which
  it does not announce: it is not known until it is done.
- **With the computer very loaded** (a load of 20, with other jobs), putting the dependencies in a copy took from 6.8 to 42 s.
- `trun prune --dry-run` takes up to 8 s with ten copies that have just been used, and nothing if they have not changed.

## What a clone costs

Its content takes up nothing, but the disk notes down each file: deleting the clones of an environment of 69,510 files one by one
gives back 24.8, 25.0 and 26.9 MB, and trun counts 26.5 (400 bytes for each file).
