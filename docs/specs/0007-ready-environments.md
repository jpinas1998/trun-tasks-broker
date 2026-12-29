# 0007 · Ready environments on the other machines

**Estado:** en desarrollo
**Asked by:** Joaquín, in the conversation · **Date:** 2026-12-28 · **Branch:** `feat/stats-waiting`

It is the third of three, after [0005](0005-measure-the-split.md) (measuring) and [0006](0006-lock-by-resource.md)
(what can run at once).

## Análisis

What was asked for, in their words: "the machine that asks for the work to be shared out has to define which
requirements are needed to then prepare an environment in the place where the tests are going to run", "not with
Docker"; and "a sort of task that runs every day, 2 days or every so often, as set in the configuration, that does the
clean-up of those work environments".

**What there already is.** The machine that launches looks for the lockfiles and sends the command to install
(`internal/profile/leave.go`, `Dependencies`). The other one runs it inside the job itself, in the copy of each folder
(`internal/remote/executor.go`, `install`). The clean-up runs once a day, with no way to change it, and deletes the
copies unused for 30 days (`internal/daemon/cleanup.go`).

**Why it fails.** Checked on the Mac on 28/12/2026, in throwaway copies:

| Project | What happens | Why |
|---|---|---|
| caefy | 102 jobs ended with "exit 4", without loading a single test | `pydantic` is missing: it is in the requirements of `services/docker`, and trun only looks in `services`. In the only copy that installed both, the tests load. trun blamed the `.env` |
| eco | "it does not have .venv/bin/python" | the requirements are in `backend/requirements`, and trun does not look there. Besides, it points to Python 3.14, and trun uses whichever `python3` comes first |
| voltia, Django | every command fails there and is repeated | `SECRET_KEY` does not arrive. With any value, `manage.py check` passes |
| voltia, Vitest | no Vitest goes to the Mac in 24 h | one test fails there, and the mark is for the whole runner without saying which one |

There are two underlying faults: trun does not compare what it installs with what works here, and it discovers the
same lack once per command (there are 91 marks, almost all with two causes).

**What is gained.** After 0006 it takes away hardly any more waiting: what it removes is repetitions, 284 of the 532
jobs that left. And it is what is needed to send the Mac more work than it gets today.

**Sharing an environment between branches** saves disk but not time: on the Mac, cloning caefy's `node_modules` takes
from 4 to 16 s, and installing it, 6. And two branches with the same lockfile may need different things. It is left
out (D-7).

## Alcance

**In:** the recipe of each project, worked out by the machine that launches; trying it on the others before sending
them jobs; a state with its cause instead of a mark per command; a test that only fails there setting aside that
command and not the whole runner; and the configurable clean-up.

**Out:** Docker; databases and servers on `localhost`; installing Python, Node, Flutter or browsers (RF-81: it says
what is missing and how to install it); sharing environments between branches (D-7); sending the quality gate to
another machine, which needs the git history; and preparing the environment on the machine where the job is launched.

## Reglas

The recipe:

- **R-1** The recipe says what a language (Python, Node or Dart) needs in a folder of a project to run on another
  machine: the version of Python and the programs; the installation steps, each in its folder and with the files it
  depends on; the test values; and how it is checked. The machine that launches makes it, and it travels with the job. A
  command with two languages needs both. It is the same recipe, on any branch, if the steps, the content of the
  lockfiles or requirements, the version and path of Python and the Flutter of `fvm` match; if not, it is another one,
  not tried yet. The other files of R-12 only make it install again when a job starts. Changing the values or the check
  makes it check again, not install again.
- **R-2** It comes from three places, and the first rules over the next: the project's `.trun.toml`; its section in
  `config.toml` (0006, R-17); and what trun detects. A step declared in `steps` says its language (`for = "python"`)
  and replaces only what was detected for that language in its folder. `install`, which already exists, still replaces
  everything; with both at once, `CONFIG_INVALID`.
- **R-3** Lockfiles are treated as until now (0003, R-14): `uv.lock`, `poetry.lock`, `Pipfile.lock`,
  `package-lock.json`, `npm-shrinkwrap.json`, `pnpm-lock.yaml`, `yarn.lock` and `pubspec.lock`; without any,
  `package.json` or `pubspec.yaml`. In Python without a lockfile, trun looks at all the requirements files git tracks
  in the project (the `.txt` with "requirements" in their name or in that of their folder) and picks the fewest that,
  through the ones they include with `-r` and with what their packages ask for (extras, only if the file names them),
  bring every package installed here that some file names. In a tie, the one that names fewer packages that are not
  here; then, the closest to the command's folder; and then, alphabetical order. The version the file says is
  installed, and `trun recipe` names the ones that are not the version here. It only reads names and versions: it runs
  nothing.
- **R-4** A package installed here that is in no file, and that no other installed package asks for, not even as an
  extra, is not installed there on its own: `trun recipe` names it, with the line to add it. `pip`, `setuptools` and
  `wheel` do not count. It may be private, and asking a public index for it by name would bring somebody else's.
- **R-5** The Python environment of here is the one the command names or, if it names none, the closest `.venv` or
  `venv` going up from its folder, without leaving the project. There trun creates it at the same path and with the
  same version, not counting the last number, and installs in it all the chosen files with a single command, unless
  some carry `--hash` and others do not: then, one per file. The declared steps run with it activated. uv is asked for
  that version without downloading it; poetry and pipenv, to leave it in the project. If that version is not there, no
  other is used: "it lacks Python 3.14". For that, each machine announces every version of Python it has.
- **R-6** If there is no environment here to compare with, as in a newly created worktree, the same files, the same
  version of Python and the same path are used as in the last recipe that worked for that folder and that language, if
  those files are still there. If not, those of the folder, as until now.
- **R-7** `.env` files still do not travel (0003, R-13). A project can set test values, `[copy] values = { SECRET_KEY
  = "only-for-tests" }`. They are only set on the other machines, in the check and in a command whose parts are all
  tests, never when installing, in a build or in a script, and only if that name does not already come in the command,
  in the variables that travel or in a `.env` declared in `include`. They are not secrets, because they are in a
  configuration file; `trun recipe` shows the names, not the values. trun never takes a value out of a `.env`: it says
  which name is missing and in which file here it is.

Trying it first:

- **R-8** A recipe that a machine has not tried is tried there in the background, when a job that could leave is
  launched. Only on machines that would take that job now (0003, R-3), except for the CPU or for being full. The job
  does not wait: it goes to another machine or to where it was launched, and if it is still in the queue when the
  recipe is ready, it can go then. With the recipe ready, another folder with the same one installs its own when its
  job starts, as until now.
- **R-9** If the only machine that can do the job is trying the recipe, the job waits for it, and says so with the
  time it has been: "Mac is preparing voltia's environment, 40 s". It counts towards `--max-wait`. While it waits it
  asks for the trial again whenever nobody is trying that recipe; if none can start in `machine_wait_s`, it ends with
  75 and says why. A machine that does not answer does not count as ready. If the dependencies are missing here
  (`node_modules` or the Python environment is not there, and the runner is not found anywhere else either, and the
  command does not install them itself, as `uv run`, `npx` or `npm ci && …` do), this machine does not count while
  another one has the recipe ready or is trying it, nor is it any good for checking (0003, R-20 and R-27; here, R-17):
  the result there counts, "unchecked". If no other is left, it runs here, as without trun.
- **R-10** On each machine one recipe is tried at a time, with the limits of a job and 2 cores of its budget at most.
  It does not start with the CPU held back or with little memory (0006, R-13), unless nothing is running on that
  machine: then it starts with one core. With less disk than `min_free_gb` it does not start. It is seen in "Now" and
  can be cancelled: the recipe is left untried, it is not tried again for 10 minutes, and a job that could only go there
  ends with 75 and says so. After 15 minutes it is cut off, and it counts as failed on installing (R-15, R-16). If the
  copy cannot be made or put in place, the job no longer waits for a trial: it goes, and says why itself.
- **R-11** Once the copy has arrived, the trial belongs to that machine: it goes on even if the command that asked for
  it ends or the network goes. A cut-off during the copy cancels it, and it is attempted with the next job. Whoever
  launched is never made to wait for this. Unlinking the machine that asked for it stops it.
- **R-12** Nothing halfway or old is ever used. Before installing or deleting dependencies, the note of what is
  installed is removed, and all the dependency folders under it, also those of its workspaces, are set aside by renaming
  them, outside the copy, with the copy reserved as if a job were using it. What was set aside and not deleted is
  deleted when `trund` starts or cleans. The steps of one folder are a single installation: if one changes, it is set
  aside once and all of them are repeated in order. The note also depends on the version and path of the Python
  environment; on the version of Node and the Flutter of `fvm`; on the files reached by `-r` and `-c`; on
  `package.json`, "pyproject.toml" and `.npmrc`; and, if the project uses Prisma, on its `.prisma` files. Other code
  generators are declared in `depends_on`.

Checking:

- **R-13** Once installed, it is checked there with the code of the job that asked for it, in 2 minutes at most:
  - pytest: its arguments and `--collect-only -q`, without those for reports, coverage, workers or how much it writes
    (`-q`, `-v`). What counts is the exit code and the tests it lists, not the summary.
  - Django: `manage.py check`, only with `--settings` and `--pythonpath`.
  - Vitest, Jest, Playwright, Flutter, the known builds and the checks of 0008: that they start with `--version`.
  - A script is not checked, because that would do its work: with its dependencies installed, it is ready.

  The project can set another command per runner: `check = { pytest = "…" }`. A command that names a path that does not
  travel, unless it is what the command writes, neither tries a recipe nor counts towards leaving one broken (R-17), and
  what a command that names files does not load only sets that command aside.
- **R-14** The state belongs to each recipe and each runner, on each machine, and holds for all the folders with that
  recipe. Not loading means giving no summary, running no test, or failing to import a test file. It can be:
  - **ready**: the check passed, or only some files do not load. It takes jobs.
  - **broken**: it could not be installed, the version of Python or a program is missing, or in the check nothing
    loads and here that same job, with the same code, did load. It carries a cause in one line and what to do. What
    fails on installing breaks all the runners of that recipe; what fails on checking, only its own.
  - **unchecked**: nothing loads there, and nor does it here, or it is not known whether it does; or its time ran out.
    It takes jobs as today (0003, R-20), and it is checked with the next one.
- **R-15** No command of that runner goes to a machine with the recipe broken, and nothing is repeated because of it. It
  is said once a day to whoever launches, and always in `trun recipe` and on the machine's page. What failed on
  installing is tried again with the next job, after 10 minutes; what it lacked, as soon as it appears, as today (D-24);
  the rest, after 24 hours, or when `.trun.toml`, the project's section in `config.toml` or a file declared in `include`
  changes; and all of it, with "Try again". Trying something broken again installs from scratch. `--host` ignores the
  state: it installs and runs.
- **R-16** If all the machines that can do a job are broken, it does not wait for them to be fixed. If a program or
  the version of Python is missing, it ends with 127. If it failed on installing less than 10 minutes ago, it ends
  with the output and the code of that time (0003, CA-40), and says when it is from; if longer ago, it is tried again
  and the job waits for it (R-9). If only the check failed, it goes to the first one and whatever comes out counts.
- **R-17** If on a ready machine a job does not load one of its test files, it is always repeated here, even if that
  command had already passed there. If here it loads with the same code, only that command stops going (0003, D-25).
  If two different commands in a row of that runner with that recipe load nothing there and do here, the runner is
  left broken.
- **R-18** When a test or a check fails there and passes here, only that command stops going, of any runner (0003,
  D-26), and the reason names the tests. Everything of that runner in that project that had passed there is forgotten:
  if another command includes the same test, the first time it is repeated here.

Cleaning up:

- **R-19** The clean-up runs every `every_days` days (1 by default, from 1 to 30), and also when the disk drops below
  `min_free_gb`, before it stops taking jobs. If the machine was off or asleep, on coming back. It deletes what it
  does today (0003, R-15): the copies of deleted worktrees and those unused for `work_ttl_days` (30), with their
  dependencies.
- **R-20** Besides, installed dependencies do not go over `deps_max_gb` on each machine (10). If they do, those of the
  copies unused for longest are deleted. The code of those copies stays, and the dependencies are installed again when
  needed. With less than `min_free_gb` free, the ones unused for longest are deleted until it is reached, even under
  the maximum.
- **R-21** What a job or a trial is using is never deleted, nor the dependencies used in the last hour. What the person
  has in their folders is never touched, not even if a copy reaches them through a link.
- **R-22** `every_days` holds for all the machines, like the other shared settings (0004, R-15), and `deps_max_gb`,
  for each one. Lowering the maximum deletes nothing until a person confirms it, as with the copies (0004, R-25). Nor
  does it the first time, on updating: the panel says how much would be deleted, and, if the disk is short meanwhile,
  that this is why the machine takes no jobs. A machine with an earlier version does not see `every_days`: it goes on
  cleaning every day (D-19).
- **R-23** `trun prune` cleans at once, with the same rules, and `trun prune --dry-run` says what it would delete and
  how much it takes up. The first is still for a person; an agent can use the second.

What is seen:

- **R-24** `trun recipe` says, for the folder you are in, the recipe with the origin of each part, and the state of
  each runner on each machine, with the cause and the exact line that fixes it and where to put it.
  `trun recipe prepare [machine]` tries it now and waits. An agent can use both, and they have `--json`. It is not
  called `trun env` because `trun env CI=1 pytest` is already running the program `env`, and it still is.
- **R-25** A machine's page shows the recipes of each project with their state, how much their dependencies take up,
  when it was cleaned and when it is due. "Try again" is still there.

## Criterios de aceptación

- **CA-1** Given a project with two files in `backend/requirements`, dev and prod, both with `-r` to a base one, and
  an environment in `backend/.venv` made here with the first, when I launch pytest, then the other machine installs
  only the dev one, at that same path, it ends up ready and the tests run there at the first go, without being
  repeated.
- **CA-2** Given a project with its development requirements in the root and a package that is only in those of the
  `docker` folder, installed here, then the recipe carries both files in a single environment and no command fails
  there because of that package. A third file, for documentation and with hashes, which only matches in a package that
  another one already asks for, does not go in. With two files that are worth the same, the same one always comes out.
- **CA-3** Given a package installed here by hand, then it is not installed there, and `trun recipe` names it with the
  line to add it; and one that only another package asks for is not named.
- **CA-4** Given a Django project that does not start without `SECRET_KEY`, which is in a `.env` here, then Django is
  left broken on the other machine, and `trun recipe` says the name, the file and the line to put, without the value;
  10 different Django commands after that do not go there and are not repeated, but one with `--host` does; the same
  project's Vitest does go; and on declaring the test value, Django ends up ready and goes, without installing again,
  also with `manage.py test apps.web --parallel 4`.
- **CA-5** Given a machine not tried yet and this one with room, when I launch a 2 s test, then it starts here at once
  and finishes without waiting for the trial, which goes on there if the copy had already arrived; if not, the next
  job does it.
- **CA-6** Given this machine full and a job queued, when the other one finishes the trial, then the job goes to it.
  Given a new worktree without `node_modules`, the job waits for the other one to finish the trial and passes there,
  instead of failing here; also with the recipe already ready and this machine first on the list. If it passes there
  with skipped tests, the code is 0 and the machine is not marked. Given a new worktree and `uv run pytest`, this
  machine does count, and a test that only fails there is repeated here and passes.
- **CA-7** Given two worktrees with the same recipe, already ready, then the first job of the second goes straight to
  the other machine, installs its own and sees nothing of the first.
- **CA-8** Given a change in a file reached by a `-r`, then it is installed again in that folder, and not in the
  other. Given a change only in `schema.prisma`, then `tsc --noEmit` gives there the same as here. With two steps in
  one folder, when the second changes both end up done. With another version of Node, it is installed again. A change
  in `package.json` does not make it try Python again.
- **CA-9** Given a project whose environment here is Python 3.14, and another machine that only has 3.12, then there
  it is left broken with "it lacks Python 3.14"; and if it has both, it is created with 3.14 even if `python3` is the
  other one, also from a new worktree without an environment. With uv none is downloaded.
- **CA-10** Given a branch with pytest's `conftest` broken, and also `pytest tests/a.py` with a misspelt `import` that
  is corrected while the job is in the queue, then the recipe is not left broken on the other machine. Nor is it if
  the first command is `pytest scratch/a.py`, which git ignores, or two in a row like that, or `pytest -q`.
- **CA-11** Given a ready recipe and a command that names a file that does not exist there, even if that command had
  already passed, then the result here counts and only that command stops going. If the next different command does
  not load there either and does here, the runner is left broken, and the third no longer goes. Given a whole `pytest`
  with one file out of 500 that cannot be imported there and can here, the result here counts, and `pytest tests/a.py`
  still goes.
- **CA-12** Given a Vitest test that fails there and passes here, launched with `vitest run src/pages/clients`, then
  that command does not go, the reason names the test, and `vitest run src/other` still goes; and `vitest run`, which
  had already passed there, is repeated here if it fails, also when the mark has expired. With Playwright, the same.
- **CA-13** Given `kill -9`, running out of disk or changing the lockfile halfway through an installation, and going
  back afterwards to the earlier lockfile, then it is installed whole again and no job uses what was left halfway.
- **CA-14** Given a clean-up that deletes some dependencies just when a job arrives at that copy, repeated 100 times,
  then the job never runs with them halfway.
- **CA-15** Given a machine trying a recipe, then it does not go over its budget of cores or start another, and
  cancelling it from "Now" ends it in under 12 s. With "Use" switched off nothing is tried there. Given a script with
  `outputs`, it is not run a single time more than those the agent launches.
- **CA-16** Given that the only machine with Flutter cannot install the dependencies, then the job ends with that
  output and that code, the first time and the following ones, without being left waiting; and if after 10 minutes it
  can be installed, the next job runs. With another machine that can, the one that failed takes jobs again without
  anybody doing anything.
- **CA-17** Given that the only machine that can has its CPU at 95 % because of another program, with no trun jobs,
  then it tries the recipe with one core and the job runs. If that trial is cancelled, the job ends with 75. If the
  copy is cut off, or `trund` is restarted there, the job asks again and runs; and if it can never start, it ends with
  75 after `machine_wait_s`. A trial of more than 15 minutes is cut off and counts as failed on installing. If a
  program is missing, it ends with 127.
- **CA-18** Given `every_days = 2`, then it cleans every 2 days; and if the machine was asleep when it was due, a few
  minutes after coming back. What was used since the last clean-up is compacted, however long ago that was.
- **CA-19** Given dependencies that go over the maximum, then the least used are deleted, never those in use or used
  in the last hour, and the code of those copies is still there. Given 9 GB of them, under the maximum, and the disk
  under `min_free_gb`, then they are deleted until it is reached and the machine takes jobs again.
- **CA-20** Given a machine with more dependencies than the maximum that is updated to this version, then it deletes
  nothing until a person confirms it, and says how much would be freed.
- **CA-21** Given `trun prune --dry-run`, then it lists what would be deleted with its size and deletes nothing;
  `trun prune` deletes exactly that.
- **CA-22** Given the value of a `.env` here, then it does not appear in the recipe, `daemon.log`, the history or
  `trun recipe`; and that of a `values` with the name of a secret, not in the last three either. A build receives no
  `values`.
- **CA-23** Given `trun env CI=1 pytest` with a broken test, then pytest runs and it comes out in red.
- **CA-24** Given the real eco, caefy and voltia, launched from the Ubuntu, then the first two end up ready on the Mac
  without writing anything, and voltia, with one line; at least one job of each runs there and counts; and in a week
  less than 5 % of what leaves ends up on another machine because of something on the Mac (0005, R-12).
- **CA-25** Given `steps` and `install` at once, or a step without `for`, then `CONFIG_INVALID`; and the page of a
  machine shows each recipe with its state, its cause and how much it takes up, and "Try again" makes it be tried.

## Diseño

- `internal/recipe`, new: it makes the recipe of a folder. `Dependencies` moves here. Choosing the requirements (R-3)
  runs nothing and does not use the network: it is tested with sample folders.
- `internal/remote`: `install` stays, with R-5 and R-12. There is a new request, trying a recipe, with the same copy,
  the same limits and the same channel. The copy is still read by the `trun` command, never by `trund` (ADR 0002).
  Whether the tests loaded here is known by `trund` from the result of the job, and it sends it to the other machine.
- The state of each recipe lives in `~/.trun/projects.json` on the machine that runs it, with the cause and the final
  output, passed through the censor. Only the state and the cause travel with the machine's state, like the marks; the
  output is asked for when it is needed.
- `internal/outcome`: it says which test files could not be imported, which today count as failed tests (pytest,
  Django, Vitest and Jest).
- `internal/plan`: the state is one more condition of the machines, like the marks, and trying has its own cause of
  waiting (0005, R-4).
- On the machine that launches: `~/.trun/recipes.json`, the last good recipe of each project (R-6): names of files,
  version of Python and path of the environment. No values.
- `internal/daemon/cleanup.go`: the interval and the maximum, on top of what there already is.
- `.trun.toml`, and the same in `config.toml` per project:

  ```toml
  [dependencies]
  steps = [{ for = "python", in = "services", install = "pip install -r docker/requirements.txt", depends_on = ["docker/requirements.txt"] }]
  check = { pytest = "pytest --collect-only -q" }

  [copy]
  values = { SECRET_KEY = "only-for-tests", DEBUG = "True" }
  ```

## Plan de pruebas

The `e2e` ones use sample projects that repeat the cases of eco, caefy and voltia, with a package index in a folder:
no internet.

| CA | Test |
|---|---|
| CA-1, CA-3, CA-9 | `internal/recipe/recipe_test.go` and `e2e/cases_test.go`; the line of CA-3, `internal/client/recipe_test.go` |
| CA-2 | `internal/recipe/recipe_test.go` |
| CA-1, CA-4, CA-9 | with the real tools, `e2e/real_test.go` |
| CA-4, CA-22, CA-23 | `e2e/ready_test.go` and, the lines, `internal/client/recipe_test.go` |
| CA-5, CA-6, CA-7, CA-10, CA-12 | `e2e/ready_test.go` |
| CA-8, CA-13 | `internal/remote/remote_test.go` |
| CA-11 | `internal/outcome`, its tests, and `e2e/ready_test.go` |
| CA-14, CA-18, CA-19 | `internal/daemon/cleanup_test.go` |
| CA-15, CA-16, CA-17 | `internal/plan/ready_test.go` and `e2e/ready_test.go` |
| CA-20 | `internal/daemon/cleanup_test.go`, `e2e/cases_test.go` and, the panel, `e2e/browser_ready_test.go` |
| CA-21 | `e2e/cases_test.go` |
| CA-24 | manual: a week of use, with `trun stats --days 7` stored in `docs/results/` |
| CA-25 | `internal/config/config_test.go`, `internal/panel/panel_test.go` and `e2e/browser_ready_test.go` |

## Impacto

- **Disk:** it goes down on the Mac, which today has 20 GB free and 19 in copies: the ceiling is 10.
- **Code of the project is installed in the background** on your other machines, as your user, before a job needs it.
- **Network:** the packages are downloaded from the internet on the machine being prepared, as today.
- **It changes 0003** (R-14, R-15, R-20 and R-21, shortened and pointing here) and **0004** (R-13, R-15 and R-25).
- **Documentation:** `docs/SPEC.md` 1.5 (RF-39, RF-43, RF-93, RF-102, 6.1, 6.2, 7.1, 8.2) and `docs/cases.md`.

## Preguntas abiertas

None.

## Decisiones

- **D-1** (la persona) Who says what the environment needs? → The machine that launches (R-1).
  - Por qué: "in the end, the machine that is running the code knows that".
  - Otras opciones: B) having the machine that receives find it out, as today.
- **D-2** (la persona) How often is it cleaned? → Every 1 day, and it is changed in the configuration (R-19).
  - Por qué: "every day, 2 days or every so often, as set in the configuration".
  - Otras opciones: B) only when disk is short.
- **D-3** (al escribirla) Does a recipe have to be written in each project? → No: trun works it out by comparing with the environment here, and only what it cannot know is written (R-2, R-3).
  - Por qué: that way eco and caefy are fixed without touching anything; voltia needs one line.
  - Otras opciones: B) always declaring it: nobody maintains it.
- **D-4** (al escribirla, delicada) Where does `SECRET_KEY` come from? → From a test value that you set; trun never copies the one in the `.env` (R-7).
  - Por qué: it may be the production one. It keeps what was already decided in 0003 (D-5).
  - Otras opciones: B) copying the `.env` if you declare it, which `include` already does; C) having trun make up a value.
- **D-5** (al escribirla) Does the job wait for the environment to be tried? → No, unless it can only go there (R-8, R-9).
  - Por qué: it may take minutes, and the job can already start somewhere else.
  - Otras opciones: B) waiting if there is a long queue here.
- **D-6** (al escribirla) Does trun install Python, Node or the browsers? → No: it says what is missing and the command to install it (R-5).
  - Por qué: it changes the machine outside `~/.trun`, and that was left for v2 (RF-81).
  - Otras opciones: B) installing them inside `~/.trun` if `uv` is there.
- **D-7** (ronda 1, delicada) Do branches with the same dependencies share an environment, as I proposed to you? → No, for now: each one installs its own.
  - Por qué: it takes as long as installing, and two mixed branches can give a false green. The maximum of R-20 solves the disk.
  - Otras opciones: B) sharing them: some 1.5 GB less for each branch of caefy.
- **D-8** (ronda 2, delicada) How much can the dependencies take up? → 10 GB per machine; the first time it asks before deleting (R-20, R-22).
  - Por qué: your Mac has 20 GB free. What is deleted is installed again by itself.
  - Otras opciones: B) also deleting those unused for 14 days; C) no maximum.
- **D-9** (ronda 3) A test that only fails there, does it set aside the whole runner? → No, only that command (R-18).
  - Por qué: one voltia test left the Mac a day without any Vitest. It costs one repetition for each different command that includes that test.
  - Otras opciones: B) setting aside the ones that include that test, by their paths: more cases in which to get it wrong.
- **D-10** (ronda 1, delicada) Is a package that was put here by hand and is in no file installed there? → No: it says which one it is (R-4).
  - Por qué: a private one would be asked of a public index. Besides, the project should declare it.
  - Otras opciones: B) installing it with the version here.
- **D-11** (ronda 1) Where is a new recipe tried? → On all the machines that could take that job, one by one (R-8, R-10).
  - Por qué: they are ready when needed. With "Use" off, no.
  - Otras opciones: B) only on the first of your list.
- **D-12** (idea) Prepare the machine where it is launched too, in a new worktree? → Left out.
  - Por qué: there trun does not write in your folders (`docs/cases.md`).
  - Otras opciones: B) offering it with `trun recipe prepare` when a person asks for it.
- **D-13** (idea) Send the quality gate to the other machine? → Left out: it is the next step.
  - Por qué: it needs the git history. In the simulation, waiting would go down from 18 h to 10.
  - Otras opciones: B) putting it in here.
- **D-14** (ronda 2) If only one machine can do something and it fails on installing, when is it tried again? → With the next job, after 10 minutes (R-16).
  - Por qué: it may have been a two-minute internet cut.
  - Otras opciones: B) on every job, which takes longer to fail; C) only after 24 hours.
- **D-15** (ronda 2) When is a runner taken as broken if the check passed? → When two different commands in a row do not load there and do here (R-17).
  - Por qué: just one may be down to that command.
  - Otras opciones: B) at once.
- **D-16** (ronda 3) In a new worktree, without dependencies, is this machine any good for checking what left for another? → No: the result there counts, "unchecked" (R-9).
  - Por qué: here it would always fail: a red for something that passed.
  - Otras opciones: B) not sending out the jobs of a worktree without dependencies.
- **D-17** (ronda 4) And if the command installs them itself, like `uv run pytest`? → Then this machine does count, as today (R-9).
  - Por qué: it would not fail here, so the reason of D-16 does not hold.
  - Otras opciones: B) the same as the rest, with a possible false red.
- **D-18** (ronda 4) What if the disk is short and nobody has confirmed the first clean-up? → Nothing is deleted, the machine takes no jobs and the notice says why (R-22).
  - Por qué: deleting for the first time belongs to a person.
  - Otras opciones: B) delete just enough, because what is deleted is installed again.

- **D-19** (al programar) How is `every_days` shared with a machine that has an earlier version? → In a part of the shared settings that it keeps and does not read (R-22).
  - Por qué: waiting until all of them have this version leaves the setting dead because of one that is off.
  - Otras opciones: B) waiting, as in 0006, R-16.
- **D-20** (al programar) What does the hour of R-21 hold for? → For the dependencies; a copy whose folder no longer exists goes at once, as today.
  - Por qué: nobody can launch from a folder that is not there.
  - Otras opciones: B) for everything.
- **D-21** (al programar) And if it is a build that fails there and passes here? → That runner stops going, as today (0003, R-20).
  - Por qué: it has no other tests to save, and it usually fails because of the machine.
  - Otras opciones: B) only the command, as with a test.
- **D-22** (al programar) When is an "unchecked" recipe looked at again? → When the job already runs somewhere else.
  - Por qué: both wanted the same copy and one waited for the other.
  - Otras opciones: B) before the job, which delays it.
- **D-23** (al programar) What counts as confirming the first clean-up? → The panel, `trun prune`, or that nothing goes over the maximum (R-22).
  - Por qué: with nothing to delete there is nothing to ask.
  - Otras opciones: B) always.
- **D-24** (al programar) What if what is missing there is a program that machine does have, under another name? → It counts as one more failure on installing or checking (R-15).
  - Por qué: "as soon as it appears" would try it again at once, and for ever.
  - Otras opciones: B) waiting for another name to appear.
- **D-25** (al programar) And what a command installs itself, as in `npm ci && npm test`? → It only counts as installed if it ends well and could not have ended well otherwise; if not, the next job installs again (R-12).
  - Por qué: cut off, or with other packages, what it leaves is not what the lockfile says.
  - Otras opciones: B) never, and then each job of those installs twice.
- **D-26** (al programar) How is it known that this works with the real tools? → With `e2e/real_test.go`, on purpose: it needs the internet.
  - Por qué: a pretend Python hid that every second job of a project would have failed.
  - Otras opciones: B) in every gate, which would depend on the network.
- **D-27** (al programar) Where is the maximum changed? → On each machine's page, "At most", and with `trun config set` (R-22, R-25).
  - Por qué: each one has its own disk, and the question of the first time needs a way to say "more".
  - Otras opciones: B) in Settings, the same for all.
- **D-28** (al programar) What does the page say of a failure that no longer holds? → That it did not work, and that it will be tried with the next job (R-15).
  - Por qué: "Ready", ten minutes after not installing, was not true.
  - Otras opciones: B) saying nothing until it is tried.
- **D-29** (al programar) And if the Python of there cannot make environments, as in an Ubuntu without `python3-venv`? → uv makes it, if it is there; if not, it says what to install (R-5).
  - Por qué: Joaquín's is like that, and it needs sudo.
  - Otras opciones: B) only saying it.

## Solución

- **The recipe.** `internal/recipe`: what is installed (`python.go` compares with the environment here) and how it is
  checked without running a test (`check.go`).
- **There.** `internal/remote/install.go` installs step by step, each with its note, and never uses what was left
  halfway; `trial.go` checks. A trial is an order like a job's, with a negative number, sent by the `trun` that
  launches.
- **Who gets what.** `internal/plan/ready.go`, with no clock and no I/O. In `internal/daemon`, `trials.go` starts them,
  `recipes.go` answers `trun recipe` and `cleanup.go` cleans.
- **What fails there.** `internal/client/rounds.go` decides what is repeated here and what is learned.
- **The panel.** `internal/panel/web/machine.js` says how each project is, `installed.js` what is installed and its
  question, and `now.js` what is being prepared.

## Resultado

Programmed, not closed: the harness does not recognise the tests in Go (told in 0002).

- **With the real tools** (pip, uv, npm, pytest, Django and Vitest), on the Mac and on Ubuntu, where uv makes the
  environments because Python cannot (D-29): `e2e/real_test.go` passes.
- **Not checked:** CA-24, which needs a week of use on both machines.
- **Known and left:** a project nobody has tried on a machine is shown as "Ready", as before.

## Registro del ciclo

| Fecha | Fase | Resultado |
|---|---|---|
| 2026-12-28 | análisis | The failures of caefy and voltia reproduced in throwaway copies, and that of eco seen. |
| 2026-12-28 | especificación | 25 rules and 21 criteria |
| 2026-12-28 | ronda 1 | 4 serious, 5 important and 1 minor, accepted. A half-deleted environment could be used and a test value could end up inside a build. Sharing environments is taken out (D-7) |
| 2026-12-28 | ronda 2 | 6 serious and 4 important, accepted: the check could run a real script and there were endless waits. The 14-day limit is taken out |
| 2026-12-28 | ronda 3 | 4 serious and 3 important, accepted: caefy would never have been installed, and a worktree without dependencies gave false reds. The comparison of paths is taken out (D-9) |
| 2026-12-28 | ronda 4 | Joaquín asked for more rounds. 2 serious, 8 important and 6 minor, accepted: a job could wait for ever for a trial. 25 rules and 25 criteria remain |
| 2026-12-29 | aprobación | Joaquín, on asking for round 4: "go all the way, and do more rounds on the specs if there are gaps or improvements left". The report was shown when starting |
| 2026-12-29 | programación | In 16 commits, with a test for each criterion that does not need the panel or a week of use |
| 2026-12-29 | revisión 1 | Two reviewers, 22 findings, 5 of them serious, all corrected with tests: a copy that could not be made repeated the trial for ever, and with `source .venv/bin/activate && pytest` nothing was tried |
| 2026-12-29 | revisión 2 | Another reviewer: nothing serious, 5 important and 6 minor, all corrected. One of its tests and the real tools found two serious faults: Python was taken from the environment to be replaced, and `npm test -w web` installed nothing |
| 2026-12-29 | aprobación | The mock-up of the panel, by Joaquín: "si dale" |
| 2026-12-29 | revisión 3 | Of the panel and RF-24, two reviewers: 9 important and 7 minor, all corrected with tests. The question before deleting could announce less than would go, and a job could stay on the E-cores because of what it used itself |
| 2026-12-29 | puerta | `harness gate feature`, on Ubuntu: 16 of 16 green |
