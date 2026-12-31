# 0015 · A long pytest suite is run by several machines at once

**Estado:** en desarrollo
**Asked by:** Joaquín, in the conversation · **Date:** 2026-12-30 · **Branch:** `feat/share-a-suite`

## Análisis

**What was asked**, in their words: "a network of devices connected to each other to use the computing capacity of each
one"; "a sort of database where we keep track of how long each file takes, each test, each process, so that they all speak
the same language"; and "give 10 cores to the Ubuntu and 4 to the Mac: that would bring the times down much more".

**How it works today.** A job runs whole on one machine. With 0011 a long suite gets up to 8 cores of that machine, if
they are free; what is free on the others does not help it. RF-83 to RF-85 left splitting it for v2, with pieces decided
beforehand.

**What the data says** (both machines, 25 to 30/12/2026).

- Of 63.7 h of tests, 46.5 went on suites of 2 minutes or more: pytest 20.7, Django 8.9, Playwright 8.6 and Vitest 8.3.
  Nearly all of them ran with 2 cores.
- Of those of pytest, 98 (10.3 h) already run in several processes (`-n`) and are whole, by folders or by several files.
  Another 61 (4.6 h) run in a single process. Nearly half of the long ones end in red.

**What was tried with a real suite** (886 files, 15,569 tests):

- Cut in two pieces, with the files from the heaviest to the lightest, 7 tests failed that pass in the whole suite. It is
  not the load nor the machine: importing those same 509 files in that order they always fail, and in the order of the
  suite they always pass. Some test files replace a module when they are imported, and the others get it or not
  depending on who comes first.
- Cut in two pieces in the order of the suite, with the times of each file, no test failed. But the Ubuntu, busy with
  something else, took 342 s with its piece and the Mac 144 with its own: it spent the rest of the time idle. A share
  decided beforehand does not know how busy each machine is going to be.
- With a prototype of what is proposed here, both machines at once, 8 cores and 4, each file for the first that asked for
  it: 199 s, against 353 s whole on the Ubuntu right afterwards, 44 % less, both with the Ubuntu at 80 % of CPU because of
  other jobs. The same result: 15,569 passed, 156 skipped and 1 expected failure, 9,639 and 5,930 on each side, none
  repeated nor missing. The Mac ended 28 s after the Ubuntu, with the last files it had asked for (R-5). It is one run of
  each. With the Ubuntu free, the whole suite had taken 183 s that same day.

**What is gained**, with the jobs of the 30th on both machines and the real planner (0005), played forty times, each one
with the same shuffle as today's:

| | Shared suites, 8.1 h today | The rest, 45.7 h today | All |
|---|---|---|---|
| A helper that joins in when there is room | -2.0 h (±0.3) | -0.8 h (±1.0) | -2.9 h (±1.1) |
| The same, and it leaves if somebody waits | -1.7 h (±0.3) | -0.9 h (±1.0) | -2.6 h (±1.1) |
| Two pieces decided on starting, 20 % uneven | -1.4 h (±0.3) | -1.0 h (±1.3) | -2.4 h (±1.4) |

It is 5 % of the wait and the running time of that day, and a quarter less for the suites that are shared; the rest do
not wait longer. With Vitest too it would be 9 %.

**What it is, then.** The suite starts on one machine, as today. If there is a lot left and another machine has room that
nobody wants, that one joins in: it runs the same suite, and each file is run by whichever of the two asks for it first.
Nobody has to guess how much each one can do.

## Alcance

**In:** pytest suites with workers (`-n`); one helper, on another machine; how long each file takes, stored, to know what is
left; the result as if it were a single run; a way of switching it off.

**Out:**

- Vitest, Jest, Playwright, Django and Flutter: their runners do not let a file be left out once they have started. For
  Vitest, taking files out before starting does work (`--exclude`): it goes in a later spec, with the times of this one.
- pytest in a single process: its tests may count on running one after another (D-3).
- More than one helper: with two machines there cannot be another, and every rule would have to say what happens with three.
- Using the times of the files to guess how long a command never seen will take (0009, 0011): a spec of its own.
- What a script runs inside: trun only shares out what is launched with `trun`.
- Pieces decided beforehand, their number, and pinning them to machines (RF-83 and RF-85): D-1.

## Reglas

When a suite is shared:

- **R-1** A pytest is shared out if all this holds. The rest run whole, as today, and nothing is said but in R-19:
  - it can leave (0003, R-8), has more than one worker, and its folder is in git;
  - it was not launched with `--local`, `--host`, `--cores` nor `--alone`;
  - it shares nothing with others of its project (0016, R-1 and R-3) and the project declares no `outputs` for its
    tests;
  - every option it carries, on the command line, in `PYTEST_ADDOPTS` or in the settings of the project, and every plugin
    that is loaded, is on a list of the ones trun knows to be harmless. Out of it are the ones that stop before
    the end, choose by the last run, write a report, measure coverage, shuffle or repeat tests, open a debugger or only list
    the tests, and `--dist` with `each` or `loadgroup`;
  - no conftest nor plugin of the project, in the workers or in the process that gathers the results, defines
    `pytest_sessionfinish`, `pytest_unconfigure`, `pytest_terminal_summary`, `pytest_runtestloop`,
    `pytest_runtest_protocol` or `pytest_runtest_logreport`: it could write a report with half of the tests, or run them
    in its own way. The ones that only sum up (all but `pytest_runtestloop` and `pytest_runtest_protocol`) do not count
    if the project says `share = true` (R-17);
  - no test is collected twice;
  - if the main run is not where it was launched, that command has already passed whole on that machine.
- **R-2** The main run is the one of today: it asks for its turn, its machine and its cores without counting on any help,
  and never waits for it.
- **R-3** While it runs, trun works out how long it has left: with the times of its files (R-14) if it knows those of
  half of what is left or more, and if not, with the tests done so far. It asks for a helper when what is left is more than
  60 s and more than three times what the main run took to collect the tests.
- **R-4** The helper is a job of that same command on another machine that can do it (0003, R-3), with its environment ready
  (0007) and where the runner has already passed in that project. It gets in like any job, with its cores and its limits,
  but only if nobody is waiting for room on that machine. If it does not get in, it keeps no turn: it is asked again later.
- **R-5** The helper is not given a file that, by its time (R-14), would end after all that is left. If it has nothing
  else to run, it ends.

Who runs what:

- **R-6** Both runs collect the whole suite, with the same code, and in the same order as today. No file is imported in
  another order nor left out of the import.
- **R-7** Before running the first test of a file, each run asks whose it is, and it belongs to the first one that asked. A
  file is never split between machines. The other run skips its tests and writes nothing about them, but first it tears down
  what the next test does not need, as pytest does after each test: what fails there is an error of that run. If
  that pytest does not allow it, the suite is not shared.
- **R-8** The machine of the main run keeps that list. The connection to it is opened before the first test. In the main
  run, an error or no answer in 1 s means that the file is run, and that worker does not ask again; in the helper, that
  it stops. The main run never waits for the network.
- **R-9** The helper only gets files with the same tests, one by one, in both runs. If the code of the folder is no longer
  that of the main run when the helper starts, it does not start. If it changes before it ends and the helper runs in the
  folder itself, nothing of what it did counts. A suite that writes files that git does not ignore counts as a change.

The result:

- **R-10** The result is kept test by test. Of a file run by the helper, it counts if all its tests have ended there passed,
  skipped or failed as expected, and those skipped are the same ones that were skipped the last time that same command ran on
  the machine of the main run. The other files are pending, and so is a
  file of the main run with a test that has no result. All the files of the helper are pending if anything failed there on
  being torn down, also on skipping, if it ends with a code that is not explained by tests that failed in their own
  call, or if it did not get to its end: pytest puts a failure on being torn down on the last test, and not on the one
  that caused it, and what a whole session leaves behind is only seen at the end.
- **R-11** When the main run ends, the helper has as long as the files it has in hand usually take, or 60 s if it is not
  known; and no less than 10 s, nor than what it would take to repeat all its files next to the main run. Then it is ended.
- **R-12** The pending files are run again on the machine of the main run, with the cores that it had, which it does not let
  go of until then, importing the whole suite too, and that result is the one that counts. If the code has changed since the
  main run started, the whole suite is repeated, without help. If the main run ended in red, only the pending files are
  repeated, and not even those if the code has changed: then it is said how many there were.
- **R-13** The exit code is that of the main run; if it is 0, that of the repeat. It is only 0 if each test collected has a
  result that counts: if the repeat cannot run or is cut off, it ends as a job that is cut off does today (75 or 76). If
  the main run is cut off, or pytest ends with a code other than 0 and 1, the helper ends and nothing of it counts. Whether it has to be checked where it was launched (0003,
  R-20 and R-27), or repeated because of an overlap (0006), is decided with the tests and the skips of both, and
  it is done whole and without help. A shared run teaches, file by file, how long it takes and which tests were
  skipped, and nothing else: not that the command passed there, nor its duration, nor its cores.
- **R-14** trun stores, of each pytest that it could share, how long each file took, which tests were skipped, on which
  machine and with which command, for 60 days. What compares two machines is what the same files took on both.
- **R-15** The output is that of the main run, and then that of the repeat if there was one. That of the helper is only
  in `trun logs` and in the panel. The summary of trun, in stderr, gives the total: `15,569 passed on 2 machines: 9,639
  on linux-pc, 5,930 on mac`. If a file failed on the helper and passed in the repeat, it says so, and that file is no
  longer given to that machine for 24 hours.

What trun adds to pytest, and switching it off:

- **R-16** It does not change the output, the exit code, the tests that are run nor their order. It is only added if that
  same interpreter has already been seen to load it; if that cannot be known, the suite runs as today. What the person had
  in `PYTEST_ADDOPTS` and `PYTHONPATH` still holds, and a pytest launched by a test gets nothing of this.
- **R-17** `share_suites = false` in `config.toml` (all its jobs), `share = false` in the `[profile.test]` of
  `.trun.toml` (the project), or `trun --whole …` (that time). `share = true` there says that it does not matter that the
  hooks of the project that sum up see only a part of the tests (R-1); all the rest of R-1 still holds.
- **R-18** `trun status`, `trun top`, the panel and the history show it as a single job on two machines, with the cores
  of each one. Cancelling it ends both. In the panel, as in its
  [approved mock-up](https://claude.ai/artifact/SSq9fM8nrQEeHHn4RU7UeJ):
  - Now: one row, "b, with 8 cores, and a, with 6";
  - its page: both in the title and in the sentence below; in the journey, when the second one joined or for how long it
    helped, and with how many cores; next to the output, that each pytest only counts its part; and, once it ends, how many
    tests each one ran, which is not known before;
  - History: both in the row; in the timeline, a thinner bar on the machine that helped, which leads to the same job.
- **R-19** If those hooks are all that kept a suite of more than a minute from being shared, trun says so at the end, with
  their names and the line that allows it.

## Criterios de aceptación

- **CA-1** Given a pytest with `-n 2` of 24 files on `a` and `b` free, when what is left goes over the threshold, then `b`
  joins in, each test runs exactly once between both, the exit code is 0 and the total of the summary is that of the suite.
- **CA-2** Given a suite where a file replaces a module on being imported and another one needs it whole, when it is
  shared, then it passes as it does in a single run.
- **CA-3** Given each case that R-1 leaves out, on the command line, in `PYTEST_ADDOPTS` and in the settings of the project, and an option
  and a plugin that trun does not know, when it is launched, then no helper is asked for.
- **CA-4** Given a job waiting for room on `b`, when the suite asks for help, then it gets none, and the job that waits
  gets in as soon as it would without the suite.
- **CA-5** Given a helper whose machine is cut off, or that is killed halfway through a file, when the main run ends, then
  its files run on the machine of the main run and the suite ends green, with each test counted once.
- **CA-6** Given a test that only fails on `b`, when `b` runs it, then it is repeated on `a`, the result is green, the
  summary says it and `b` gets that file no more. And if it fails on `a` too, the exit code is 1 and its failure is in
  the output.
- **CA-7** Given a file that skips on `b` a test that runs on `a`, also when each one skips a different test, then it
  runs on `a` too.
- **CA-8** Given tests that are not the same on both machines, when the suite is shared, then that file is only run by the
  main run.
- **CA-9** Given the main run on `b` and the helper in the folder itself, on `a`, when a file of the folder changes, then
  what the helper did does not count. And given pending files, when the code changes before they are repeated, then the
  whole suite is repeated.
- **CA-10** Given `pytest`, `python -m pytest`, both with `-I`, `PYTEST_ADDOPTS` and `PYTHONPATH` already set, a suite that
  forbids the network, and a test that launches another pytest, when they run with what trun adds, then the output, the
  exit code and the tests are the same as without trun.
- **CA-11** Given a session fixture that fails on being torn down because of a file that is not the last one, when the suite
  is shared and that file is run by either of the two, then it ends in red as it does whole. And given fixtures of a folder between files of the other run, then it ends green as it does whole.
- **CA-12** Given `--whole`, `share_suites = false` or `share = false`, then no helper is asked for.
- **CA-13** Given a shared suite, when it is cancelled, or `trun` is killed, then no process is left on either machine.
- **CA-14** Given the history of 0005 with its suites marked, when it is played, then the jobs that are not shared do not
  wait longer than today.
- **CA-15** Given a real suite of more than 3 minutes, when both machines are free, then it ends in 75 % of the time or
  less than on the best of the two, with the same tests (by hand, three times).
- **CA-16** Given a file whose time is longer than what is left, when the helper asks for it, then it is not given to it.
- **CA-17** Given a test that hangs only on `b`, when the main run ends, then the helper is ended in the time of R-11 and the
  suite ends green on `a`.
- **CA-18** Given a helper that ends in red with all its tests passed, then all its files are run on `a`.
- **CA-19** Given a shared run that ends green, when that command runs again, then for trun it has not passed yet on the
  machine of the main run, and its usual duration has not changed.
- **CA-20** Given a main run in red and pending files, when the code changes, then the exit code is that of the main run.
- **CA-21** Given a conftest with `pytest_sessionfinish`, when the suite runs, then it runs whole and trun says why; with
  `share = true` it is shared; and with `share = true` and a `pytest_runtest_protocol` it runs whole.

- **CA-22** Given a suite that two machines run, when it is looked at in the panel of any of them, then Now, its page and
  History show it as R-18 says, while it runs and once it ends, in light and dark and from 390 px wide.

## Diseño

- `core/share` (new, no I/O and no clock of its own): whose each file is, what is left, when a helper is worth asking for,
  which files are pending and what the result is.
- `core/runners/pytest` (new): the plugin that trun adds, in Python, embedded in the binary. It loads with
  `PYTEST_ADDOPTS` and `PYTHONPATH`. Each worker puts back what there was before running anything; the process that
  launches them keeps it, because it launches others if one dies. It asks whose a file is in `pytest_runtest_protocol`,
  tears down with the function of pytest itself (`teardown_exact`), and says at the start which options and plugins there are
  (R-1).
- `core/suite` (new): the run on each side, with the socket of its plugin; that of the main run keeps the list (R-8).
- `core/remote`: the messages of the helper over the channel. With an earlier version there is no helper.
- `core/client`: `rounds.go` asks for the helper, puts the results together and launches the repeat.
- `core/plan`: a job that only gets in if nobody waits, and keeps no turn.
- `core/history`: the table of times by file; and the runs that teach nothing about their command (R-13).
- `core/simulate`: suites that take a helper, for CA-14.
- The thresholds of R-3 and R-11 can be lowered in the tests, as others are today.
- Panel: the second machine in the row and on the page of the job. Its mock-up is approved beforehand.

## Plan de pruebas

| CA | Test |
|---|---|
| CA-1 | `e2e/suite_test.go`, with a real pytest and several machines played on one |
| CA-2 | `e2e/suite_test.go`, with a real pytest and several machines played on one |
| CA-3 | `core/runners/pytest` (`TestWhyNot`), what each one carries; `e2e/suite_test.go`, that nobody is asked |
| CA-4 | `core/plan/help_test.go`, and `e2e/suite_test.go` |
| CA-5 | `e2e/suite_test.go`, with a real pytest and several machines played on one |
| CA-6 | `e2e/suite_test.go`, with a real pytest and several machines played on one |
| CA-7 | `e2e/suite_test.go`, with a real pytest and several machines played on one |
| CA-8 | `e2e/suite_test.go`, with a real pytest and several machines played on one |
| CA-9 | `e2e/suite_test.go`, with a real pytest and several machines played on one |
| CA-10 | `core/runners/pytest`, with real pytest and xdist, comparing the lines of the output: with workers their order changes from one time to another |
| CA-11 | `core/runners/pytest`, and `e2e/suite_test.go` |
| CA-12 | `e2e/suite_test.go`, with a real pytest and several machines played on one |
| CA-13 | `e2e/suite_test.go`, with a real pytest and several machines played on one |
| CA-14 | `core/simulate/share_test.go` |
| CA-15 | manual: a real suite on both machines, whole and shared, three times |
| CA-16 | `core/share/share_test.go` |
| CA-17 | `e2e/suite_test.go`, with a real pytest and several machines played on one |
| CA-18 | `e2e/suite_test.go`, with a real pytest and several machines played on one |
| CA-19 | `core/history/suites_test.go` |
| CA-20 | `e2e/suite_test.go`, with a real pytest and several machines played on one |
| CA-21 | `core/runners/pytest` (`TestOwnHooks`), and `e2e/suite_test.go` |
| CA-22 | `e2e/browser_suite_test.go`, in a real Chrome |

## Impacto

- `docs/SPEC.md`: RF-83 to RF-85 are rewritten and go to v1; `share_suites` in 6.2, `share` in 6.4 and `--whole` in 7.1;
  9.1 and 10.6.
- The rule "the output and the exit code are never altered" (`AGENTS.md`) gets one exception, written down: in a shared
  suite the counts of pytest are those of its part, the total is given by trun, and a main run in green ends in red if the
  repeat fails (D-5).
- `docs/cases.md`: which suites are shared and which are not.
- History: three new tables, `file_times`, `suite_skips` and `file_bans`, and a column, `help`; an earlier version ignores
  them, and counts what a shared job took as if it were the time of the whole one.
- Load: both machines collect the whole suite, so the CPU spent goes up. It is only done with room that nobody wants.
- It depends on a function inside pytest (`teardown_exact`) that is not public: it is checked before sharing (R-7), and
  a new version of pytest without it only means that nothing is shared.

## Preguntas abiertas

None: D-5 was the one left, and it is accepted.

## Decisiones

- **D-1** (al escribirla) How is the suite split? → It is not: a helper joins in and each file is run by the first that
  asks (R-3, R-7).
  - Por qué: it does not depend on guessing how busy each machine is going to be: with the real suite, 199 s against 342.
    In the simulation, where that is not counted, it still saves more.
  - Otras opciones: B) always in pieces that ask for their turn: the suites end sooner, but the rest wait longer; C) pieces
    decided on starting, by the times of the files: simpler, and it saves less.
- **D-2** (al escribirla) Who keeps the list of files? → The machine of the main run (R-8).
  - Por qué: this way the suite of always never depends on the network.
  - Otras opciones: B) the one that launches, which may not be either of the two.
- **D-3** (al escribirla) Is a suite in a single process shared? → No (R-1).
  - Por qué: its tests have always run one after another and may count on it; with `-n` they are already spread out
    between processes that share nothing.
  - Otras opciones: B) yes, if the project asks for it. 61 of the 159 long ones are like that.
- **D-4** (al escribirla) What if a file fails on the helper? → It is run again where the main run is, and that counts
  (R-12).
  - Por qué: a red has to be a real one, and it costs only those files.
  - Otras opciones: B) take it as good: it would give false reds of that machine; C) repeat the whole suite.
- **D-5** (la persona, delicada) What does the person read? → The output of the main run, and the total in the line of
  trun (R-15).
  - Por qué: what pytest writes is not touched, and two outputs mixed cannot be read.
  - Otras opciones: B) both outputs, one after the other; C) one made up by trun, which would no longer be that of pytest.
- **D-6** (al escribirla) Is it on from the start? → Yes, and it can be switched off (R-17).
  - Por qué: it only uses room that nobody wants, and what is doubtful is run again where it always was.
  - Otras opciones: B) only in the projects that ask for it, until it has been seen working for some days.
- **D-7** (al escribirla) Does the helper leave if somebody starts waiting? → No (R-4): it only looks at it before joining in.
  - Por qué: in the simulation nobody gains anything by it, and it is one more thing that can go wrong.
  - Otras opciones: B) it ends the files it has and leaves.
- **D-8** (ronda 1) Which options and plugins are allowed? → Only those on a list of known ones (R-1).
  - Por qué: an unknown one can write a report with half of the tests and a green next to it.
  - Otras opciones: B) a list of the forbidden ones, which would let through what nobody has thought of.
- **D-9** (ronda 1) What does trun learn from a shared run? → Only how long its files take and what they skip (R-13).
  - Por qué: with half of the tests, "it passed there" and "it takes this long" would be false, and other rules trust them.
  - Otras opciones: B) work out the figures of the whole suite from the two halves.
- **D-10** (al programar) What about a command that has not passed whole on the machine it was sent to? → It is not shared,
  but the times of its files are noted (R-1, R-14).
  - Por qué: that first run may have to be checked where it was launched (0003, R-20), and with its times the next one is shared better.
  - Otras opciones: B) note nothing, and the second one starts blind.
- **D-11** (al programar) How many times is a helper looked for? → Every 5 s until one gets room; then there is no other in
  that run, whatever comes of it (R-3, R-4).
  - Por qué: if it did not turn out well, the next one would most likely not either, and each one costs collecting the suite.
  - Otras opciones: B) another one if the first one leaves soon.
- **D-12** (al programar) And a pytest that a script launches, or whose `-n` is only in its settings? → It runs whole (R-1).
  A task of the project that is only that pytest is like launching it.
  - Por qué: trun has to put its plugin in that pytest and in no other, and it only sees the one it launches.
  - Otras opciones: B) follow the variables down to it, which would reach the ones launched by the tests too.
- **D-13** (ronda 3) What counts of a helper that is lost, or that is ended because it takes too long? → Nothing: all its
  files are repeated (R-10). So as not to pay for it without need, it is given as long as that would take (R-11).
  - Por qué: a session fixture that checks at the end that nothing was left open never got to run there. It was proved: whole,
    two errors; shared, green.
  - Otras opciones: B) count the files it had already ended, which is a false green in that case.
- **D-14** (al programar) Where is it said that another one helps? → For an agent, in a line when it joins in; in a terminal,
  only in the summary, which is where the total is; and nothing if none of what it did counts (R-15).
  - Por qué: a line of trun in the middle of the dots of pytest breaks them.
  - Otras opciones: B) always say it.
- **D-15** (al programar) And a command that usually takes less than a minute? → It is left alone, even if this time it takes
  longer (R-3), and nothing is stored of its files (R-14).
  - Por qué: looking at whether that pytest loads the plugin takes a moment, and in a short one it is a good part of it.
  - Otras opciones: B) prepare every pytest with workers.
- **D-16** (al programar) And a project whose conftest sums the tests up only when it is asked to? → It says `share = true`, and
  trun tells it that it can (R-17 and R-19).
  - Por qué: the first real suite was not shared because of two hooks that do nothing without a variable of theirs, and nothing
    said so. trun cannot know what a hook does; the project can.
  - Otras opciones: B) share it anyway, which leaves a report with half of the tests without saying so. C) read the code of the
    hook, which is guessing.

## Solución

- **Whose each file is.** `core/share/share.go`: the list, what is left, when a helper is worth it, what is pending and the
  result. No I/O and no clock.
- **In pytest.** `core/runners/pytest/trun_suite.py`, which goes embedded: each worker asks before the first test of a file
  and says how each one ended. Before using it, that interpreter has to load it (`pytest.go::Loads`), each time.
- **Each run.** `core/suite/suite.go`: `Main`, where the suite is, and `Helper`. What one says to the other goes through
  whoever launched it (`core/client/suite.go`) in a frame of its own (`core/remote`), in order and without making pytest
  wait: only the answer of whose a file is is waited for, and at most 1 s.
- **Its room.** `core/plan/help.go` decides who can help and lets in only if nobody waits; `core/daemon/help.go` keeps
  that room while whoever launched it holds the connection. An earlier version is not asked.
- **What is learnt.** `core/history/suites.go`: the times by file, what was skipped and what is not given to a machine
  for 24 hours. A shared job is marked, and what asks how long its command takes or whether it passed leaves it out; not so
  what asks whether that runner has ever passed on a machine.
- **What changed on the way.** The list is in a package of its own and not in `core/process`, because the main run may be
  on another machine. The output of the helper is added to the log of the job after its own, under a line that says whose it is.
- **The panel.** What trund tells of a live job carries the same `help` as the history, with when it joined; from it come
  the thin bars of the timeline (`core/panel/api.go`) and the texts of `now.js`, `job.js` and `history.js`. How many tests each
  one ran is only shown if they add up to the result: not if the suite was repeated whole.

## Resultado

In 0.3.0, on both machines, but for the panel (R-18), which came in 0.3.1. Not closed: CA-15 is not met in its three runs, and the
harness does not recognise the tests in Go (told in 0002).

CA-15, with a real suite of 15,569 tests and other jobs running on both machines. All the runs were green, with the same tests:

| Run | Machines | Time |
|---|---|---|
| whole | Mac, 6 and 5 cores | 292 s and 339 s |
| whole | Linux, 8 cores | 347 s and 241 s |
| shared | Linux with 8 cores and the Mac with 6 | 183 s and 177 s |
| shared | Mac with 3 cores and Linux with 2: neither had more room | 299 s |

The best whole run is 241 s, and 75 % of it is 181 s: of the three shared ones, one is below, another is 2 s above, and the one
with 5 cores in all is far from it. What sets the floor with room is one file that takes 145 s by itself: the helper ended a
minute before the main run, with nothing left to ask for. The 1,120 s of all the files would be 80 s among those 14 cores.

## Registro del ciclo

| Fecha | Fase | Resultado |
|---|---|---|
| 2026-12-30 | análisis | Measured on both machines and simulated: a helper that joins in saves more than pieces decided beforehand, and does not depend on the load |
| 2026-12-30 | ronda 1 | A reviewer without context: 5 serious, 8 medium and 2 minor, with small tests of their own. Two could end in a false green (what a skipped test leaves without tearing down, and a repeat with other code). All taken in, but guessing the length of new commands and a second helper, which are left out |
| 2026-12-30 | ronda 2 | The same reviewer: 1 serious, proved (a failure on being torn down is put on the wrong file and could end in green), and 3 medium. All taken in. Tearing down on skipping, tried with four ways of sharing out and fixtures of every scope: right in 27 runs |
| 2026-12-30 | aprobación | Asked whether to start, with D-5 told (pytest shows only the tests of its part and trun gives the total at the end): "si dale perfecto" |
| 2026-12-30 | desarrollo | Layer by layer. Playing the history of 0005 40 times (CA-14), the suites that can be shared wait and run 10.6 % less (±0.7) and what the rest wait does not change (-0.6 % ±1.3) |
| 2026-12-30 | ronda 3 | Three reviewers without context, on the code: the result, the life of the helper, and the spec against the code. 8 serious, 6 of them proved with a real pytest. False greens: a helper that is ended does not tell what fails at the end of the session, and a failure on skipping was lost after a late answer. False reds with nothing shared: a conftest that sets `PYTHONPATH` or forbids the network on being imported. A report of the main process with half of the tests, and Ctrl-C at a terminal with the main run away, which launched pytest again. All corrected, each with its test, and the medium and minor ones too |
| 2026-12-30 | ronda 3, segunda vuelta | The first reviewer again, on the corrections, with pytest 7.4, 8.3, 9.0 and 9.2: seven of the eight right. A conftest could still see what trun adds to `PYTHONPATH`: now it is taken out on loading the plugin, before any conftest, and put back only for the workers |
| 2026-12-31 | desarrollo | Measured with a real suite (CA-15), which was not shared because of two hooks of its conftest that do nothing without a variable of theirs, and nothing said so: R-19, CA-21, D-16 and `share = true` come from there |
| 2026-12-31 | puerta | Green on the Mac. One run before it went over its time in a group of the e2e, with a long job of another machine running there at the same time |
| 2026-12-31 | aprobación | The mock-up of the panel (R-18), with four screens and told that the tests of each machine are not known until the end: "ok" |
| 2026-12-31 | desarrollo | The panel as in the mock-up, with CA-22 in a real Chrome. On writing its test: after a suite repeated whole, what each machine ran does not add up to the result, and it is not shown |
| 2026-12-31 | ronda 4 | A reviewer without context, on the panel: 1 serious (from a thousand jobs on, History wrote the figure twice), 5 medium and 4 minor. All corrected. The medium ones: an open History did not notice the helper, a job stopped halfway lost it, one repeated after a cut kept the earlier one, its times were not put right with another clock, and the test did not look at the other machine while it runs |
| 2026-12-31 | puerta | Green on the Mac with the panel, after the corrections of round 4 |
