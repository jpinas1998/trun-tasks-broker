# Results of 0016 · a job waits only for cores

Measured for CA-7, CA-14 and CA-15 of `docs/specs/0016-wait-only-for-cores.md`. The Ubuntu is a mini PC of 16
threads with a budget of 12 cores.

## The wait in the simulator (RNF-25)

The same jobs through the planner of before and of now (`go test ./core/simulate`). It counts neither the CPU limit nor
the jobs repeated alone, so the proportion is what matters.

| Jobs | Before | Now | |
|---|---|---|---|
| The ones kept in the repository | 79.1 h, 95 % within 425 s | 39.0 h, 95 % within 181 s | −51 % |
| 4,859 of both machines, from 29 to 31/12 | 65.3 h | 24.1 h | −63 % |

## The ports on a Mac (CA-7)

On 2026-12-31, on a MacBook Air M2 with macOS 27.3.1, where the ports are read with `lsof` and not from `/proc`. The
tests of ports of `core/proc`, `core/daemon` and `e2e`, compiled on the Ubuntu and run in a temporary folder, all pass,
also with the real binary. The rest of the tests were not run there.

## The CPU with scripts next to the suites (CA-15)

On 2026-12-31, `e2e/ca02.py --scripts 4 --minutes 30` in a `TRUN_HOME` with no history: two `pytest -n auto` and two
`vitest run` in a loop, and in each of their folders a script that trun does not know, with 4 processes. The limits of
RNF-01 are 80 % on average and 5 s in a row above 90 %.

| Jobs | With an exit other than 0 | Average | Maximum | Longest streak above 90 % | |
|---|---|---|---|---|---|
| 731 | 0 | 74 % | 100 % | 5 s | passes, with the streak right at the limit |

- **They did run at once:** in 18 of 20 looks, one every 2 s, there was a script next to a suite, and in 8 both were
  of the same folder. Since then `e2e/ca02.py` counts it on its own, and does not pass if they are less than half.
- **The machine was not free:** 9 jobs of other sessions ran in that half hour under another trund, which does not share
  its budget with the one of the trial. They took about 14 % of the CPU, and it is in the figures above.
- **The wait:** a median of 12 s, and 95 % within 25 s. No time waiting with free cores.

## Two days of use (CA-14)

Pending: `trun stats --days 2`, from 2027-01-02 at 19:10 on. Each job has to wait at least 40 % less than before, and
less than 2 % of the ones that can be repeated may end "unchecked".

- **Installed** on both machines on 2026-12-31 at 19:08, compiled from `4f90502`, with nothing running nor queued.
- **Checked then:** a job sent each way, and on each machine two scripts of two worktrees of one project at once. They
  are 6 jobs of a few seconds, and they are in the history.
- **Before:** 67 s per job in the 4,859 of 29 to 31/12; 65 s in the 3,791 of the two days before installing it.
