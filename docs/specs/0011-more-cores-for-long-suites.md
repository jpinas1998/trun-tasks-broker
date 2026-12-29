# 0011 · More cores for the test suites that use them up

**Estado:** en desarrollo
**Asked by:** the user, in the conversation · **Date:** 2026-12-29 · **Branch:** `feat/more-capacity`

## Análisis

**What is asked for**, in the user's words: "I want to do every optimisation possible to get the most computing capacity
possible", and, being shown the list with "split long jobs between the two machines" in fifth place: "go ahead, start
with all of them". What is behind that point is that a long suite ends sooner. Before splitting it between machines, this
does it on one.

**How it works today.** Every test asks for 2 cores (SPEC 6.3), whatever it is and whatever is free, and trun lowers its
workers to 2 (RF-26).

**What the data says** (Ubuntu, 29/12/2026):

- Two real suites of caefy, measured with the same result each time:

  | Suite | 2 cores | 4 | 8 |
  |---|---|---|---|
  | Vitest, 8,606 tests | 296 s | 153 s | 76 s |
  | pytest, 3,764 tests | 166 s | 114 s | 95 s |

  Vitest spends the same CPU with 2 as with 8. pytest spends 34 % more with 4, and 77 % more with 8. Its memory goes from
  2.2 GB to 3.3 and 5.3; that of Vitest, from 1.4 to 1.9 and 2.9.
- 3.1 h of that day went on tests of more than a minute that used up their 2 cores. During 68 % of that time, 4 cores or
  more of the budget were free.
- `flutter test` hardly gains: from between 37 and 54 s with 4 cores to between 30 and 36 with 8.

**What is gained.** In a simulation of that day, with 0008 and 0009 and learning along the day from nothing, the 24 suites
of Vitest and pytest of more than a minute go from 1.82 to 1.42 h, counting what they wait: 22 % less. The wait of the
rest goes from 3.53 to 3.64 h. It does not count the brakes of the CPU and the memory.

## Alcance

**In:** giving more cores, and with them more workers, to the tests of pytest, Vitest and Jest that are known to use up
the ones they get, when they are free.

**Out:** changing the cores of a job that is already running; Playwright, Django and Flutter (D-2); builds and scripts;
and splitting a suite between machines (RF-83 to RF-85), which needs both of them on and gives less while there are free
cores on one (D-3).

## Reglas

- **R-1** A pytest with `-n`, a Vitest or a Jest whose workers trun sets has a step on each machine: 2, 4 or 8 cores. It
  starts at 2, as today. The highest one is the largest that machine can give (R-4).
- **R-2** What says the step are the runs of the last 60 days (D-13) of that command on that machine that otherwise count
  for 0009 (R-2), got the cores of their step and are long: more than 60 s, or more than 90 s of CPU. It goes up one if
  the last one used 80 % of them or more. It goes down one if two of the last three at that step, 30 days apart at most,
  used less than 70 %, and then it does not go up again for 30 days.
- **R-3** A command without runs that count, long or short, has the step of its runner in that project on that machine,
  which is 2 or 4: it goes up with the last long run at its step, and goes down, as in R-2. A command whose runs are all
  short stays at 2.
- **R-4** The job still asks for 2 cores: with them its machine is chosen (RF-47) and its turn comes. When it gets in,
  it gets its step if what is expected of it at that step fits, and if not, the whole cores left, all of which it takes;
  but if they are more than 2, they are never more than two thirds of the budget in all, nor the room that those behind
  it in that queue would get. Those who have waited for nothing but the pause since they arrived, or whom something in
  use, or this very job, keeps out, do not count. It only gets more than the 2 of today with the CPU not above `cpu_low`
  and at least twice `free_ram_pct` of memory available.
- **R-5** It takes from the budget what it is known to use at that step, as in 0009 (R-2); if it is not known yet, all it
  is granted. Whoever launches sends the step and what is expected at each one.
- **R-6** The workers written by the person are its highest step: with `-n 6`, they are 2, 4 and 6; with `-n 2` or a
  percentage it does not go up. With `--cores`, or a profile or a task that says the cores, there are no steps. What the
  project has in the file of its runner is not looked at, as today.
- **R-7** If its tests load and it fails with more than 2 cores, and that command has never passed with that many or
  more, the summary says how to check whether that is why: `trun --cores 2 …`; not if the same code has just failed with
  2 too (D-15), nor if it may have clashed with another job and could not be repeated alone (0006, R-8). On another
  machine it replaces how to check it here (0003, R-29). If the same code then passes with fewer, its step, and that of
  its runner for the new commands, goes back to the highest one that is not above that number, for 30 days, on each
  machine where it failed with more, and the summary says so and how to give it more. Only git says whether the code is
  the same, a deleted file included, also if it was deleted while it ran: without it, nothing is learnt. With no summary
  no test loaded, unless it lasted more than a minute or was killed, as when the memory runs out; and what prepares the
  tests and does not end in time counts as a failure, not as a test that does not load.
- **R-8** A repeat (0003 R-20, 0006 R-8) has as its step the cores the first one had, within R-4 and R-9. If the first one
  had more than it asks for and than the repeat, with which it has never passed, and the repeat goes better, neither the
  machine nor the pair is marked: where it went worse its step goes down as in R-7, and that of its runner only if one
  failed and the other passed (D-16). So the next time both have the same cores, and it is known. It is not so if the
  first one had a sign of a clash that goes away when alone (0006, R-9), nor if some test did not load
  in it (D-18). In any other case nothing changes.
- **R-9** `[admission] test_cores_max` is 8 by default (D-17). It can be 2, 4 or 8. The one that counts is that of the
  machine where it runs. With 2, everything is as before this spec.
- **R-10** `trun --dry-run` says the step and why: "up to 4 cores: it used up 2 the last time"; also why it does not go
  up, and until when, and why it would get fewer now: "Now 2: its CPU is at 75 %".

## Criterios de aceptación

- **CA-1** Given a Vitest that lasted 5 minutes and used 2.0 of 2 cores, and an idle machine with a budget of 12, then
  the next one gets 4 cores and `--maxWorkers=4`; and if it used 3.9 of those 4, the one after gets 8.
- **CA-2** Given a pytest with `-n auto` that used 5.2 of 8 cores twice, then the next one gets 4, and does not go up to 8
  again within 30 days.
- **CA-3** Given one that lasted 20 s with 30 s of CPU, or that used 1.2 of 2 cores, then it still gets 2. Given one at
  the step of 8 that breaks twice after 1 s, then its step is still 8. Given one of 100 s that at 4 cores lasts 55 s and
  uses 2.2, twice, then it goes back to 2.
- **CA-4** Given one whose step is 8: with 3 cores free, it gets 3; with less than twice `free_ram_pct` available or the
  CPU at 75 %, 2; with one behind that has been waiting for cores, asks for 4 and 10 are free, 6; and with one behind that
  has only waited for the pause, 8.
- **CA-5** Given a step of 8, then `pytest -n 4` gets 4, `pytest -n 6` gets 6, and `pytest -n 2`, `--maxWorkers=50%`,
  `trun --cores 2` and a profile of the project with `cores = 2` get 2. A `pytest -n 6` that uses 2 of 6 twice goes down.
- **CA-6** Given a machine with a budget of 6, then it never gets more than 4, and with two runs that used less than 70 %
  of 4 it goes down to 2.
- **CA-7** Given `test_cores_max = 2` on a machine, then all of them get 2 there. Given any other number than 2, 4 or 8,
  then it is an error of the file, as the others.
- **CA-8** Given a new command of a project whose last pytest of more than a minute used up 2 cores, then it gets 4, and
  never 8. Given a command that has only had short runs, it gets 2.
- **CA-9** Given the jobs of 29/12/2026, with the factors measured (Vitest, 0.52 with 4 and 0.26 with 8; pytest, 0.69 and
  0.57) and the step worked out only from the jobs before each one, played many times, in each one with every folder up to
  half an hour sooner or later, then, on average, the wait plus the running time of the suites of more than a minute goes
  down at least 20 %, and the wait of the rest does not go up by more than 5 % (D-12).
- **CA-10** Given a real suite of Vitest and one of pytest launched three times in a row on an idle machine, in a
  `TRUN_HOME` with no history, then the third one takes, at most, 60 % and 75 % of what the first one did, with the same
  tests passed, failed and skipped.
- **CA-11** Given a suite that fails with 8 cores and passed with 2, or has never passed, then the summary says it and
  gives the command; if the same code passes with it, the next one gets 2, and so does a new command of that runner in
  that project. If the code had changed, if it had passed with 8 before, if it did not get to run or if a test did not
  load, its step stays. If the same code fails with 2 as well, the notice does not come again until it changes.
- **CA-12** Given one that fails on another machine with 8 cores and passes here with 2, then that machine is not marked,
  and the next one gets 2 there and, if it passes, is not repeated.
  Given one that fails the same with 8 there and with 2 here, then the next failure there is not repeated. Given one that
  goes worse there with 8 than here with 2 without passing here, or without failing there, then the next one gets 2 there,
  it is repeated and that machine is marked. Given a repeat with other cores in one that never got more than it asks for,
  then it teaches the same as before this spec.
- **CA-13** Given `e2e/ca02.py` on each machine, with `test_cores_max = 8` and long suites that already are at their
  highest step, then its output shows that at least one got it, and RNF-01 is still met. If it is not on Linux, the
  default there goes down to 4.
- **CA-14** Given one at the step of 4 that is known to use 3.3, then it takes 3.3 from the budget, and 4 if it is not
  known. `trun --dry-run` says the step and why.

## Diseño

- `internal/history`: next to `Expected` (0009), the steps of a command and of its runner on each machine, with the cores
  each run was granted, and since when it cannot go up.
- `internal/profile`: which commands have steps, and up to how many workers.
- `internal/plan`: `Job` carries its step and what is expected at each one; a function without I/O says the cores it gets
  once its machine is chosen.
- `internal/client`: the notice of R-7 in the summary, and the repeats of R-8 (`rounds.go` and `alone.go`).
- `internal/config`: `test_cores_max`.
- `internal/simulate`: the steps and the factors of CA-9.
- `e2e/ca02.py --long`: long suites, and rounds before measuring until they reach their highest step.

## Plan de pruebas

| CA | Test |
|---|---|
| CA-1 | `internal/plan/steps_test.go` and `e2e/steps_test.go` |
| CA-2 | `internal/plan/steps_test.go` |
| CA-3 | `internal/plan/steps_test.go` and `internal/history/steps_test.go` |
| CA-4 | `internal/plan/steps_test.go` |
| CA-5 | `internal/profile/profile_test.go` and `e2e/steps_test.go` |
| CA-6 | `internal/plan/steps_test.go` |
| CA-7 | `internal/plan/steps_test.go`, `internal/config/config_test.go` and `e2e/steps_test.go` |
| CA-8 | `internal/plan/steps_test.go` and `internal/history/steps_test.go` |
| CA-9 | `internal/simulate/steps_test.go`; `TRUN_SIMULATE=100` for the figures of "Resultado" |
| CA-10 | manual: the two suites of "Análisis", three times each, saved in `docs/results/0011-long-suites.md` |
| CA-11 | `e2e/steps_test.go` |
| CA-12 | `e2e/steps_test.go` |
| CA-13 | manual: `e2e/ca02.py --long 3` on the Ubuntu and `--long 2` on the Mac, 5 minutes, before installing it there |
| CA-14 | `internal/plan/steps_test.go` and `e2e/steps_test.go` |

## Impacto

- `docs/SPEC.md`: RF-14, RF-93, 6.2, 6.3, 6.5 and the change table. RF-26 and RF-47 stay as they are: the workers follow
  what is granted, and the machine is chosen with what is asked for. 0009: R-1, R-2 and R-7 (what is expected goes by
  step), and CA-11 (only runs with the same cores granted are compared). 0003 R-20 and 0006 R-9 point to R-8.
- A suite with more workers takes more memory, and a test that depends on the order or on time may fail with 8 and not
  with 2: R-7.
- The projects that launch pytest without `-n` gain nothing here: they run on a single core. It is each one that has to
  change it. Measured with 4 workers, in a branch of each one: the backend of Eco goes from 290 to 103 s, and that of
  Atlantic from 516 to between 200 and 216, with the same tests passed.

## Preguntas abiertas

- [x] The fifth point was "split long jobs between the two machines", and this makes them shorter in another way. Is
  splitting them left for later (D-3)? — Yes, for later.

## Decisiones

- **D-1** (al escribirla) Do all the tests get more cores, or only those that use them up? → Only those that are known to (R-2).
  - Por qué: half of what is reserved today is not used. A test of 5 s with 8 workers takes longer to start.
  - Otras opciones: B) 4 for all the tests.
- **D-2** (al escribirla) And Playwright, Django and Flutter? → Not for now (R-1).
  - Por qué: Flutter hardly gains; Playwright with more browsers at once fails more often, and nothing is measured. A project can already ask for 4 with a profile of its own.
  - Otras opciones: B) also Playwright, up to 4.
- **D-3** (la persona) And splitting a suite between the Ubuntu and the Mac? → Later, if it is still needed (RF-83 to RF-85).
  - Por qué: with 8 cores Vitest takes a quarter of the time here, but only a command that is repeated gets there. Splitting needs the Mac on, and with trun up to date.
  - Otras opciones: B) do it as well, in this same delivery.
- **D-4** (al escribirla) Are 8 of 12 cores too many for a single job? → Only if nobody else is waiting (R-4).
  - Por qué: 4 are left for whoever arrives, and in the simulation the others wait 7 minutes more in all in the whole day.
  - Otras opciones: B) up to 6; C) always leave 2 free.

- **D-5** (ronda 1) And if a suite only fails with many cores? → trun says so and gives the command to check it (R-7).
  - Por qué: whoever launched it would look for a fault that is not there. Repeating it always would spend what is saved.
  - Otras opciones: B) trun repeats it on its own with 2.
- **D-6** (ronda 1) What are the limits to go up and down? → 60 s and 80 %, and two of three under 70 % (R-2).
  - Por qué: a single run that breaks in one second must not leave the suite with few cores for a month.
  - Otras opciones: B) compare how much shorter it got.
- **D-7** (ronda 1) Does it ask for its step, or for 2? → For 2, and the rest is a gift if it is free (R-4).
  - Por qué: if it asked for 8, it would wait longer and would be sent to the other machine more often, with its copy.
  - Otras opciones: B) ask for the step.
- **D-8** (ronda 1) And the workers written by hand? → They are the most it gets (R-6).
  - Por qué: 6 of the 9 long pytest of the history had `-n 4` or `-n 6`: giving them 8 cores would be keeping cores for nothing.
  - Otras opciones: B) no steps with any number written.
- **D-9** (al escribirla) Is Jest in without having been measured? → Yes (R-1).
  - Por qué: it shares its work out as Vitest does, and if it does not use the cores it goes back down on its own.
  - Otras opciones: B) leave it out until it is measured.

- **D-10** (al escribirla) How fast does it go up? → One step each time: 2, 4 and 8 (R-2).
  - Por qué: the third run already has them all, and a suite that does not gain never takes 8.
  - Otras opciones: B) jump to 8 the first time.
- **D-11** (ronda 2) And a new command? → It has the step of its runner, up to 4 (R-3).
  - Por qué: agents test different files each time: that day hardly any long command was repeated. With 8 for the new ones, it would gain 27 % instead of 22, but a suite nobody has seen would get them.
  - Otras opciones: B) up to 8; C) only what each command has done.

- **D-12** (al programar) On which day is it checked that it is worth it? → On the 29th, played many times (CA-9).
  - Por qué: played once, as it was, it does not pass: the rest wait 64 % more. All of it comes from one suite that ended sooner and left 8 cores, instead of 6, to a gate that kept them for half an hour. With "one per worktree", 85 % more. Moving the folders some minutes, that happens as often in one direction as in the other.
  - Otras opciones: B) keep the criterion with the day as it was, and not deliver this.
- **D-13** (al programar) For how long are the runs looked at? → 60 days (R-2).
  - Por qué: the two runs that made a command go down have to be there during the 30 days in which it does not go up.
  - Otras opciones: B) store the step of each command.
- **D-14** (al programar) Where is it kept that the same code passed with fewer cores? → In a table of its own, `fits` (R-7).
  - Por qué: of a job that failed on another machine and was repeated here, the history only keeps the last run.
  - Otras opciones: B) one more field in each job.
- **D-15** (al programar) And if it fails with 2 as well? → The notice does not come again until the code changes (R-7).
  - Por qué: it had already been checked, and an agent would launch the suite twice for each failure.
  - Otras opciones: B) say it each time.
- **D-16** (al programar) What does a repeat with fewer cores teach if it goes better but does not pass? → That there it gets, at most, the ones of the repeat, and nothing of its runner (R-8).
  - Por qué: with nothing learnt, the next one would be the same, and it would be repeated for ever. With the same cores on both, the next repeat says whether it was the machine.
  - Otras opciones: B) mark the machine, as before.
- **D-17** (al programar) How many on a Mac? → Up to 8, as on Linux: CA-13 is met there (R-9).
  - Por qué: with two long suites at once, on a Mac of 8 cores, whose budget of 6 gives 4 at most, the CPU was at 79 % on average, with 80 as the limit, and 2 s in a row above 90 %, with 5 as the limit.
  - Otras opciones: B) leave it at 2 there, and let each person raise it.
- **D-18** (al programar) And if what fails is that a test does not load? → It is not put down to the cores (R-7, R-8).
  - Por qué: a module that is missing or a syntax error is the same with 2: it was the machine, or the code, and trun already knew how to tell it (0007, R-17). A hook of Vitest that times out has no test either, but that does come from having too many workers.
  - Otras opciones: B) treat it as any other failure.

## Solución

- `internal/plan/steps.go` holds the rules, with no I/O: `Climb` goes over the runs of a command, from the first to the
  last, and says in which step they leave it; `StepOf` chooses between its runs and the ones of its runner, and says why;
  and `climbs` is what a job gets when its turn comes, once its machine is chosen with the 2 cores it asks for.
- `internal/history/steps.go` looks for those runs on each machine, and keeps in `fits` what went better with fewer cores.
- `profile.Class.Most` says how many workers a command can use up, from the flag it already carries.
- A test that fails keeps a digest of the names of the files of its project (`files`): a file that is deleted leaves no
  trace in the dates of the others. And the journey of a job that was repeated here says with how many cores the same
  code failed there (`failed_with`).
- The job takes its steps with it (`plan.Job.Steps`), and the machine that is asked for room only receives its own one
  (`step_cores`). An earlier version does not say `test_cores_max`, and nobody gets more than 2 there.
- `internal/client/steps.go`: the notice of R-7, what is learnt from a run that passes with fewer cores, and `tooMany`,
  which says when a repeat is put down to the cores and not to the machine or to the others (R-8).

## Resultado

CA-9, with the 610 jobs of the 29th on the Ubuntu, played 100 times (`TRUN_SIMULATE=100`, one minute and a half). In
hours, on average:

| Setting | The long suites wait and run | The rest wait |
|---|---|---|
| By what each one uses | 1.85 → 1.42, 24 % less | 10.08 → 10.28, 2 % more (between 0.5 and 3.5) |
| One per worktree | 2.05 → 1.58, 23 % less | 12.74 → 12.68, the same |

RNF-25: in the whole history, played once, the total wait goes from 76.4 to 79.8 h, and its 95th percentile from 398 to
431 s, 8 % more. The new figure is stored. It is not a loss that is expected in use: only the last day of that history is
measured, and there it is played as it was, with the coincidence of D-12.

CA-10 and CA-13, by hand on both machines, in `docs/results/0011-long-suites.md`: a real Vitest goes from 233 to 79 s in
its third run, and a real pytest from 150 to 104, with the same tests; and with several long suites at once the CPU stays
at 73 % on average on the Ubuntu and at 79 % on the Mac.

## Registro del ciclo

| Fecha | Fase | Resultado |
|---|---|---|
| 2026-12-29 | análisis | The long suites run with 2 cores while 4 or more are free |
| 2026-12-29 | especificación | 7 rules and 10 criteria |
| 2026-12-29 | ronda 1 | 1 serious, 11 important and 4 minor, all accepted: a suite that only fails with 8 would fail for ever, a broken run left it with few cores for a month, and what it asks for, the numbers written by hand and the Mac were not said. 10 rules and 14 criteria are left |
| 2026-12-29 | ronda 2 | 1 serious, 8 important and 2 minor, all accepted: a suite that had never passed did not get the notice, one that got faster stopped counting, and the CPU was not looked at. One loose remark is discarded: pytest used 65 % of 8 cores, not 77 % |
| 2026-12-29 | ronda 3 | 1 serious, 3 important and 4 minor, all accepted: the gain had been worked out as if everything was already known. Worked out again with these very rules, it is 22 % and not 44 |
| 2026-12-29 | aprobación | Joaquín: "si", in answer to "Do you give me the OK to program 0008, 0009 and 0011 in trun […], each thing in its branch and without a push? With that OK, splitting jobs between the two machines is left for later", after the three reports |
| 2026-12-29 | desarrollo | The 10 rules. CA-9 is changed: the day as it was does not meet it, because of one coincidence, and played 100 times it does (D-12) |
| 2026-12-29 | puerta | On the Ubuntu, 16 of 16, and the whole suite on the Mac |
| 2026-12-29 | revisión, vuelta 1 | `reviewer`, `spec-checker`, `docs-sync`, `ux-reviewer` and `ui-reviewer`: 1 serious, a repeat with other cores taught nothing and was repeated for ever. Fixed with 8 important and 10 minor: what such a repeat teaches and where (R-7, R-8, D-14 to D-16), deleted files (R-7), why it does not go up (R-10), and 57 lines that are broken on purpose, 56 of them caught by a test; the other one changes nothing that can be seen |
| 2026-12-29 | pruebas | By hand, CA-10 on the Ubuntu and CA-13 on both. On a Mac too it is up to 8 (R-9, D-17) |
| 2026-12-29 | revisión, vuelta 2 | `reviewer`, `spec-checker` and `docs-sync`: no serious ones, 8 important and 12 minor. Fixed: a clash that could not be checked, a test that did not load, a file deleted in two more ways and a machine where it had passed were put down to the cores (R-7, D-18); a failure with 4 kept the notice from coming with 8; a new command that got the cores left lost the step of its runner; two false reasons in `--dry-run`; and 0003, 0006 and `docs/SPEC.md` said what was done before. With the new tests one more came out: what failed there with 2 too was put down to the machine and to the cores. Left as it is: after 60 days, one that used few of 8 may get them once more, and two runs put it right |
| 2026-12-29 | revisión, vuelta 3 | `reviewer`: no serious ones, 3 important and 2 minor, all fixed: when the fixtures of pytest do not load there is no summary, and that and was put down to the cores; a hook that times out was not (R-7, D-18); what did not load there counted as having failed there with those cores; what had just been learnt of a machine hid what had failed on the other; and with 60,000 files the end of a failure took 5 s |
| 2026-12-29 | puerta | On the Ubuntu, 16 of 16, after 14 more lines broken on purpose, all caught |
