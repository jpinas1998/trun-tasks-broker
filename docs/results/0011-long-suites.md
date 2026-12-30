# Results of 0009 and 0011 · more jobs at once, and more cores for the long ones

Measured by hand on 2026-12-29, for CA-10 of `docs/specs/0009-reserve-what-is-used.md` and for CA-10 and CA-13 of
`docs/specs/0011-more-cores-for-long-suites.md`. The Ubuntu is a mini PC of 16 threads with a budget of 12 cores; the
Mac, a MacBook Air M2 of 8 cores with a budget of 6, on battery and in use.

## The same suite three times in a row (0011, CA-10)

On the Ubuntu, with two suites of a real project, in a `TRUN_HOME` with no history. The tests that fail do so in all
three: the copy had not everything they need.

| Suite | First run | Second | Third | Third against the first |
|---|---|---|---|---|
| Vitest: 8989 passed, 58 failed and 24 skipped each time | 232.8 s with 2 cores | 144.2 s with 4 | 78.7 s with 8 | 34 % (60 at most) |
| pytest: 3754 passed and 17 skipped each time | 150.4 s with 2 cores | 103.8 s with 4 | 103.8 s with 4 | 69 % (75 at most) |

The pytest stays at 4: it did not use up 80 % of them.

## The CPU with as many jobs as fit (0009, CA-10; 0011, CA-13)

`e2e/ca02.py`, 5 minutes each. The limits of RNF-01 are 80 % on average and 5 s in a row above 90 %.

| Machine | Jobs | Average | Longest streak above 90 % | |
|---|---|---|---|---|
| Ubuntu | 3 long suites, one of them with 8 cores | 73 % | 0 s | passes |
| Ubuntu | 16 that wait two thirds of the time, 24 cores granted at once, twice the budget | 53 % | 1 s | passes |
| Mac | 2 long suites, one of them with 4 cores | 79 % | 2 s | passes |
| Mac | 6 that wait half of the time, 12 cores granted at once, twice the budget | 62 % | 1 s | passes |
