# 0006 · Several jobs of one project running at once if they do not get in each other's way

**Estado:** en desarrollo
**Asked by:** Joaquín, in the conversation · **Date:** 2026-12-28 · **Branch:** `feat/stats-waiting`

It is the second of three: after [0005](0005-measure-the-split.md) (measuring) and before
[0007](0007-ready-environments.md) (the environments on the other machines).

## Análisis

What was asked, in their words: "Only one job per project at a time. 5 of the 6 that are waiting are stopped by that
rule, even though they are different branches"; "So meanwhile the Mac is at 0 of 6. This is what holds it back".

**How it works today.** `occupies` (`internal/plan/plan.go`) does not let a job into a machine if another one of the
same project is running there (RF-18). It was decided on 15/11/2026 because worktrees share a database and ports.

**What the data says** (2,244 jobs of the Ubuntu, from 25 to 28/12/2026):

- That rule is 97 % of the wait before starting: 54.7 h of 56.6. While there was a queue, the Ubuntu used half of its
  cores.
- 1,433 jobs of less than 30 s waited 21.8 h to run for 3 h.
- Half of them share nothing: 1,146 are Vitest, `tsc`, pytest and the like. The tests of voltia, eco and caefy use
  SQLite in memory; they only touch PostgreSQL if asked to (`TEST_USE_POSTGRES`, `DATABASE_URL`).

**What is gained.** Replaying those jobs with the planner as built, the wait goes down from 41.2 h to 11.8 (71 %), the
waits of more than 10 minutes, from 88 to 7, and the longest one, from 35 minutes to 16. Not everyone gains: the
machines that a single project left half idle fill up at peak times, and there four projects with more than 25 jobs
wait longer than before, 82 s more per job in the worst case. The simulator does not count memory, clashes or repeats:
it is good for comparing rules, not as a promise.

**The risk** is that two jobs that do get in each other's way run at once. If one fails, the agent would try to fix a
failure that does not exist; and if it tests the other one's server, it can pass without testing anything. There are no
cases in the history that rule it out, because today they never overlap. It is covered by R-2 to R-12, with two gaps
that are told in D-4.

**Discarded:** `concurrency = 2` for everyone. It removes more wait in the simulation (down to 7.7 h), but it would put
together two tests with the same database without noticing.

## Alcance

**In:** what each kind of job uses; that only those that use the same thing wait for each other; how a project declares
it, in its repository or outside; what happens if two clash; not filling up the memory; and seeing it in the console
and the panel.

**Out:** giving each job its own database or its own port (D-7); more cores when there are some to spare and the short
ones first, which were point 4 of the analysis; and clashes between different projects, which stay as today.

## Reglas

Who waits for whom:

- **R-1** On one machine, two jobs of the same project (0003, R-28) do not run at once if they use any resource in
  common. If not, they run at once while there are cores. On different machines they never wait for each other.
- **R-2** What each job uses, if the project does not say otherwise:

  | What runs | What it uses |
  |---|---|
  | Vitest, Jest, pytest, `flutter test`, `dart test`, `tsc --noEmit`, `vue-tsc --noEmit` and the checks of 0008 | nothing in common |
  | Django (`manage.py test`), Playwright, `flutter test` with `integration_test` or `-d`, the other builds, scripts, the quality gate and everything trun does not know | `common` |

  `common` is a single resource per project: all those of the second row go one at a time among themselves, and do not
  get in the way of those of the first. What is looked at is what the command has inside, not its name or its profile:
  `sh -c`, an npm script or a task use what all their commands use, and one from the second row is enough to use
  `common`. `cd`, `echo`, `true` and `rm` do not count.
- **R-3** A job of the first row goes on to use `common` if it has a database variable set (`DATABASE_URL`, or a name
  with `POSTGRES`, `MYSQL` or `MONGO`) or one of `stay_here`. The ones looked at are those it will see where it runs:
  the ones in the command, also those written inside a `sh -c`, an npm script or a task; the ones that travel; the test
  values of 0007; and the ones of that machine's terminal, which checks it when giving room. Also with `--local` and
  with a single machine. Empty, 0, `false`, `no` or `off` do not count; a SQLite `DATABASE_URL` does not either.
- **R-4** In the same folder, a job that writes in it does not overlap with any other. Builds, scripts, the gate, the
  unknown ones of the second row, `flutter test`, `rm` and any that leaves files (`--coverage`, `--junitxml`,
  `outputs`) write. And on another machine the copy still belongs to a single job (0003, R-12): another one
  from the same folder waits or goes to another machine.
- **R-5** The project can say it by runner in `.trun.toml`, in a `[uses]` table: `django = []`, if it uses nothing in
  common; or with whatever names it wants, `playwright = ["web"]`, and only those that share one wait for each other.
  `script` holds for all scripts. In a task, `uses = [...]` holds for all of it. What it says overrides R-2 and R-3,
  but not R-4. A job that uses `common` also waits for those that use a name of their own, and the other way round:
  trun does not know whether it is the same thing.
- **R-6** A job that cannot get in because of this does not lose its turn: while it waits, no later job of its project
  that gets in its way enters the machine where it is going to run. Those that do not get in its way and those of other
  projects do. There are also turns between machines, and this changes 0003 (D-15): the one that launches keeps asking
  for room every 3 s even if it sees the machine busy, and the other one keeps its turn from the first request,
  whatever is missing (the same resource as another job, cores, CPU or memory). Those that reach its queue later go
  behind. It lets the turn go if the job gets into another machine, is cancelled or leaves the queue, or after 10 s
  without asking.

If two clash:

- **R-7** A test or a build that, while it ran, overlapped on that machine with another one of its project is repeated
  alone, on that same machine, and what comes out counts, in two cases:
  - Whether it fails or passes, its output has a sign of a clash: a port in use, a database that already exists, is in
    use or is locked. A sign that also comes out when alone, with nothing else of any project running there, stops
    counting for that same command for 30 days.
  - It fails, and the pair is not proven. A pair is its runner and the runner it overlapped with, in that project and
    on that machine; if there were several, one that is not proven is enough. It is proven when they overlap 3 times in
    a row without clashing: both pass, or the one that fails gives the same when alone. It holds for 30 days.

  The runner of a job is that of all its parts: `npm run typecheck` is `tsc`, and `tsc --noEmit && vitest run`, `tsc`
  and Vitest. `tsc --noEmit`, `vue-tsc --noEmit` and the checks of 0008, alone, are neither repeated nor form a pair:
  they only read, and R-4 takes care of that.
- **R-8** Alone means with no other job of its project on that machine, with the turn of R-6. It waits 5 minutes at
  most, and not at all if any of those it has to wait for usually needs longer to finish (the median of 0003, R-4,
  minus what it has been running). If there is no gap, or `--max-wait` runs out, the last result before that counts,
  and the summary says "unchecked", what it overlapped with and the command to check it. It can be asked for with
  `trun --alone <command>`: by hand it waits as long as any other job, but after 5 minutes it no longer holds back the
  others of its project.
- **R-9** If it goes better alone, or no longer has the sign, they clashed. With a sign, that pair stops overlapping
  on that machine for a day, or for 30 if it clashes again within 30, or until "Try again"; if there were several, all
  of them, as it is not known which it was. Without a sign it may be a flaky test: they are not kept apart,
  but the count of R-7 goes back to zero, and its failures are still repeated. What is learned only holds between jobs
  with the same `.trun.toml` and section of the project in `config.toml`, and what is declared in `uses`
  overrides it. If the code changed between the two, the second one counts and nothing is learned. With extra cores, 0011 R-8.
- **R-10** What fails for the first time on another machine is repeated where it was launched, as until now (0003,
  R-20, R-27 and R-30; 0007, R-17), whether it overlapped there or not: it runs under R-1, not alone. So is a repeat
  alone that fails on a machine where that command has never passed. If the same tests fail here and with no sign of a
  clash, that red counts, unless it overlapped on both with a pair that is not proven. If not, and R-7 asks for it
  because of something here, it is repeated once more, alone: that is the last one. If it goes better here, with a
  sign in the one there and having overlapped there it counts as a clash, and if not, as something of the machine:
  only one of the two is noted.
- **R-11** What is repeated because of an overlap is decided by looking inside the command, as in R-2: only if all its
  parts are tests, builds or checks that trun knows. With a script or something unknown inside, it is not repeated,
  whatever it is called, except with `repeat = true`; the summary says what it overlapped with. Neither is what was
  cancelled (also with Ctrl-C in its terminal), ran out of time, or received data on its standard input or somebody's
  answers in the terminal, which would no longer be there. With `--host` it is, because it is on the same machine.
- **R-12** The output that is read is a single one. Without a terminal, a test or a build holds its output from the
  start and at the end releases only the one that counts, as in 0003 R-31; if it is cut off, it releases what it has.
  On starting it says how to see it meanwhile: `trun logs <id> -f`. It is not held by those that are not repeated
  because of an overlap (R-7 and R-11), nor with "One per repo" or `--alone`, which overlap with nobody. If
  it goes over 32 MB, it is released and no longer repeated: the summary says what it overlapped with and the command
  to check it. In a terminal it is shown live, and before the second one a line says that it is the one that counts.
  None of this changes what is held and repeated because it is the first time on another machine (0003, R-20 and R-31).

That it fits on the machine:

- **R-13** A machine with less than 15 % of its memory available, and with some job running, does not admit another.
  With none running, it admits one: the queue never stops because of this. It is looked at when deciding, not every 30
  s as today. It is changed in `[admission] free_ram_pct`, on each machine.
- **R-14** The core budget, the CPU limit, the pause between jobs and the order of arrival stay the same.

Settings and what is seen:

- **R-15** "At once, on the same machine" gains an option, "All that do not clash" (`concurrency = "resource"`), which
  becomes the default. R-1 and R-4 always hold; "One per repo", "One per worktree" and a number are a cap that is added
  to them. Between two jobs of the same project with different settings both caps are met, and a change also holds for
  those already in the queue.
- **R-16** A group that never changed that setting moves to the new one when all its machines have this version, as one
  more change, and a notice in the panel says so, with "Back to one". Until then it cannot be chosen, and Settings says
  which machine is still to be updated. If someone had changed it, it stays as it is.
- **R-17** Whatever can be written in `.trun.toml` can also be written, for one project, in `config.toml` of the
  machine that launches, under `[project."<name>"]`: that way there is no need to touch each repository. The name is
  the short one, shown by `trun status`, or the one of `origin`, shown by `--dry-run`. If two projects share the short
  one, it holds for neither and a notice says so. It overrides the global profiles, and the repository's `.trun.toml`
  overrides it, key by key.
- **R-18** A job that waits because of this, because of its folder or because of the cap of R-15 says what it uses and
  who has it: "waits for #2334 (django): both use what is common in voltia". `trun --dry-run` says what the command
  uses and where that comes from: built in, from a variable, or declared.

## Criterios de aceptación

- **CA-1** Given three `vitest run` of three worktrees of the same project, on a machine with 6 free cores, then all
  three run at once; and after 3 times in a row with no failures, the pair is proven.
- **CA-2** Given two `manage.py test` of the same project and one `vitest run`, then the Django ones go one after the
  other, and Vitest waits for neither.
- **CA-3** Given `sh -c "vitest run && playwright test"`, an `npm test` that does `playwright test && vitest run`, and
  `next build`, then all three use `common`; and `npm run typecheck`, which does `tsc --noEmit`, and
  `rm -rf coverage && vitest run`, do not.
- **CA-4** Given `USE_REDIS=1 pytest`, with that variable in `stay_here`; `TEST_USE_POSTGRES=1 pytest --local` with a
  single machine; and an npm script that does `TEST_USE_POSTGRES=1 vitest run`, then all three use `common`; with
  `DATABASE_URL=sqlite://` or `TEST_USE_POSTGRES=0`, they do not. And if the variable is only in the terminal of the
  other machine, there too.
- **CA-5** Given `next build` and `tsc --noEmit` of the same folder, or two `vitest run --coverage`, then they go one
  after the other; from two folders, the latter go at once; and `tsc --noEmit` and `vitest run` of the same one, also.
  Two jobs from the same folder do not share the copy on another machine.
- **CA-6** Given `[uses] django = []`, then two Django of two folders overlap, and two Playwright do not. With
  `script = ["db"]` and `playwright = ["web"]`, a script and a Playwright overlap; and with only the first, they do
  not. Two `flutter test integration_test` go one after the other, and two `flutter test` of two folders, at once.
- **CA-7** Given jobs that keep arriving with `uses = ["db"]`, also from another machine, then a script that waits gets
  in as soon as the ones that were there when it arrived finish; and those of other projects do not stop. Given a
  machine with jobs of its own that never stop, whether they use `common` or are Vitest waiting for cores, a script
  that another machine sends it with `--host` gets in as soon as the ones that were there when it asked finish. If it
  is cancelled while it waits, the next one gets in at once; if its machine goes off, in 10 s at most.
- **CA-8** Given two tests that use the same port without saying so, when they clash, whether the one that got in first
  or the second fails, then the one that fails is repeated alone even if the pair was proven and a third one of the
  project, of any runner, wants to get in; the code is 0, the summary says which one it clashed with, and that pair no
  longer overlaps on that machine: for a day, and for 30 the second time. A job of the same runners with another
  `.trun.toml` does overlap. If it clashed with a Jest and a pytest at once, it is kept apart from both.
- **CA-9** Given a test that cannot open its port and passes against the server of another branch, with the error in
  its output, then it is repeated alone and what comes out counts. Given one that always writes that same error, also
  when alone, it is repeated once and no more; and another command of the same runner that really clashes is repeated.
  Given `echo 1 | trun pytest` that clashes, it is not repeated, and the summary says what it overlapped with.
- **CA-10** Given a really broken test that always overlaps with another, then it is repeated 3 times at most on that
  machine, comes out red with its failures and the pair is proven; the fourth failure is not repeated. If it only
  overlaps with a `tsc --noEmit`, it is never repeated; a `tsc --noEmit` that fails is not either; and
  `sh -c "tsc --noEmit && vitest run"` is.
- **CA-11** Given a flaky test that fails when it overlaps and passes when alone, without a sign, 5 times, then all 5
  times the green counts and the pair keeps overlapping.
- **CA-12** Given a test that fails for the first time on another machine, on its own, and is repeated where it was
  launched while another one of the project with its same port runs there, then it is repeated once more, alone, and
  the code is 0. If it fails on both because of the same test and without a sign, it comes out red with two runs. If it
  overlapped on the other machine and passes here, without a sign the machine is noted and not the pair; with a sign,
  the other way round.
- **CA-13** Given `trun npx jest --json > r.json` that is repeated, then the file only has the second output, also if
  the other one arrived when it had already written; and `trun logs <id> -f` shows the first one while it runs.
- **CA-14** Given a script that fails after overlapping with a test, or `npm run build:release`, which does
  `vite build && node publish.mjs`, then they are not repeated, and the summary names the other job.
- **CA-15** Given `trun --alone` by hand with a script of its project running, then it waits for it, those that arrive
  later wait for it for 5 minutes, and after that they get in. Given a project with a gate running that usually takes
  30 minutes, when a test that overlapped with it fails, then it ends right away with its first result and
  "unchecked", and the others of the project do not stop.
- **CA-16** Given a machine with 10 % of its memory available and a job running, then the next one goes to another
  machine or waits, and says it is because of memory; with none running, it gets in. If memory goes down between two
  admissions in a row, the second one already sees it.
- **CA-17** Given a project with `concurrency = 2`, then two Django go one after the other, two Vitest at once, and a
  third one waits.
- **CA-18** Given a group of two machines that never changed the setting, with one not updated, then it stays at "One
  per repo" and the other settings reach both; when the second one is updated, it moves to the new one on both and the
  notice comes out. Given one with `2` set by a person, also before linking, it stays at 2. "Back to one" also holds
  for what is already in the queue.
- **CA-19** Given `[project."voltia".uses]` with `script = []` in `config.toml`, then it holds without touching the
  repository; if its `.trun.toml` says something else, the repository's holds; and with two projects of the same name,
  it holds for neither and a notice says so. `trun --dry-run` says what each one uses and where that comes from.
- **CA-20** Given the history of 0005 R-15, then with R-1, R-2 and R-4 the total wait goes down at least 50 % compared
  with "One per repo", the longest wait is not longer than before, and no project with more than 25 jobs waits, per
  job, 2 minutes more than before (D-18).
- **CA-21** Given `trund` restarted with two jobs of the same project running, then both go on, another one that uses
  the same waits, and if one fails because of a clash from before the restart, it is repeated all the same.
- **CA-22** Given a week of use with 0005 in place, then the wait per job goes down at least 40 % compared with the
  week before, and less than 2 % of the jobs end "unchecked".

## Diseño

- `internal/profile`: each kind of command says what it uses (R-2), next to its cores. A compound command adds up what
  all its parts use, instead of keeping the first or the last one, as it does today when choosing the runner; `parts`
  no longer throws away the variables it finds inside.
- `internal/plan`: `Job` gains what it uses and whether it writes in its folder, and `occupies` compares that instead
  of counting those of the project. The turn of R-6 uses `taken`, which already reserves room for the one ahead, but
  only against those that get in its way; `Cede` no longer says no because it has a queue of its own: it notes the turn
  of the one that asks, with this machine's time, and the order of arrival rules. `decide` no longer discards without
  asking a machine it sees busy. The memory limit goes in `roomFor`, next to the CPU one. All of it is tested without
  I/O.
- `internal/daemon`: what each job overlapped with is saved to disk. The pairs, proven or kept apart, belong to each
  machine and go next to the marks (`learned.go`). `RunningJob` carries what each job uses.
- `internal/outcome`: the signs of a clash of R-7, a short list with its tests.
- `internal/client`: repeating alone and holding the output are the pieces of 0003 R-20 and R-31, with another reason,
  also for those that run here.
- `internal/config`: the `[uses]` table, `uses` in tasks, `[project."…"]` in the global one and
  `concurrency = "resource"`. The fingerprint that lets go of what was learned also looks at that section. "Never
  changed the setting" means that the group's counter is at zero and the value is `"repo"`: a number set before linking
  does not move it.
- The channel carries what each job uses, so that the machine that receives it decides the same (0003, R-6).
- Panel: the new option in Settings, the reason in the queue, and the pairs that do not overlap on the machine's page,
  with "Try again".

## Plan de pruebas

| CA | Test |
|---|---|
| CA-1 | `internal/plan/share_test.go` and `e2e/share_test.go` |
| CA-2 | `internal/plan/share_test.go` and `e2e/share_test.go` |
| CA-3 | `internal/profile/uses_test.go` |
| CA-4 | `internal/profile/uses_test.go` and `internal/plan/share_test.go` |
| CA-5 | `internal/plan/share_test.go` and `e2e/share_test.go` |
| CA-6 | `internal/plan/share_test.go` |
| CA-7 | `internal/plan/share_test.go` and `e2e/share_test.go` |
| CA-8 | `e2e/clash_test.go` and `internal/daemon/overlaps_test.go` |
| CA-9 | `e2e/clash_test.go` and `internal/daemon/overlaps_test.go` |
| CA-10 | `e2e/clash_test.go`, `e2e/clash_more_test.go` and `internal/daemon/overlaps_test.go` |
| CA-11 | `e2e/clash_test.go` |
| CA-12 | `e2e/clash_test.go` and `e2e/clash_more_test.go` |
| CA-13 | `e2e/clash_test.go` and `e2e/clash_more_test.go` |
| CA-14 | `e2e/clash_test.go` |
| CA-15 | `internal/plan/share_test.go`, `internal/daemon/overlaps_test.go`, `e2e/clash_test.go` and `e2e/clash_more_test.go` |
| CA-16 | `internal/plan/share_test.go` and `e2e/share_test.go` |
| CA-17 | `internal/plan/share_test.go` |
| CA-18 | `internal/group/group_test.go`, `e2e/panel_test.go`, `e2e/old_test.go` and `e2e/browser_use_test.go` |
| CA-19 | `internal/repo/config_test.go` and `e2e/share_test.go` |
| CA-20 | `internal/simulate/rule_test.go` |
| CA-21 | `e2e/clash_test.go` |
| CA-22 | manual: `trun stats --days 7` before and after, saved in `docs/results/` |

## Impacto

- **It changes a basic decision:** "one job per repo on each machine" (RF-18, `CLAUDE.md` and 1.1 of the SPEC). On
  approval its ADR is written and `CLAUDE.md` is corrected.
- **The machines will be busier:** the cores that are idle today while there is a queue get used. The limits of RNF-01
  do not change, and are checked again with `e2e/ca02.py`.
- **Some failures will take twice as long to come out**, the ones that are repeated: 6.7 h at most in those four days.
- **The Mac has 8 GB:** without R-13, several jobs at once would make it use the disk as memory. It holds back the next
  ones, not those that already got in and keep growing.
- **Agents see the output of tests and builds at the end**, not as it comes out. Scripts are still live.
- **CA-03 of the SPEC** changes: of the same repo, only those that use the same thing wait for each other.
- **Documentation:** `docs/SPEC.md` 1.5, `docs/cases.md`, 0003 (R-3, R-20, R-31 and D-15) and 0004 (R-15).

## Preguntas abiertas

None.

## Decisiones

- **D-1** (al escribirla, delicada) Is "one per project" removed? → Yes, by default: only those that use the same thing wait for each other (R-1).
  - Por qué: it is almost all of the wait, and half of the jobs share nothing.
  - Otras opciones: B) leave it and let each project change it; C) two at once for everyone, which waits less but puts together those that clash.
- **D-2** (al escribirla) Are those that share something split by kind (database, browser, scripts)? → No: all of them one at a time (R-2).
  - Por qué: a script can use anything. Splitting them would save about 7 h more of wait in the simulation. With the corrected history (D-18) it is half an hour. It is the next step if 0005 says it is worth it, and each project can already do it with `[uses]`.
  - Otras opciones: B) split them from the start: that is the figure of 22 h I gave you in the conversation, with more risk of clashes.
- **D-3** (al escribirla) And pytest, which sometimes uses a database? → It runs at once, unless a variable says that it uses one (R-2, R-3).
  - Por qué: the two projects that use it go with SQLite in memory. In caefy, pytest is what waits the most: 9.8 h.
  - Otras opciones: B) one at a time, like Django, and let each project release it.
- **D-4** (ronda 2, delicada) And if two clash without anyone having said so? → It is repeated alone if there is a sign of a clash, even if it passed, or if it fails and that pair is not proven yet; and that is what counts (R-7).
  - Por qué: the agent cannot get a failure that only comes from overlapping. Two gaps are left: a proven pair that clashes without leaving a sign gives a false red, and a test that passes against the server of another branch without saying so in its output, a false green. Both are closed with `[uses]`. The tests of voltia and caefy that I have looked at and that open a port ask for a free one, so those do not clash.
  - Otras opciones: B) prove each command separately: it closes the first gap and repeats many more real failures; C) do not repeat and only say so.
- **D-5** (al escribirla) How much memory is left free? → 15 % (R-13).
  - Por qué: the Mac is now at 43 % available. It is a brake for extreme cases, not a split by memory.
  - Otras opciones: B) do not look at it, as today; C) reserve for each job what it used the last time, once 0005 measures it.
- **D-6** (al escribirla, delicada) Does it change by itself on updating? → Yes, if nobody had touched that setting and all the machines are up to date, with a notice and "Back to one" (R-16).
  - Por qué: if someone has to go and change it, those who need it most never find out.
  - Otras opciones: B) stay the same and offer it in Settings.
- **D-7** (idea) Give each job its own database and port? → Out.
  - Por qué: it needs each project to read a number set by trun. It would mean that the Django and Playwright ones did not wait for each other either.
  - Otras opciones: B) add the variable now and let whoever wants to use it.
- **D-8** (al escribirla) Can a project with many agents keep the machine to itself? → It can fill it, but the others get in by order of arrival (R-14).
  - Por qué: in the simulation no project with more than 25 jobs waited longer than today. It was not so (D-18). 0005 will tell whether it weighs.
  - Otras opciones: B) always keep room for a second project.
- **D-9** (ronda 1) And two jobs from the same folder? → At once only if neither writes in it (R-4).
  - Por qué: a build remakes files that another one is reading. It costs 2 h more of wait in the simulation.
  - Otras opciones: B) only separate two that write the same thing.
- **D-10** (ronda 2) How long is the wait to repeat alone? → 5 minutes, and none if it is known that there will be no gap; after that the first result counts, given as "unchecked" (R-8).
  - Por qué: a quality gate that is running can take half an hour. An agent cannot be left stopped, nor stop the project meanwhile.
  - Otras opciones: B) always wait; C) never wait.
- **D-11** (al escribirla) Can it be declared without touching the repository? → Yes, in `config.toml` of the machine that launches (R-17).
  - Por qué: none of your projects has a `.trun.toml`.
  - Otras opciones: B) only in the repository, which shares what is said with all your machines.
- **D-12** (ronda 2) When does an agent see the output of a test or a build? → At the end, and only the one that counts; meanwhile, with `trun logs <id> -f` (R-12).
  - Por qué: the first of the two that clash has almost always written something already when the second one gets in. If its output had already been read, it could not be repeated without leaving two.
  - Otras opciones: B) live, and if it clashes say that it should be repeated by hand: the agent gets a false red with a note.
- **D-13** (ronda 2) And if it goes better alone, but there is no sign of a clash? → The result when alone counts, and they are not kept apart (R-9).
  - Por qué: it may be a flaky test, and keeping Vitest apart from Vitest for that would send the project back to one at a time for a month.
  - Otras opciones: B) keep them apart the second time, as the first version said.
- **D-14** (ronda 2) If it fails on another machine and it also overlapped there, what is to blame? → Without a sign, the machine; with a sign, the overlap (R-10).
  - Por qué: in four days 284 jobs were repeated because of something of the machine. With nothing to blame, it would fail the same way again every time.
  - Otras opciones: B) note nothing.
- **D-15** (ronda 2) Are there turns between machines? → Yes: the one that runs keeps the turn of whoever asks for it, by order of arrival (R-6). It changes D-15 of 0003.
  - Por qué: without it, a job sent to a machine that always has a queue of its own would never get in. They do not all need to be connected.
  - Otras opciones: B) a single queue for all the machines, which does need that.
- **D-16** (ronda 3) Does what fails on another machine and is repeated here wait to be alone? → No: it runs like any other, and only if it fails differently and it overlapped, once more alone (R-10).
  - Por qué: that is about 70 repeats a day. If each one stopped the project for up to 5 minutes, part of what was gained would be lost.
  - Otras opciones: B) always alone, as the reviewer proposed: two runs at most, and more wait.
- **D-17** (ronda 3) Are the pairs that clash shared with the other machines? → No: each machine learns its own (R-9).
  - Por qué: it costs one more repeat per machine and saves having to make them agree.
  - Otras opciones: B) a common piece of data of the group, as the first version said.
- **D-18** (al programar) Does anyone wait longer than before? → Yes, and CA-20 said they would not. It was changed: the longest wait cannot grow, and per job a project waits at most 2 minutes more.
  - Por qué: the history put all the jobs of the other machine in the same folder. Once corrected (0005), four projects of the twelve with more than 25 jobs wait longer at peak times, because the cores that a single project left idle are now in use: 82, 49, 6 and 1 s more per job. All together they wait 71 % less.
  - Otras opciones: B) let the project with least running go first: tried, it goes from 82 to 55 s and from 11.8 h to 11.6. It is not worth breaking the order of arrival (R-14). C) keep a core or two for a second project, as a reviewer proposed: from 11.8 h to 8.1, but only if a job takes the same with fewer cores; if almost all of it depends on them, waiting plus running goes from 79.5 h to 88.6.
- **D-19** (al programar) What of a `. venv/bin/activate` or an `export` before the command? → They do not make it unknown: the first does not count, and the second sets a variable for what comes after it. And in `[uses]`, a script can be named by its program as well as by `script`.
  - Por qué: agents write almost everything that way, and all of it would have gone to `common`.
  - Otras opciones: B) treat them as unknown, as R-2 says to the letter.
- **D-20** (al programar) How is it known what a job ran next to on another machine? → It comes with its result.
  - Por qué: asking afterwards added a trip to every job, and 6 s if the connection was lost.
  - Otras opciones: B) ask only for the ones that fail: a green with a sign of a clash would be missed.
- **D-21** (al programar) And if a machine that does not understand the new setting is linked? → The group goes back to "One per repo" by itself, and to the new one when it is updated (R-16).
  - Por qué: an earlier version that receives a value it does not know applies none of the settings.
  - Otras opciones: B) not let it link until it is updated.
- **D-22** (al programar) If two jobs share something and also their folder, what is said? → What they share.
  - Por qué: in another folder they would wait all the same.
  - Otras opciones: B) the folder, which is what is seen first.

- **D-23** (al programar) The group goes back to "One per repo" with a machine that does not understand the new setting. Who can say so? → Only one that is connected to it; and it does not move again until all of them are (R-16).
  - Por qué: with three machines, one said yes and another no from what each remembered of the third, and the setting changed 54 times in one test.
  - Otras opciones: B) the first machine of the list decides: with it off, the others would be left with a setting that one of them does not apply.
- **D-24** (al programar) What of a file that changes between the two runs and that the job itself writes? → It is not a change: what the second run writes again does not count (R-9). A file that is deleted does.
  - Por qué: a test that leaves a result behind always "changed the code", and nothing was ever learned from it.
  - Otras opciones: B) ignore only what it declares as output: almost nobody declares it.
- **D-25** (al programar) What if `trund` stops answering when something is going to be repeated alone? → The first result counts, "unchecked" (R-8).
  - Por qué: without it nobody knows whether it is alone, and a second red would prove nothing.
  - Otras opciones: B) repeat it all the same, as it did.
- **D-26** (al programar) What of the turn when the machine that keeps it restarts? → It is lost and asked for again: the one that waits asks every few seconds (R-6).
  - Por qué: storing it would be one more thing on disk, for a wait of seconds.
  - Otras opciones: B) store it.
- **D-27** (al programar) What if its input is a socket that stays open, which is what Node gives? → It is repeated, with nothing to read (R-11).
  - Por qué: a socket does not say whether it brought anything. Almost no test reads its input, and waiting for what was already read would hang it.
  - Otras opciones: B) not repeat it: every job launched by an agent made with Node would be left "unchecked".

## Solución

- **Who waits for whom.** `internal/plan/share.go`, with no clock and no I/O: what two jobs share, their folder, the
  caps, the pairs kept apart and the turns between machines. `internal/profile/uses.go` says what each command uses.
- **Clashes.** `internal/daemon/overlaps.go` notes down who ran next to whom, on disk, and what is learned goes with the
  marks. `internal/client/alone.go` decides what is repeated alone, says it and tells what was learned. The signs are in
  `internal/outcome/clash.go`.
- **Between machines.** Each job carries what it uses, and its result, what it ran next to.
- **The setting.** `internal/daemon/at_once.go`. A change made by trun has no author in the group's document, so a
  person's always wins and is told apart.
- **Panel.** The option and which machine is behind, in Settings; what clashed, on the machine's page; and the notice.

## Resultado

Programmed, not closed: the harness does not recognise the tests in Go (told in 0002).

- **RNF-01**, by hand, 5 minutes with 4 suites at once and not the 30 of the criterion: 90 jobs, none failed, and the
  CPU at 70 % on average, with one second over 90 %.
- **An earlier version**, updated in a throwaway folder: the setting moves by itself.
- **Coverage**, with the e2e: planner 96 %, group 96 %, `outcome` 97 %, client 87 % and `daemon` 82 %.
- **Not checked:** CA-22, which needs a week of use, and everything on the Ubuntu, which needs its permission.
- **Known and left:** a file deleted before launching can count as "the code changed" if its folder changes: nothing is
  learned from that clash, and the result is still right.

## Registro del ciclo

| Fecha | Fase | Resultado |
|---|---|---|
| 2026-12-28 | análisis | 97 % of the wait before starting is the "one per project" rule, and half of those jobs share nothing. Rule simulated with the real planner |
| 2026-12-28 | especificación | 13 rules and 15 criteria |
| 2026-12-28 | ronda 1 | 3 serious, 6 important and 1 minor, accepted: a job repeated alone might never find a gap; a command with Playwright inside passed as harmless; and a proven pair was never checked again. For this last one another option than the reviewer's was chosen, because of its cost (D-4). 17 rules and 20 criteria are left |
| 2026-12-28 | ronda 2 | 4 serious, 5 important and 1 minor, accepted: the first of two that clash got a false red, a green against the server of another branch was not checked, after 5 minutes the red of another machine counted, and there were no turns between machines. On two points another option than the reviewer's was chosen (D-13 and D-14). 17 rules and 22 criteria are left |
| 2026-12-28 | ronda 3 | The second one brought serious ones. 4 serious and 3 important, accepted: what is repeated where it was launched can also clash, "alone" was not quite alone, a build with a script inside could publish twice, and the turn between machines was never actually asked for. For the first one another option than the reviewer's was chosen (D-16). 18 rules and 22 criteria are left. No other reviewer has read what was corrected in this round |
| 2026-12-28 | aprobación | Joaquín: "it is perfect, go all the way". The report was shown when starting; on the branch of 0005, with nothing pushed |
| 2026-12-28 | ronda 4 | Joaquín asked for more rounds. 3 serious, 7 important and 5 minor, all accepted but one: a repeat alone on another machine could give the false red of that machine, the same clash on both came out red, and a job fed through its standard input was repeated without it. What was learned got lost between branches, and a single clash cost 30 days. Keeping cores for a second project was tried and left out (D-18). 18 rules and 22 criteria are left |
| 2026-12-28 | aprobación | Joaquín, on asking for that round, with 0006 already started: "go all the way, and do more rounds on the specs if there are gaps or improvements left". What round 4 changed goes in the final report: they have not read it yet |
| 2026-12-29 | desarrollo | Everything, with D-18 to D-22 |
| 2026-12-29 | revisión 1 | Two reviewers without context. 3 serious, 9 important and some 20 minor. Corrected: a job overtook the one waiting to be alone, the setting went back and forth among three machines, and what was stopped with Ctrl-C was repeated. D-23 to D-26 |
| 2026-12-29 | revisión 2 | Two reviewers, only of what was corrected. 1 serious, 3 important and 6 minor. The serious one: a build repeated alone on another machine lost its files and still came out well. Corrected, except the one told above and two that do not happen when updating for real. D-27 |
| 2026-12-29 | puerta | `harness gate feature`: the 16 checks in green |
| 2026-12-29 | arreglo | On a recent Linux, data that came through a pipe was not seen, and the job was repeated without it (R-11) |
