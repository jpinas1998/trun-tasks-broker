# 0009 · Reserve the cores each job really uses

**Estado:** en desarrollo
**Asked by:** Joaquín, in the conversation · **Date:** 2026-12-29 · **Branch:** `feat/more-capacity`

It goes after [0008](0008-known-commands.md), which tells Flutter jobs apart, and on top of what
[0005](0005-measure-the-split.md) measures.

## Análisis

What was asked, in their words: "I want all the possible optimisations, to have the most computing capacity"; and, on
being shown the list with "reserve what each job really uses: today 49 % of what is reserved is put to use" in third
place: "go ahead, start with all of them".

**How it works today.** Each machine has a budget of cores (RF-13). A job takes from it all the cores it is granted
(RF-14), and those are also its workers (RF-26) and, on Linux, its limit (RF-25). A `vitest` of one file that uses 0.9
cores takes 2 from the others. Memory is only looked at when it is already short: below 15 %, nobody else gets in (0006,
R-13).

**What the data says** (Ubuntu, the 505 jobs measured on 29/12/2026, since 0005 was installed there):

- They were granted 55.3 core-hours and used 27.6.
- By running that history in order and expecting from each job what R-2 says, 46.8 would have been reserved: 15 % less.
  In 10 jobs it falls short by more than half a core, 0.5 core-hours in all. It is less than the gap suggests because the
  first runs of a command are not known, and because what is expected is on the high side on purpose.

**What is gained.** The 503 jobs of the 29th from 08:45 on, run again with the real planner: 11.8 h of wait with the
rules of that day (12.5 h in reality). With 0008 and the lock by resource, 4.2 h; with this on top, 3.4 h, and the 95th
percentile goes from 118 s to 47 s. With "One per worktree", from 5.1 to 4.3 h. The simulator does not count that more
jobs at once make each one a bit slower: CA-10 and CA-11 do.

**The risk** is putting in more than fits. The CPU already has its brake (RF-15): above 85 % nobody else gets in, and the
jobs weigh less than the person's programs. Memory has the one of 0006 (R-13), which stays as it is. In a simulation of
that same day with what each job took, with between 13 and 22 GB available before any job, the wait goes down in all the
cases and the least memory left is the same as with the rule of today, or 0.2 GB less.

## Alcance

**In:** how many cores each job is expected to use; letting jobs in by it; its setting; and showing it.

**Out:** giving more cores to a job that is alone, or changing its limit while it runs (D-4); expecting something from
the disk or from the memory (D-6); and the order of the queue, which stays the same.

## Reglas

- **R-1** What a job takes from the budget is what it was expected to use when it was queued, or queued again, and it
  keeps it until it ends. If it gets more cores than it asks for (0011), it is what is expected of it with those.
  What it is granted does not change with this: those cores are still its workers and its limit.
- **R-2** What it is expected to use comes from its measured runs of the last 30 days that were launched from this
  machine, ended by themselves and got at least the cores this one asks for, or the whole budget of the machine that
  launches it if it asks for more. The ones that got more than they asked for (0011) only count for that number of
  cores:
  - with 2 or more of that same command (its fingerprint), the largest average of cores among the last 20;
  - if not, with 5 or more of the same runners (0006, R-7) in that project, the average that only 1 in 10 of the last 20
    goes over;
  - if not, what it is granted, as today.

  The average is the CPU time of the run that counted between what that run lasted, without the copy, the installation or
  bringing its files back. It is rounded up to tenths, and it is never less than 0.5 or more than what it is granted.
  The runners of a job start to be stored with this version: until there are 5, what is granted is what is taken.
- **R-3** A job gets into a machine if what it is expected to use fits in what is left of its budget, and then it gets all
  the cores it asks for, or the whole budget if it asks for more. If it does not fit but there is a whole core left or
  more, it gets in with the whole cores that are left, as today, and takes those. With less than one core, it waits, and
  the order of arrival stays as it is.
- **R-4** The cores granted at once on a machine never go over twice its budget: a job that would go over gets what is
  left up to there and, with less than one, waits because of `cores`, and the reason says that the jobs already hold twice
  the budget.
- **R-5** Wherever another rule speaks of the free cores of a machine for a job (RF-47, and 0005 R-5, 0006 R-6 and 0007
  R-10), it is what R-3 and R-4 would give that job: a machine can give it all it asks for if what it is expected to use
  fits. The most idle machine is the one with the most budget left among those that can give it all, and
  if none can, the one that gives the most. Each machine says which `reserve` it has, so
  that the others count the same.
- **R-6** `[admission] reserve = "used"` is the default. With `"asked"`, on each machine, everything is as before this
  spec. It is changed live with `trun config set`; the jobs already running keep what they took.
- **R-7** Whoever launches works out what is expected, also with the cores of its step on that machine (0011), and sends
  it with the job; the machine that takes it uses that number.
- **R-8** `trun status`, `trun top` and the panel show the cores taken from the budget with a decimal, and in each job
  what it was granted and, if it is less, what it is expected to use: "4 cores, about 1.2". The panel also says it of
  each machine: "5.7 of 12 cores", and on its page by project: "1.2 with web". The bars and the free cores are of what is taken: a bar may be shared by several
  jobs, with a line where each one ends. `trun --dry-run` says the number and where it comes from: "its last runs",
  "pytest in this project" or "not known yet", and then `cores_expected` is null; with the cores of a step (0011), "the
  last runs with 4 cores". In `--json` and between machines, `cores_in_use` is still a whole number, rounded up, and the
  decimal goes in a new key, `cores_taken`.
- **R-9** In `trun stats`, what is reserved is what the run that counted took from the budget, and each row also has
  what was granted, in `--json`, as `cores_granted_h`. The jobs from before count what they were granted. What is
  reserved is not compared between days from before and after this version, and the summary says of each machine since
  when, as long as the days it shows or compares are of both kinds; the wait and the rest still are.

## Criterios de aceptación

- **CA-1** Given a command that used 0.8 cores the last three times, asking for 2, and a budget of 6 with 5 cores taken,
  then it gets in, with 2 workers and a limit of 2 cores, and 0.2 are left. If it is expected to use 3, asks for 4 and
  1.5 are left, it gets in with 1 and takes 1.
- **CA-2** Given a new command of a project with 20 runs of vitest, 18 of them at 0.9 cores or less, then it is expected
  to use 0.9; and one of a project without a history takes the 2 it is granted.
- **CA-3** Given a run that was cancelled, that ran out of time, that was not measured or that got fewer cores than are
  asked for now, then it does not count for R-2: with three runs of `pytest` with 2 cores, `trun --cores 8 pytest` takes
  8. In one that was
  repeated, only the run that counted does.
- **CA-4** Given a budget of 12 and jobs that ask for 4 and are expected to use 0.5, then the seventh does not get in
  while the other six run, even if 9 cores of the budget are free, and it says why.
- **CA-5** Given less memory available than `free_ram_pct`, or the CPU above its limit, then nobody else gets in, however
  little it is expected to use.
- **CA-6** Given `reserve = "asked"`, then a job that asks for 2 cores takes 2, and it is noticed by the ones already in
  the queue. The ones running keep what they took.
- **CA-7** Given a job sent to another machine, then it takes there what whoever launched it expects, and both show the
  same number. Given two machines with 1.5 cores left on the first and 4 on the second, a job that asks for 4 and is
  expected to use 0.8 goes to the first one "In my order" and to the second one with "To the most idle one".
- **CA-8** Given a history with what each job used, expecting from each job only what R-2 knew when it was launched, then
  the total wait goes down compared with reserving what is asked for, and no project with more than 25 jobs waits, per
  job, 2 minutes more. The figure of that same history with the earlier rule is stored first.
- **CA-9** Given 50 jobs at once of commands known to use 0.5 cores and that ask for 1, then all of them end, more run at
  once than the cores of the budget and never more than twice as many.
- **CA-10** Given `e2e/ca02.py` with as many suites as reach the ceiling of R-4, 16 on the Ubuntu and 6 on the Mac, that
  wait more than half of the time, then RNF-01 is still met. If it is not, the "twice" of R-4 is lowered before
  installing.
- **CA-11** Given a week of use with days of `"used"` and days of `"asked"`, then what each second of CPU lasts, by
  project, runner and cores granted, is not more than 10 % higher with `"used"`. If it is, the person is told, with the
  figures.
- **CA-12** Given `trund` restarted with jobs running, then each one keeps taking what it took.
- **CA-13** Given jobs that take 0.5, 1.2 and 4 cores of 12, then the console and the panel say "5.7 of 12", with 6.3
  free, and `trun stats` reserves 5.7 cores for each hour they run. In the first week with this version, the summary
  compares the wait with the week before, and not what is reserved.

## Diseño

- `internal/history`: `Expected(project, fingerprint, runners, cores)` next to `Usual`, with a column for the runners of
  all the parts of a job, which today is not stored, and another one for what was taken.
- `internal/plan`: `Job` gains `Expected`, in tenths of a core, and `Machine.Taken` adds up tenths. A single function says
  what a machine would give a job (R-5), and `roomFor`, `decide`, `wasted`, `keeps`, `Try`, `finishing` and
  the trials use it. Without
  I/O, as until now.
- `internal/daemon`: `Request` and `RunningJob` carry the number.
- `internal/simulate`: each job of the history gains what it used. It is taken again from today's `trun.db`, with `fvm`
  counted as Flutter (0008) and the root of the worktree as the folder.
- `scripts/`: the query of CA-11. `e2e/ca02.py`: it measures on Linux as well, and has suites that wait.
- Panel and console: shared bars and the decimal. No new control: the setting is only in the configuration.

## Plan de pruebas

| CA | Test |
|---|---|
| CA-1 | `internal/plan/cores_test.go` and `e2e/taken_test.go` |
| CA-2 | `internal/plan/cores_test.go` and `internal/history/history_test.go` |
| CA-3 | `internal/history/history_test.go` |
| CA-4 | `internal/plan/cores_test.go` |
| CA-5 | `internal/plan/cores_test.go` |
| CA-6 | `e2e/taken_test.go` |
| CA-7 | `internal/plan/cores_test.go` and `e2e/taken_test.go` |
| CA-8 | `internal/simulate/rule_test.go` and `internal/simulate/steps_test.go`; `TRUN_SIMULATE=100` for the figures of "Resultado" |
| CA-9 | `e2e/taken_test.go` |
| CA-10 | manual: `e2e/ca02.py --waiting`, 5 minutes with 16 suites on the Ubuntu and with 6 on the Mac; the figures, in `docs/results/0011-long-suites.md` |
| CA-11 | manual: `scripts/reserve-week.py` after a week, changing the setting each day, saved in `docs/results/` |
| CA-12 | `e2e/taken_test.go` |
| CA-13 | `internal/history/measures_test.go`, `e2e/browser_split_test.go` and `e2e/taken_test.go` |

## Impacto

- `docs/SPEC.md`: 1.4, 2, 3.3, RF-09, RF-14, RF-47, the setting in 6.2, the columns in 6.5, the screen P-01, the
  risks table (the budget is no longer a fixed ceiling) and the change table. The rules 0005 R-5, R-15 and R-16
  point here, and 0003 R-2, 0004 R-4 and 0005 R-8 and R-10 are brought up to date.
- The database gains columns: nothing in it is lost, and an earlier version still reads it.
- More jobs at once: more memory and more disk in use. The disk of the Ubuntu is already loaded by `flutter test`, which
  is being fixed in its project.
- On the Mac, a job that starts with the CPU above 60 % goes to the E-cores (RF-24): CA-10 and CA-11 watch it.

## Preguntas abiertas

None.

## Decisiones

- **D-1** (al escribirla) Is it learned by command only, or also by runner? → Both, first the command (R-2).
  - Por qué: agents test different files each time, and only 3 in 10 jobs repeated a command.
  - Otras opciones: B) only by command: it falls short less often and frees less.
- **D-2** (al escribirla) Why the one that only 1 in 10 goes over, and not the average? → To fall short seldom (R-2).
  - Por qué: with 1 in 4 some 3 core-hours more would be freed, and it would fall short in almost twice as many jobs.
  - Otras opciones: B) 1 in 4.
- **D-3** (al escribirla, delicada) Is it on by default? → Yes, with a setting to go back (R-6).
  - Por qué: it is what was asked for, and the CPU and memory limits still hold back.
  - Otras opciones: B) off, and each machine switches it on.
- **D-4** (idea) Give more cores to a job that is alone on the machine? → Not here: 0011 does it for the suites that gain from it.
  - Por qué: measured with `flutter test`: with 8 cores instead of 4 it goes from between 37 and 54 s to between 30 and 36 s, and the next one to arrive finds them taken. Most jobs do not even use the ones they have.
  - Otras opciones: B) let the limit go up while there are cores to spare, without changing its workers.
- **D-5** (al escribirla) Why a ceiling of twice the budget? → So that a wrong expectation cannot fill the machine at once (R-4).
  - Por qué: the CPU limit is only noticed once the load is there, and jobs may get in every 1.5 s.
  - Otras opciones: B) no ceiling.
- **D-6** (ronda 2) Is the memory a job will reach also expected, before letting it in? → No: only today's 15 %, looked at with what there is.
  - Por qué: the first draft had it. Simulated twice, it almost always made the wait worse, in some cases ten times: what is measured adds up several times the memory the processes share, and a long job would hold its peak all the time.
  - Otras opciones: B) expect it, once it is measured without repeating the shared memory.
- **D-7** (ronda 2) Do small jobs overtake one that does not fit? → No: the order of arrival stays (R-3).
  - Por qué: one whole core is enough to get in, so that wait is short, and overtaking could leave a big one waiting on and on.
  - Otras opciones: B) let them for 5 minutes.
- **D-8** (ronda 1, delicada) Which runs count? → Only measured ones launched here, with at least the cores that are asked for now, and only the one that counted (R-2).
  - Por qué: 3,392 of the 3,918 stored have no measure, and one that got 1 core of 4 teaches that it uses 1. It frees less (15 % instead of 20) and falls short half as often.
  - Otras opciones: B) also the ones with fewer cores.
- **D-9** (ronda 1) The last 5 runs of a command, or the last 20? → 20 (R-2).
  - Por qué: with a busy disk everything takes longer with the same CPU, the average goes down and even more get in. Looking further back slows that down, and today it costs nothing.
  - Otras opciones: B) what ran on a crowded machine can raise what is expected, never lower it.
- **D-10** (ronda 1) What are "free cores" for the other rules? → A single meaning: what the job would get (R-5).
  - Por qué: if only the way in changed, trun would choose the wrong machine and the time "with room" would not be true.
  - Otras opciones: B) change only the way in.
- **D-11** (ronda 1) Is the setting in the panel? → No, only in the configuration (R-6).
  - Por qué: it is a way back, not something to be adjusted.
  - Otras opciones: B) on the page of each machine.
- **D-12** (al escribirla) Is what a job takes corrected if it uses more than expected? → No (R-1).
  - Por qué: the CPU limit already sees it, and the next time it is expected to use more.
  - Otras opciones: B) raise it with what is seen every 5 s.

- **D-13** (ronda 2) How is it known whether it makes the jobs slower? → By changing the setting each day for a week, and comparing what a second of CPU lasts (CA-11).
  - Por qué: only 3 of 2,357 commands are repeated enough to compare their duration, and the week before does not have 0008 either.
  - Otras opciones: B) only the test with four suites at once (CA-10).
- **D-14** (al escribirla) How many runs are enough to trust them? → 2 of the command, or 5 of its runner (R-2).
  - Por qué: in the history, asking for more leaves most of the jobs without a number.
  - Otras opciones: B) 3 and 10.

- **D-15** (al escribirla) Does "reserved" change its meaning in `trun stats`? → Yes: what was taken, and what was granted goes apart (R-9).
  - Por qué: it is what stops others from getting in. Part of the 49 % that was seen will go up only because it is counted in another way: the summary says so.
  - Otras opciones: B) leave "reserved" as it is and add what is taken as something new.
- **D-16** (al programar) With which history is it checked that the wait goes down? → With all of it, from 25/12 on (CA-8).
  - Por qué: it is the one in the repository (0005, R-14). Only 557 of its 4,461 jobs, those of the 29th, have a measure, so the gain in it is small. The figure of the 29th alone is in "Resultado".
  - Otras opciones: B) only the jobs of the 29th: a bigger gain, over ten hours of a single machine.

## Solución

- `internal/plan/cores.go` holds what is new: `Tenths`, tenths of a core counted as a whole number, so that adding them up
  never leaves crumbs; `Expect`, which is R-2 over the averages it is given; and `gives`, the only function that says what
  a machine would give a job (R-3 to R-5). The rest of the planner asks it.
- `internal/history` looks for the averages with two queries, by command and by the runners of all the parts of the job,
  and keeps what each job took (`cores_taken`), its runners (`kind`), how long its command ran (`ran_ms`) and whether its
  machine was with `"used"` (`by_use`), which is what CA-11 compares. The usage of a day says whether it was counted by
  what was taken: that is how the summary knows since when it does not compare (R-9).
- What a job is expected to use is worked out when it is queued and when it is queued again, and goes with its order to
  the other machine (`cores_expected`). A daemon that restarts is told what each job took by the `trun` that is still
  running it (CA-12).
- In the panel, a shared bar is a gradient with a colour for each job, from below, with a line where each one ends; what
  is left of it is grey only if a job can take it.
- The simulator expects from each job what was known by then: it goes back over the ones that had ended.

## Resultado

CA-8, in the simulator of the project. The history has 4,461 jobs, from the 25th to the 29th, but only the 557 of the last
day have a measure of what they used, so the gain in all of it is small.

| Setting | Wait, reserving what is asked → what is used | 95th percentile |
|---|---|---|
| By what each one uses, the whole history | 77 h 03 m → 76 h 25 m | 407 → 398 s |
| One per worktree, the whole history | 89 h 40 m → 89 h 04 m | 506 → 504 s |

A single day says little: one job that ends sooner may leave its cores to another one that takes them all for half an
hour. So the day that was measured, 11 hours and 610 jobs of the Ubuntu alone, was played again 100 times
(`TRUN_SIMULATE=100`), in each one with every folder up to half an hour sooner or later:

| Setting | Wait, on average | How often it is not worse |
|---|---|---|
| By what each one uses | 12.8 → 10.2 h, 21 % less | 91 of 100 |
| One per worktree | 15.6 → 13.0 h, 16 % less | 88 of 100 |
| One per project | 38.1 → 36.1 h, 5 % less | 81 of 100 |

Waiting for each other still weighs much more than the cores (0006 and 0008).

CA-10, by hand on both machines, in `docs/results/0011-long-suites.md`: with twice the budget granted, the CPU stays at
53 % on average on the Ubuntu and at 62 % on the Mac. Left to check by hand: CA-11, after a week of use.

## Registro del ciclo

| Fecha | Fase | Resultado |
|---|---|---|
| 2026-12-29 | análisis | Half of what is reserved is used. What can be known beforehand would free 15 %, not 50 %: the figure given in the conversation was too good |
| 2026-12-29 | especificación | 9 rules and 11 criteria |
| 2026-12-29 | ronda 1 | 1 serious, 9 important and 7 minor, all accepted: a job waiting for memory stopped all the ones behind it, the runs that count were not said, "free cores" had two meanings, memory was not in the simulation and two criteria could not be checked. The figures were worked out again: 15 % less reserved, not 22. 11 rules and 14 criteria are left |
| 2026-12-29 | ronda 2 | No serious ones, 8 important and 3 minor, all accepted. Expecting the memory is taken out, after simulating it again: it made the wait worse, and six of the findings go with it. Runs with fewer cores than are asked for now no longer count. 9 rules and 13 criteria are left |
| 2026-12-29 | ronda 3 | No serious ones, 2 important, both of them criteria that would have checked nothing, and 4 minor, all accepted |
| 2026-12-29 | especificación | The figures of the wait were worked out again, with the root of the worktree as the folder: 3.4 h and not 2.7 |
| 2026-12-29 | aprobación | Joaquín: "si", in answer to "Do you give me the OK to program 0008, 0009 and 0011 in trun […], each thing in its branch and without a push? With that OK, splitting jobs between the two machines is left for later", after the three reports |
| 2026-12-29 | desarrollo | The 9 rules. The figures, with the rules of 0008 already in, are lower than the ones expected |
| 2026-12-29 | puerta | On the Ubuntu, 16 of 16. The simulations are played once and at the same time: with the race detector they took 85 s and now 32 |
| 2026-12-29 | revisión, vuelta 1 | `reviewer`, `spec-checker`, `docs-sync`, `ux-reviewer` and `ui-reviewer`: no serious one in the code, 3 texts that misled, 15 important and 30 minor. Fixed: 13 lines could be broken without any test failing, and each one has its test now; bringing the files back counted as running, and what it used came out low (`ran_ms`); `scripts/reserve-week.py` told the days apart by their jobs, and now each one keeps its setting (`by_use`); `--waiting` did not reach twice the budget; a machine that takes no jobs painted grey what was left of a bar; the jobs that share a bar were only told apart by the colour; the reasons said "no free cores" with 0.3 free; "in use" was said of what is only expected; and the summary did not say since when it is counted this way until there were two whole weeks. Left as they are: two quick failures teach little, and the next run corrects it; and `python` or `make` are one runner, whatever they run |
| 2026-12-29 | pruebas | CA-10 by hand, with twice the budget granted: 53 % of CPU on average on the Ubuntu and 62 % on the Mac |
| 2026-12-29 | revisión, vuelta 2 | With 0011, `reviewer`, `spec-checker` and `docs-sync`: nothing in its code. Fixed: how many suites CA-10 asks for, and that the page of a machine splits what is taken by project (R-8) |
