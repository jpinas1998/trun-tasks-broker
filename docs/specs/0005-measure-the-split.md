# 0005 · Measure how jobs are shared out: how long they wait, why, and whether it gets better

**Estado:** en desarrollo
**Asked by:** Joaquín, in the conversation · **Date:** 2026-12-28 · **Branch:** `feat/stats-waiting`

It is the first of three that go in this order: this one, [0006](0006-lock-by-resource.md) (what can run at once) and
[0007](0007-ready-environments.md) (the environments on the other machines). It goes first so that there is something
to compare with.

## Análisis

What was asked, in their words: "I need to make it solid and professional. and be able to measure it and guarantee
that it works and is not a bottleneck"; and "maximise the performance between the connected machines".

**What the data says.** History of 2,244 jobs launched from the Ubuntu between 25 and 28/12/2026:

- 65 h queued (56.5 before starting and 8.5 to be repeated) for 56 h of running. Half of them do not wait at all; one
  in twenty, more than 10 minutes.
- To find out why they waited, loose texts of the journey had to be read and the queue simulated separately: trun does
  not store it.

**What is measured badly today, or not at all:**

- What is cancelled or abandoned in the queue does not appear in `trun stats` or reach the other machines:
  `internal/history/everyone.go` (`Finished` and `ClosedSince`) only reads what has a start. Those are just the ones
  that may have waited longest, so the figures come out better than they are.
- "CPU HOURS" are duration × granted cores (`Stats`), not CPU used: a job with 4 cores that uses one counts as four.
- The wait comes out as a mean. With waits of 0 s and of 50 min, the mean describes nobody. And in a job that is
  repeated here it includes the time it ran on the other machine, because the start is set again
  (`internal/daemon/reserve.go`, `admit`).
- That start is kept in memory on admission and on disk later. If `trund` stops in between, it is lost: "#3 could not
  be saved: sql: database is closed", and the other machines never know how it ended. `TestPanelRestart` failed
  because of this 1 time in 7.
- CA-23 measures the overhead without the pause between jobs (`admit_spacing_s = 0`). With the real one, 1.5 s, 50
  minimal jobs launched at once take 89 s instead of 2.
- There is no continuous integration, although RNF-22 asks for the coverage report in it. `internal/daemon` and
  `internal/client` come out at 5 % and 7 % because the e2e cover them, and those do not count.

**Discarded:** a separate metrics service (Prometheus or the like). Everything is already in the history of each
machine.

## Alcance

**In:** storing why each job waits and how much it really uses; losing none of them; `trun stats` and the History of
the panel with what matters; three targets in sight; the simulator as a fixed test; and the tests on every pull
request.

**Out:** changing how jobs are shared out (0006 and 0007); removing or shortening the pause between jobs (D-6); new
charts; and the 30-minute test of CA-02 of the SPEC, which is still pending in H1.

## Reglas

Losing nothing:

- **R-1** Every job asked for stays in the history with its end, also if it left the queue: cancelled, abandoned
  (`--max-wait`, or whoever launched it died) or without a machine. It reaches the other machines all the same. In the
  History of the panel it still does not count as a job (0004, R-10); it is counted apart, as "left without starting".
- **R-2** The start of a job is stored on disk before it is told to start, and on stopping `trund` does not close the
  history until it has stored what it has halfway. If the disk does not let it store, the job runs all the same and
  that is noted in `daemon.log` (RNF-06).
- **R-3** If `trund` stops or dies, a job that asks for its turn again keeps its number and the time it had waited: it
  is the same job, not another one. Also if `trund` does not come back and the job runs without it (RF-11). The time
  waited and its causes are stored on disk when the cause changes and every 15 s; what is missing after a restart
  counts as `stopped`. What had started and does not come back is closed as `cancelled`, with the reason "trund
  stopped", and does not count as a failure; what was in the queue, as `abandoned`, at the last time stored. Both
  reach the other machines, and if one taken as gone comes back, it stops counting as gone on all of them.

Why a job waits:

- **R-4** The wait of a job is the sum of its times in the queue, in all its rounds: before starting, to be relaunched
  and to be repeated. It does not include copying, installing or running. For each one it is stored how much was due
  to each cause, and the causes add up to the wait:

  | Cause | When |
  |---|---|
  | `resource` | another job uses the same, there is a limit per project, or it waits to run alone (0006); and which one, with its machine and its number |
  | `folder` | another job uses its folder (0006, R-4), or its copy on that machine (0003, R-12) |
  | `cores` | what it is expected to use does not fit and no whole core is left, or the jobs already hold twice the budget (0009, R-3 and R-4) |
  | `cpu` | the CPU is above the limit |
  | `memory` | there is little memory left (0006) |
  | `pause` | the pause between two jobs (RF-16) |
  | `turn` | another one ahead waits for that same room; if what holds that one is `pause`, `reply` or `stopped`, the cause is that one's |
  | `reply` | another machine has been asked for room and has not answered yet, or says no without any other cause |
  | `environment` | that machine is preparing the environment (0007) |
  | `machine` | that machine takes no jobs |
  | `stopped` | the queue is paused, or trun is starting or updating |

  At each moment there is a single cause: `stopped`, if the queue is stopped; `reply`, if there is a request without
  an answer; and if not, that of the first machine of the list that can do the job. If the other machine held the
  request, it says for how long and because of which cause, also when it gives room, and those seconds go to that
  cause.
- **R-5** The time **waiting with room** is stored apart: the seconds in which some connected machine, also the one
  that launches, with "Use" switched on and not held back by CPU or by memory, could have given it all the
  cores it asks for, or its whole budget if it asks for more (0009, R-5). It counts even if that machine could not do
  it, and it is split by reason ("uses the same as another job", "can only run where it was launched: uses localhost:3000", "the
  environment is missing"…); if there were several, that of the first of the list. The times of `pause`, `reply` and
  `stopped` do not count. It is the figure that says whether machines are being wasted.

How much is used:

- **R-6** For each job, the CPU really used is stored, with its child processes, and the maximum memory of its whole
  tree. The tree is looked at every 5 s. The CPU is the larger of what the system says at the end and what the tree
  adds up to, because the system does not count the children of what is cut off. What could not be measured comes out
  as "not measured", never as 0. If there were several runs, the CPU adds them up, with that of the runs that were not
  valid kept apart, and the memory is the largest. The tree is also looked at just before cutting it off.
- **R-7** In what a person reads, "CPU used" is this, and what is called "CPU HOURS" today becomes "reserved cores".
  The jobs from before this version only have the second one, and the two are not mixed in the same sum.

What is shown:

- **R-8** `trun stats` starts with a summary of the period, with the previous one of the same length beside it (what is
  reserved, only if both are counted the same way: 0009, R-9): how
  many jobs and how many left without starting; the median wait, the 95th percentile and the worst one; the wait by
  cause, from most to least, with the project and the job that caused the most waiting; the time waiting with room, by
  reason; for each machine, what share of its cores was reserved while it was on, also counting the runs that turned
  out not to be valid, the copies and the installations; how many went out to another machine, how many were repeated
  and why; and how many had `--local`, with the three most frequent reasons and "others". A day switched off counts as
  0 s on, and is compared all the same. If the data of a day has not arrived from a machine, it is said which one, and
  neither its usage nor the totals are compared. Below, today's table, with the median wait and the 95th percentile
  instead of the mean, and the maximum memory.
- **R-9** The wait, its causes and the targets count all the jobs asked for; the ones that left, until they left.
  Duration, failures and CPU, only the ones that started. The duration is that of the valid run, without the
  times queued afterwards. A job counts in the period in which it ended or left; one still in the queue, in the
  current one, with what it has waited so far. The ones from before this version have no causes and do not go into
  them or into the targets: the summary says since when it is measured.
- **R-10** `trun stats --json` still gives today's list: the same keys, in English (D-15), and new ones in each row. `cpu_hours` is still
  what was reserved, which since 0009 (R-9) is what was taken from the budget, and the help says so; what was granted is
  `cores_granted_h`, and what was used, `cpu_used_h`. Only `mean_wait_s` changes, which in the new
  jobs is that of R-4. The summary comes out with `trun stats --summary --json`.
- **R-11** The History of the panel shows that summary in a block, "How the split is going", with the targets.
  Pressing a cause, or a reason of waiting with room, shows the jobs that waited because of it, from the one that
  waited the most to the one that waited the least.
- **R-12** There are three targets, over the last 7 days of all the machines, the same for all of them. Each one says
  whether it is met and, if not, the cause that weighs most. `stopped` does not count in any of them:
  - 95 % of the jobs asked for wait less than 60 s. One that runs out of `--max-wait` counts as having gone over 60.
  - Less than 10 % of the wait is waiting with room, or less than 10 minutes in total.
  - Less than 5 % of the ones that go out to another machine end up on another one because of something of that
    machine: it comes out worse there than where it was launched, it does not even load, or a program or a dependency
    is missing. Copies that fail and network cut-offs are shown apart.

  With fewer than 50 jobs, "There are not enough jobs yet" is said, with neither a pass nor a fail. In the third one,
  the ones that went out are what counts.
- **R-13** The targets only inform: they do not change how jobs are shared out, they block nothing and they do not
  notify the agent.

Not getting worse:

- **R-14** A test runs a real history through `internal/plan` again and fails if the total wait, or the 95th
  percentile, comes out more than 5 % worse than the stored one. If it comes out more than 5 % better it also fails,
  until the new figure is stored: otherwise, what was gained could be lost with nobody seeing it. Raising it has to be
  said in the spec that causes it. The test takes less than 10 s.
- **R-15** That history goes in the repository with nothing that identifies anyone: no commands, no paths, no names of
  projects, branches or machines. Only the cores of each machine and, for each job: when it arrived, counted from the
  first one; a number for the project, for the folder, for the command and for the machine that launched it; the kind
  of runner; whether it shares anything or writes in its folder (0006); the cores, how many it used (0009) and how many it could use up (0011); whether it could go out; how long
  it took on each machine, marked as estimated where it did not run; and if it never got to start, how long it waited
  until it left.
- **R-16** Another test launches 50 jobs at once with the default settings, without touching the pause. It fails if
  any does not finish, if they take more than 120 s in total, if more run at once than fit (0009), or if the causes do
  not add up to the wait measured from outside, from launching it until the command starts, with a margin of 1 s per
  job. What the system takes to start it once admitted, 5 s at most, is left out; without leaving it out, half of them
  still have to add up.
- **R-17** On every pull request, `go vet`, the tests and the e2e run on Linux, with a coverage report that also
  counts what the e2e go through. It fails below 80 % in what RNF-22 says.

## Criterios de aceptación

- **CA-1** Given a job cancelled after waiting 5 s in the queue, then it comes out in `trun stats` as one that left
  without starting, with its wait and its cause, on this machine and on the others; and in the History it does not add
  up as a job.
- **CA-2** Given `trund` stopped, and also killed with `kill -9`, right after admitting a job, 3 times each in the
  tests and 50 by hand, then the other machines always know how it ended, and on stopping `daemon.log` never says
  "could not be saved".
- **CA-3** Given a restart with 3 jobs queued, then 3 rows are left, not 6, with the same number and the wait from
  before and after the restart added up, with its causes; and none counts as a failure. If `trund` cannot come back, a
  queued job runs here and a single row is left.
- **CA-4** Given a job that waits 4 s for another one that uses the same and then 3 s because there are no cores, then
  4 s of `resource` are recorded, with the machine and the number of the other one, and 3 s of `cores`, with a
  margin of 1 s.
- **CA-5** Given a job with no queue that runs for 10 s on another machine, fails, waits 3 s and is repeated here,
  then its wait is 3 s. Given one that runs for 10 s there, fails and uses up 5 minutes of `--max-wait` to be
  repeated, then its duration is 10 s and its wait, 5 minutes.
- **CA-6** Given a machine that takes 5 s to answer and in the end does not, then they are 5 s of `reply`, even if the
  job runs here. Given 3 jobs of 3 projects that go at once to another machine with room for all of them, or that run
  here, then there are about 4.5 s of `pause` and less than 1 s of `reply`.
- **CA-7** Given a job with `--local --reason "uses localhost:3000"` that waits 5 s here, with this machine full and
  another one with all its cores free, then they are 5 s of waiting with room, with that reason; also if the other one
  has 3 cores in total and the job asks for 4; and with both full, 0. If it waits for another one that uses the same
  with free cores here, it counts, with its own reason.
- **CA-8** Given a program that uses 2 cores for 10 s and writes to 500 MB of memory, on this machine and on another
  one, then between 18 and 22 s of CPU and between 450 and 600 MB are recorded. Given `sh -c` with a child that uses
  one core, cancelled after 20 s, between 15 and 22 s of CPU. Given one of 1 s, its memory comes out as "not
  measured".
- **CA-9** Given a history from the earlier version, then `trun stats` shows it, the CPU used comes out as "not
  measured" and `--json` gives the same figures, with the names of D-15. And on going back to the earlier version with jobs
  that did not start, its figures are the usual ones.
- **CA-10** Given a machine that receives jobs from the others with the earlier version and is then updated, then it
  ends up with the same measures and the same targets as the others.
- **CA-11** Given 100 jobs with known waits, then the median, the 95th percentile, the worst one and the split by
  cause are the ones worked out by hand; and given a job that ran on another machine and was not valid, its cores
  count there. If a machine was off for a day, it is compared; if its data has not arrived, it is not, and that is
  said.
- **CA-12** Given 90 jobs with no wait and 10 cancelled after 20 minutes in the queue, or 10 that are still in it,
  then the first target is not met, and the cause and which job brought it about are said, the same on all the
  machines; nor is it if they are 10 that run out of `--max-wait 30`. With 49 jobs, "There are not enough jobs yet".
- **CA-13** Given 50 jobs launched in one go with free cores, which only wait for the pause, then the second target is
  met; with 30 minutes of waiting with room out of 60, it is not; nor with 2,000 jobs of which 40 wait 20 minutes with
  another machine free. Given 100 that go out and 6 that end up here because the environment is missing there, the
  third one is not met; if the 6 are network cut-offs, it is.
- **CA-14** Given a planner with a wait 6 % worse than the stored one, then the test of R-14 fails; with 4 %, it
  passes; and with 6 % better, it fails until it is stored.
- **CA-15** Given the history that goes in the repository, then a test checks that it only has the fields of R-15, all
  of them numbers, yes or no, or from a closed list.
- **CA-16** Given 50 jobs at once from 5 projects with the default settings, then R-16 holds.
- **CA-17** Given a pull request with a broken test, then the check comes out red; and the coverage report of
  `internal/daemon` already counts what the e2e cover.
- **CA-18** Given the same 6 jobs with the earlier version and with this one, then the difference is less than 2 % of
  a core, adding up `trund`, the `trun` ones and the ones that run.

## Diseño

- `internal/plan`: `roomFor` and `decide` already know why a job does not get in; they also return a cause from the
  list of R-4, not only the text. The planner adds up the seconds with the time it is given: it still has no clock of
  its own. The answer from another machine (`givesRoom`) carries the cause, and for how long it held the request.
- `internal/daemon`: `admit` stores before answering; on stopping, it waits for what is halfway; and whoever asks for
  a turn again sends the number it had.
- `internal/history`: new columns for the causes, the time waiting with room by reason, the CPU (and that of the runs
  that were not valid), the memory, the reason for `--local`, which goes through the censor, and why it ended up on
  another machine: `worse_there`, `not_loaded`, `missing`, `copy`, `cut`, `matched`, `same` or `unknown`. They stay
  empty in what is earlier. Two new tables: `measures`, by machine and number, with what is measured for each job of
  the others, whether it started or not; and `usage`, what each machine adds up per day: seconds on, cores of its
  budget and reserved cores by time. Nothing is added to `digests`, because each row is rewritten whole. Both are
  deleted when the digests are deleted (0004, R-23).
- All of that goes to the other machines in a new message, with its own turn, which it keeps for 30 days. `digests`
  stays as it is today, and so it is good for the earlier version; on being updated, a machine asks for the measures
  from the beginning. What is still in the queue of each machine arrives with its state: its wait, its causes and its
  time waiting with room.
- `Stats` works out the summary, which the console and the panel use through `GET /api/stats`, only with new keys.
- `internal/process`: the CPU of the system at the end, and the tree (`internal/proc`) every 5 s. It works the same
  here and on another machine, which sends it with the end. `systemd-run --scope`, `taskpolicy` and `nice` keep the
  process, so they do not get in the way.
- `internal/simulate`, only for tests: the simulator with the real planner and the history of R-15, which a
  development command produces.
- `.github/workflows/`: a check with what R-17 says.

## Plan de pruebas

| CA | Test |
|---|---|
| CA-1 | `internal/history/measures_test.go::TestMeasuresOfOthers` and `e2e/stats_test.go::TestStatsLeft` |
| CA-2 | `internal/daemon/measures_test.go`, `e2e/stats_test.go::TestStatsRestart`; and manual, 50 times each, with `TRUN_RESTARTS=100` |
| CA-3 | `e2e/stats_test.go::TestStatsQueueRestart` and `internal/history/measures_test.go::TestOrphans` |
| CA-4 | `internal/plan/wait_test.go` and `e2e/stats_test.go::TestStatsCauses` |
| CA-5 | `e2e/stats_test.go::TestStatsRepeated` |
| CA-6 | `e2e/stats_test.go::TestStatsReply` |
| CA-7 | `internal/plan/wait_test.go` and `e2e/stats_test.go::TestStatsCauses` |
| CA-8 | `e2e/stats_test.go::TestStatsUse`, `internal/proc/use_test.go`; and manual: on the Ubuntu, with `scripts/test-on.sh` |
| CA-9 | `e2e/stats_test.go::TestStatsEarlier`, with the program of the earlier version; and manual: go back to it |
| CA-10 | `internal/history/measures_test.go::TestMeasuresOfOthers`, with the messages of the earlier version |
| CA-11 | `internal/history/measures_test.go::TestSummary` and `TestUsage`, `internal/daemon/measures_test.go::TestNoteUsage` and `internal/cli/stats_test.go` |
| CA-12 | `internal/history/measures_test.go::TestGoals` and `internal/cli/stats_test.go`; the panel, `e2e/browser_split_test.go` |
| CA-13 | `internal/history/measures_test.go::TestGoals` and `internal/plan/wait_test.go` |
| CA-14 | `internal/simulate/simulate_test.go::TestTheWaitDoesNotGetWorse` and `TestCompare` |
| CA-15 | `internal/simulate/simulate_test.go::TestAnonymous` |
| CA-16 | `e2e/stats_test.go::TestLoad` |
| CA-17 | manual: a test pull request with a failure on purpose |
| CA-18 | manual: CPU of all the processes of trun with each version |

## Impacto

- **History:** new columns and two new tables, and no change in what is stored.
- **Performance:** storing on admission adds one write per job; the overhead stays below 150 ms (RNF-02).
- **Tests:** that of R-16 adds more than a minute to `make test`, which today takes one: it runs in a group of its
  own, at the same time as the others.
- **Panel:** the block of R-11 needs its mock-up, and your approval, before it is programmed.
- **GitHub:** the tests run on their machines when you push the branch. Nothing is pushed unless you ask for it.
- **Documentation:** `docs/SPEC.md` 1.5 (RF-74, RF-100, RNF-25, 6.5), `AGENTS.md` ("Testing") and
  `docs/cases.md`.

## Preguntas abiertas

None.

## Decisiones

- **D-1** (al escribirla) Why measure before changing how jobs are shared out? → To be able to say how much each change improves, with the same figures before and after.
  - Por qué: today trun does not store why a job waits, and without that there is no knowing whether a change helped.
  - Otras opciones: B) start with 0006, which is the one that takes away the most, and measure afterwards.
- **D-2** (al escribirla) Which targets? → 60 s of wait for 95 %, less than 10 % of waiting with room and less than 5 % of repeats because of the machine (R-12).
  - Por qué: today they are some 610 s, close to 80 % and more than 20 %. They are demanding, and the simulation does not guarantee the first two: they are reviewed after a week of measuring.
  - Otras opciones: B) set no figures until there is that week.
- **D-3** (al escribirla) Does a target that is not met give a notice or block? → No, it is only seen (R-13).
  - Por qué: a notice that comes out every day stops being read, and an agent can do nothing with it.
  - Otras opciones: B) a notice in the panel when it has gone 7 days without being met.
- **D-4** (al escribirla, delicada) Does a real history go in the repository? → Yes, with nothing that identifies anyone (R-15).
  - Por qué: an invented one does not have the real jams, which is what has to be watched.
  - Otras opciones: B) an invented one; C) a real one only on your machine, which would be no use in the tests of each pull request.
- **D-5** (al escribirla) Where do the tests of each pull request run? → On GitHub, only with Linux; on the Mac, `make test` as until now (R-17).
  - Por qué: the macOS minutes on GitHub cost more than the Linux ones.
  - Otras opciones: B) macOS too; C) on your machines, with trun.
- **D-6** (idea) Remove the 1.5 s pause between jobs? → Left out. Its cost is measured (cause `pause`) and it is decided with that figure.
  - Por qué: in the simulation it costs between 12 and 18 minutes in four days. It only weighs with many short jobs at once.
  - Otras opciones: B) make it depend on how much the job asks for.
- **D-7** (ronda 1) Do the ones that left without starting count in the targets? → Yes, with the time they waited (R-9).
  - Por qué: otherwise, cancelling out of boredom would improve the figure.
  - Otras opciones: B) only the ones that started, and say apart how many left.
- **D-8** (ronda 1) Is a job that is lost because `trund` died a failure? → No: it is left as cancelled, with that reason (R-3).
  - Por qué: the command did not fail, and it is already closed that way today.
  - Otras opciones: B) `cut_off`, which counts as a failure.
- **D-9** (ronda 1) Does `trun stats --json` change? → No: it only gains keys; the summary goes with `--summary` (R-10).
  - Por qué: there may be something of yours that already reads it.
  - Otras opciones: B) a new shape for everything.
- **D-10** (ronda 2) If the job could go to several machines, which cause is written down? → One at each moment, that of the first of your list (R-4).
  - Por qué: with those of the machine where it ended up running, 10 s waiting for one that does not answer would not come out anywhere.
  - Otras opciones: B) store those of all the machines, which is more data for the same answer.
- **D-11** (ronda 2) Does the second target fail if there is hardly any waiting? → No: it takes more than 10 minutes in 7 days (R-12).
  - Por qué: in a quiet week, 90 s of wait may be 100 % and matter to nobody.
  - Otras opciones: B) look only at the percentage.

- **D-12** (al programar) Which machine gives the cause when the first of the list takes no jobs? → The first one that does; `machine` is only for when none does.
  - Por qué: it is the text `trun status` already shows, and a machine that is off for a day would hide every other cause.
  - Otras opciones: B) the first of the list even if it is off.
- **D-13** (al programar) What if a machine has room and only the pause between jobs is missing? → `pause`, even if the first of the list is full.
  - Por qué: nothing else holds the job back, and that time must not count as waiting with room (R-5).
  - Otras opciones: B) the cause of the first machine of the list.
- **D-14** (al programar) What language do the new names use? → English: causes, columns, tables and `--json` keys (RNF-18).
  - Por qué: Joaquín, on seeing the code: "EVERYTHING HAS TO BE IN ENGLISH". What already existed is translated apart, and old names are still read.
  - Otras opciones: B) Spanish, like the code that was already here.
- **D-15** (al programar) Do the keys of `trun stats --json` stay as they were (R-10)? → Their meaning does; their names went to English with everything else (RNF-18): `horas_cpu` is `cpu_hours` and `espera_media_s` is `mean_wait_s`.
  - Por qué: nothing of trun reads them, and two names for each figure would be there for ever.
  - Otras opciones: B) give both names for a while.
- **D-16** (al programar) Which memory is counted on the Mac? → The one Activity Monitor shows, which includes what the system has compressed.
  - Por qué: with little memory left, macOS compresses that of the programs: one with 500 MB came out as 4.
  - Otras opciones: B) only what is in memory at that moment, as `ps` does.
- **D-17** (al programar) What does the simulation reproduce (R-14)? → A planner on each machine, asking the others for room, with the pause, the turns and the repeats. Not the CPU: how busy it was is not in the history.
  - Por qué: that history waited 88.6 h and the simulation gives 36.3. It is good for comparing two versions, not for foretelling the wait.
  - Otras opciones: B) invent a CPU that brings the figure closer.
- **D-18** (al programar) Up to how many days are compared with the ones before? → 15: what is measured is kept for 30.
  - Por qué: keeping it longer would make what the machines tell each other grow, and the targets look at 7.
  - Otras opciones: B) keep it for 60 days.
- **D-19** (al programar) And the CPU of a run whose connection is cut off? → It is not known, and it does not count in "CPU used".
  - Por qué: the other machine sends it with the end, which does not arrive. Its reserved cores do count, because each machine adds up its own.
  - Otras opciones: B) send it every few seconds while it runs.
- **D-20** (al programar) Which settings does the test of 50 jobs use (R-16)? → The default pause, and a fixed machine: 4 cores and a CPU that never holds back.
  - Por qué: with those of each machine, and with whatever else it was doing, it would fail or pass by chance.
  - Otras opciones: B) the real ones of whoever runs it.
- **D-21** (al programar) How do the e2e run in the quality gate? → In groups at once, as in `make test`, with 180 s for each group.
  - Por qué: they ran in one go with a limit of 120 s, and the test of 50 jobs alone takes more than a minute and a half.
  - Otras opciones: B) leave that test out of the gate.

## Solución

- **Causes.** `internal/plan/wait.go` adds up each second to its cause, or to the reason why the free cores of a machine
  are no good. `trund` stores it when it changes, every 15 s and on stopping.
- **Losing nothing.** The start is stored before it is told. On stopping, `trund` stores what it has halfway and from
  then on neither starts nor writes anything. Whoever asks for a turn again sends its number and gets back its place,
  its wait and its causes; also if it ends up running without `trund`.
- **Use.** `internal/proc` looks at the tree every 5 s and just before cutting it off; the executor of another machine
  sends it with the end. Each machine adds up its own use every half second and stores it every minute.
- **Between machines.** `give_measures` and `measures`, with a turn of their own: on connecting, on finishing any job and
  every 10 minutes. An earlier version ignores them.
- **Summary.** `internal/history/summary.go`, with no clock and no database: `trun stats` and `GET /api/stats` use the
  same one. The block of the panel is `split.js`; the jobs of a cause come from `GET /api/waits`.
- **Not getting worse.** `internal/simulate`, `TestLoad` and `.github/workflows/tests.yml`, which runs
  `scripts/coverage.sh`.

## Resultado

Programmed, not closed: the harness does not recognise the tests in Go (told in 0002).

- **CA-2**, by hand: 50 stops and 50 `kill -9` right after starting a job. The other machine knew how the 100 ended.
- **CA-9**, by hand: with jobs that did not start, the version before measuring gave its usual figures, and the new one
  went on afterwards with no errors.
- **CA-18**: with 6 jobs for 60 s, 0.20 % of a core before and 0.38 % now.
- **Coverage**, with the e2e: planner 95 %, hook 98 %, `shell` 89 %, profiles 97 %, `outcome` 96 % and `daemon` 80 %.
- **CA-8**, also on the Ubuntu: `TestStatsUse` passes.
- **Not checked:** CA-17, which needs a pull request.

## Registro del ciclo

| Fecha | Fase | Resultado |
|---|---|---|
| 2026-12-28 | análisis | With the real history and a simulator: the wait is as long as the running, and trun does not store why. A real failure on restarting loses the end of a job |
| 2026-12-28 | especificación | 14 rules and 14 criteria |
| 2026-12-28 | ronda 1 | 2 serious and 8 important, all accepted: the ones that left the queue did not count in the targets; closing as cut off what `trund` loses created false failures; the wait included the time run on another machine; and going back to the earlier version gave impossible figures. 17 rules and 16 criteria stay |
| 2026-12-28 | ronda 2 | 2 serious, 7 important and 1 minor, all accepted: the usage of each machine asked for data that was not stored, the targets could fail with no wait or pass with the queue jammed, and a machine that was not updated lost the measures for ever. 17 rules and 18 criteria stay |
| 2026-12-28 | ronda 3 | The second one brought serious ones. 1 serious, 5 important and 1 minor, all accepted: the wait for the pause came out almost entirely as `turn` and made the second target fail; the data of other machines could be deleted on rewriting their digest; and the fixed test let what was gained be lost. The memory per job is not removed, as it proposed: it is the figure that is missing to share jobs out by memory on the Mac. 17 rules and 18 criteria stay. No other reviewer has read what was corrected in this round |
| 2026-12-28 | aprobación | Joaquín, after seeing the report: "go ahead, improve everything". New branch and nothing pushed to GitHub. The block of the panel (R-11) waits for its mock-up |
| 2026-12-28 | desarrollo | Causes, use, summary, simulation and tests, in English. The panel block, not started |
| 2026-12-28 | revisión 1 | Two reviewers without context. 2 serious and 9 important, all real and corrected: a day spent suspended came out as data that had not arrived; the panel still said "CPU" of what is reserved cores; reasons with paths did not add up; and several tests would have passed with the rule broken. Known and left: a project whose jobs all left without starting is only in the summary |
| 2026-12-28 | puerta | `harness gate feature`: the 16 checks in green |
| 2026-12-28 | revisión 2 | One reviewer, only of what was corrected. 3 important and 5 minor, all real and corrected: the causes did not add up if the queue stopped while a machine was being asked, a job that waited to be repeated when `trund` died counted its queue as duration, and four tests passed with their rule broken |
| 2026-12-28 | aprobación | Joaquín, on seeing the mock-up of the panel block (R-11): "it is perfect, go all the way. I love it" |
| 2026-12-28 | revisión 3 | One reviewer, of the panel block and of what was corrected in the second one. No serious ones, 3 important and 7 minor, all real and corrected: a target that was met could contradict its own sentence, the time the queue was stopped was in one figure and not in the next, and "it can only run here" was said on a machine that was not the one that launched it |
| 2026-12-28 | puerta | `harness gate feature`, with the panel block and the third review: the 16 checks in green |
| 2026-12-28 | corrección | Found while building 0006: the jobs launched from the other machine do not say their folder, and the history put them all in the same one, so they waited for each other. Each project and worktree has its own now, and the stored wait goes from 50.2 h to 36.3 |
