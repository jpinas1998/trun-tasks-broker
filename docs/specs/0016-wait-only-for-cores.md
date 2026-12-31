# 0016 · A job waits only for cores, and trun knows more commands

**Estado:** en desarrollo
**Asked by:** Joaquín, in the conversation · **Date:** 2026-12-31 · **Branch:** `feat/wait-for-cores-only`

It changes the rule of [0006](0006-lock-by-resource.md): what trun does not know no longer waits for the rest of its
project.

## Análisis

**What was asked**, in their words: "the wait has gone up, that figure is too high… everything is getting slower.
Analyse how to really improve this"; "I have several worktrees of the same project, each one sends its tests, and now
they are being queued; that is not the goal, the goal is that they run in parallel and are queued only when there are
no more cores for what they ask"; "it is time that trun knows those commands, support all of that… and all the
improvements you tell me"; and, on seeing that one of them changed a project: "trun has to be independent of the
projects that use it".

So **nothing here depends on a project or asks for a change in one**: trun knows public tools and looks at what each
command does. The figures come from real projects; the rules do not.

**How it works today.** `Uses` (`core/profile/uses.go`) gives `common` to Django, Playwright, builds, scripts and
whatever trun does not know, and marks as writing in their folder all but the known tests and checks. `clash`
(`core/plan/share.go`) does not let two jobs of a project that use `common` run at once on a machine, nor two of the
same folder if one of them writes there.

**What the data says** (4,859 jobs of both machines, from 29 to 31/12/2026 at 11:00):

- They waited 91 h. 83 % was for the lock of the project or of the folder, and 5 % for lack of cores. While somebody
  was locked out for over a minute on one machine, the jobs used 3.9 of its 12 cores on average.
- 78 % of the wait was with free cores somewhere. The target is under 10 % (0005).
- More than half of that lock was between jobs of the same folder, so letting only the worktrees overlap would not be
  enough.
- What went up on the 30th were browser tests launched as `python -m …`, unknown to trun: the wait they caused went
  from 0 to 15 h in a day. One took 61 minutes with 0.1 cores and kept back almost everything else of its project.
  Many of them open a server on a port written in their code, so two with the same one cannot run at once.
- Of the 38 tests checked alone because of an overlap, none had clashed. They were only pairs that were already
  allowed to overlap, so it says nothing of the new ones.
- What trun does not know is, in the last 8 days, above all `python -m unittest` (143 times), `make` (100),
  `vue-cli-service` (50), `ruff` (10) and scripts of each project.

**What is gained.** Those jobs, with the real planner of 0.3.1:

| Rule | Wait | 95th percentile | Longest |
|---|---|---|---|
| Today | 65.2 h | 213 s | 106 min |
| Only cores, with no protection at all | 19.8 h | 84 s | 21 min |
| **This spec** | **23.5 h** | **101 s** | **21 min** |
| This spec, if trun knew the port of a command before its first run | 37.1 h | 111 s | 106 min |

The simulator does not count the CPU limit, the memory limit, that jobs slow each other down, nor the ones repeated
alone, which hold back their project (149 had to be in those days, at some 3.6 h of wait): the proportion is what
counts. The time with over 20 GB in use stays the same (96 minutes). The last row is what it would cost to know every
port from the start: the batches that go through all the servers of a project one by one would again keep back the
rest.

**What was looked at and is left out:** agents gave a reason with `--local` for 1,701 jobs. Many are true (a database
or a file of this machine, measuring times); others are a server or a browser that the command itself opens (R-11).

## Alcance

**In:** what each kind of command shares, in its project and in its folder; the ports a command opens; the commands
trun starts to know; and the text that tells agents when `--local` is not needed.

**Out:** changing any project, or its configuration; reading a `Makefile` or a shell script to know what it does
(D-7); two jobs of one folder at once in the same copy on another machine (0003, R-12), which would save 1 h;
reserving memory as cores are reserved (D-3); and repeating alone only what has a sign of a clash (D-10).

## Reglas

What a job waits for:

- **R-1** On one machine, two jobs of a project only wait for each other if they share one of these, unless the
  project says otherwise. If not, they wait only for cores, CPU and memory. It replaces the table of 0006 R-2:

  | What runs | What it shares in its project |
  |---|---|
  | `manage.py test`, `manage.py migrate` and its other orders, `alembic`, `flask db`, `prisma migrate`, `prisma db`, `knex`, `drizzle-kit`, `sequelize` and `typeorm`; and any known test with a database variable or one of `stay_here` (0006, R-3) | `database` |
  | Playwright | `browser` |
  | `flutter test` on a device: with `-d` or `integration_test` | `device` |
  | What installs dependencies: `npm ci`, `pip install`, `uv sync`, `flutter pub get`… | `dependencies` |
  | Everything else: the other tests, checks, builds, scripts and whatever trun does not know | nothing |

- **R-2** In the same folder of the same machine, they also wait for each other in these cases, which replace the
  first sentence of 0006 R-4. On another machine the copy is still for one job at a time.
  - One of them needs the folder for itself: a build that replaces its output (Next, Vite, Flutter, `vue-cli-service`,
    `xcodebuild`); what installs dependencies; `rm` and `rimraf`; and what rewrites the code (R-9). What installs also
    waits for the jobs of other folders whose environment (`node_modules`, `venv` or `.venv`) is a link to the same
    one, and they for it, also while that one is not there because it is being installed again.
  - Both write the same thing: two `flutter test`; two `tsc` or `vue-tsc` that leave files; two that leave the same
    report or the same `outputs`; or the same command, if trun does not know it. It is the same if its folder inside
    the project, its variables and its words are, as its fingerprint already says.
- **R-3** What the project declares in `[uses]` still rules over R-1 and not over R-2, with the same meaning: `django`
  holds only for `manage.py test`, and its other orders follow `script` if it is declared and, if not, use `database`.
  `common` can still be declared, and waits for whatever the others use, by any name. A job of an earlier version,
  which says `common` or says nothing, is treated as it was.
- **R-4** The rest of 0006 stays: the turn (R-6), repeating alone (R-7 to R-12), the memory (R-13), the caps of R-15
  and that a script is not repeated. Only this changes: a clash with something trun does not know keeps no pair apart
  (0006, R-9), because the pair would be of all the scripts of that program.
- **R-5** A check, a test or a build that fails, having overlapped in its folder with something trun does not know, is
  repeated alone, even if those two were proven (0006, R-7): it may have read a file half written. If it passes alone,
  that one counts. For a check, alone is with nothing else in its folder: the rest of its project goes on. Its output
  is held as that of a test (0006, R-12).

The ports a command opens:

- **R-6** Each machine looks at which TCP ports the processes of its jobs listen on, its own and those of others: in
  one go for all of them, shortly after one starts and then every 5 s. When it cannot look, nobody has been looked
  at. It learns them for that command in that
  project: its folder inside the project and its words, without its variables nor the path of its program.
- **R-7** On one machine, two jobs that open the same port, as learnt from their earlier runs there, wait for each
  other, whatever their projects and their folders. The reason says the port: "both open port 9099". If the project
  declares in `[uses]` what a command shares, that rules, and its ports do not count.
- **R-8** What is known of a command changes like this:
  - A run that opens a port under 32768 teaches it at once. One over it, which the system gives at random, only if the
    last two runs opened it.
  - If a run opens another port under 32768 instead of the one known, from then on and for 30 days that command only
    counts what its last two runs opened, whatever the number. It is not instead if a run has ever opened both. One
    that opens another port while somebody it overlapped with has its own open teaches nothing: it may have taken the
    next one because of that.
  - If its output speaks of a port in use, it learns the ports that the jobs it overlapped with had open, of any
    project: it may be the one that could not open it, and may have passed against the server of the other. They count
    even if that command changes port, until it opens others. That it is said in the summary, and with which command
    it is checked, is already in 0006 (R-7 and R-11). If the same is said with nobody around, it does not count for
    that command for 30 days. After a restart of trund it is not known who was around.
  - A port is forgotten after 30 days without being seen, with "Try again", or after two runs in a row that ended
    well, did not open it and overlapped with nobody who had it open. A run that fails, or that was looked at less
    than twice, does not make it forget: it may open it later. One that shows none of its own ports only counts for
    this.

Commands it starts to know:

- **R-9** These are checks, with what 0008 R-6 says of them: 2 cores, they can leave and the hook lets them through.
  With an option that rewrites the code they stay where they are launched and need the folder for themselves. With one
  that leaves a file, they stay and share only that file. Any other order of these programs is still a script.

  | Program | It only checks | It rewrites the code | It leaves a file |
  |---|---|---|---|
  | `ruff check` | without the next ones | `--fix`, `--fix-only`, `--add-noqa` | `-o`, `--output-file` |
  | `ruff format` | `--check`, `--diff` | without them | – |
  | `black` | `--check`, `--diff` | without them | – |
  | `isort` | `-c`, `--check`, `--check-only`, `--diff` | without them | – |
  | `flake8`, `pylint` | always | – | `--output-file`, `--output` |
  | `mypy` | without the next ones | – (`--install-types` installs) | `--junit-xml`, `--…-report` |
  | `pyright` | without the next ones | `--createstub`, `--writebaseline` | – |
  | `prettier` | without the next ones | `-w`, `--write` | – |
  | `stylelint` | without the next ones; it always stays where it is launched | `--fix` | `-o`, `--output-file`, `--cache` |
  | `vue-cli-service lint` | `--no-fix` | without it | – |

  An option of one letter counts too among others or with its value next to it (`-lw`, or `-o` and the file in one
  word), except to say that it only checks, since it may be the value of another one; and so does a format of `pylint`
  with a file (`json:out.json`). With `--watch` (`-w` in `pyright` and `ruff check`) they are a waiting mode, and do
  not go through the queue. `fix = true` in the configuration of ruff counts as `--fix`, unless it has `--no-fix`: on
  another machine what it fixes would be lost. The rest of the configuration files is not read.
- **R-10** `python -m unittest` is a test: 2 cores, it can leave with the environment of the project (0007), it is
  repeated, its summary is read as that of Django and the hook asks for `trun`. `vue-cli-service test:unit` is a test
  too, and `vue-cli-service build`, a build that leaves `dist` or its `--dest`.

Agents:

- **R-11** The text for agents, `trun help agents` and the message of the hook say that a server, a port, a browser or
  a temporary folder that the command itself opens or creates is no reason for `--local`; and that the git
  history does not travel with the code: a command trun does not know already stays, but a test that reads it needs
  `--local`. `trun help agents` also says how a project declares that two of its scripts cannot run at once.
- **R-12** `trun --dry-run`, `trun status` and the panel say what a job shares by its new name: "both use the database
  of shop", "both use the browser of shop", "both open port 9099", "both write coverage/", "the same command is
  already running in this folder". If the one it waits for is of another project, they say of which, and if it is on
  another machine, its number there: `mini/7`; the panel, with no numbers (0003, R-7). In `trun status` the reason
  goes in a row of its own. Of a command trun does not know, `--dry-run` says so, and not that it shares nothing.

## Criterios de aceptación

- **CA-1** Given two scripts, two `make test`, or a script and a build, of two worktrees of one project, and room,
  then they run at once.
- **CA-2** Given two of the same row of R-1 of one project (two `manage.py test`; a `manage.py migrate` and a pytest
  with `DATABASE_URL=postgres://…`; two Playwright; two `flutter test -d`; two `npm ci`), then they go one after the
  other. Two of different rows, or any of them and a script, run at once. Given two worktrees whose `node_modules` is
  the same one by a link, a `npm ci` in one waits for a `make test` in the other, and the other way round.
- **CA-3** Given one folder: `make test`, `pytest`, `tsc --noEmit` and `python -m unittest` run at once; two
  `flutter test`, two `vitest run --coverage`, and twice `make test` go one after the other; `make test` and
  `make lint` run at once; and `next build`, `npm ci`, `rm -rf dist`, `eslint --fix` or `ruff format` wait for
  whatever is there, and the others wait for them.
- **CA-4** Given `[uses] script = ["common"]`, then a script waits for a Django and for another script; given
  `django = []`, two `manage.py test` run at once, and two `manage.py migrate` do not.
- **CA-5** Given a job of an earlier version that uses `common`, then a Django waits for it, and a script does not.
- **CA-6** Given `tsc --noEmit`, or a pytest whose pair is proven, that fails while a script of its folder rewrites
  what it reads, then it is repeated alone, passes, and that is what the agent sees. The check does not wait for the
  jobs of other worktrees. Without a script around in its folder, the check is not repeated.
- **CA-7** Given a script that opens port 18099 and has run once, when it is launched from two worktrees, or from
  another project with a command that also opens it, then the second one waits and says "both open port 18099". Given
  one that opens a free port each time, or `PORT=3001 make e2e` and `PORT=3002 make e2e`, then from the third run on
  they run at once; if the first two were already at once, after one more of each. Given `script = []`, then they
  run at once from the first.
- **CA-8** Given two scripts that open the same port for the first time at once, the same command or two different
  ones, of the same project or of two, and the one that could not open it passes saying "address already in use",
  whichever ends first, then its summary says it and from then on they wait for each other. Given that later it fails
  before opening it, then it is still known; given two runs in a row that no longer open it, or 31 days, then it is
  not.
- **CA-9** Given `python -m unittest`, `venv/bin/python -m unittest discover -s tests` or `vue-cli-service test:unit`,
  then they are tests, with 2 cores, nothing in common and able to leave, and the hook asks for `trun`; the summary of
  a unittest that fails names its tests; and `vue-cli-service build --dest out` brings back `out`.
- **CA-10** Given each row of R-9, then: with what only checks, it is a check that can leave and the hook says
  nothing; with what rewrites the code, it stays and has the whole folder; with what leaves a file, and with
  `stylelint`, it stays; and with `--watch` it does not queue. `ruff check` with `fix = true` in its configuration
  rewrites the code.
- **CA-11** Given the history of `core/simulate`, which knows neither ports nor what a project declares, then the wait
  goes down at least 25 %, the longest one does not grow, and no project with more than 25 jobs waits, per job, 2
  minutes more.
- **CA-12** Given a machine with less memory available than `free_ram_pct`, or its cores taken, then a second script
  of the project waits and says that reason, not the project.
- **CA-13** Given `trun help agents`, the block of instructions and the message of the hook, then they say R-11; and
  given `trun --dry-run` and `trun status` with a job that waits for each case, they say the texts of R-12, and so
  does the panel in Now.
- **CA-14** Given two or more days of use with this version, then the wait per job of `trun stats` goes down at least
  40 % (before, 67 s: the 91 h of the 4,859 jobs of 29 to 31/12), and less than 2 % of the jobs that can be repeated
  end "unchecked" (0006, CA-22). What was waited because somebody ran alone is noted apart.
- **CA-15** Given 4 suites at once and scripts next to them, then the CPU keeps to RNF-01.
- **CA-16** Given a `manage.py test` that clashed with a `make e2e` and passed when repeated alone, then a `make lint`
  and a `manage.py test` still run at once.

## Diseño

- `core/profile/uses.go`: `Uses` adds up what `what` says of each part: what a part shares in its project and in its
  folder. `Usage` gains `Folder`, the things of its folder it writes, next to `Resources`; `Writes` stays for the ones
  that need it whole. The names of R-1 go next to `Common`.
- `core/profile/known.go`, new: the table of R-9. `what` and `check` are there too. In `leave.go`, `StaysHere`,
  `Leaves` and `Reports` look at it, and `languages` has the new programs.
- `core/profile/profile.go`: `unittest` and `vue-cli-service` in the patterns of their profiles.
- `core/outcome`: unittest is read with the reader of Django. `core/recipe`: it comes with Python, and is checked with
  `--help`.
- `core/proc`: `Listening(pids)`, the ports they listen on: `/proc` on Linux and `lsof` on macOS, which `core/system`
  already uses.
- `core/daemon/ports.go`, new: `trund` already knows the process of each job it runs, also those of others. It looks
  at them in one go, keeps what each one has open and what the ones around it had, and stores what it learns next to
  the rest (R-6 to R-8).
- `core/daemon/protocol.go`: the request says its command without variables, so that whoever runs it knows its ports,
  and the environments its folder links to. No machine needs to tell its ports to the others: each one decides about
  itself.
- `core/plan/share.go`: `clash` compares the ports and the environments before the project, and `Folder` when the
  folder is the same, and says what is shared. The rest of the planner does not change.
- `Use` carries `folder`, and whether trun does not know the command; a machine with an earlier version does not see
  them and goes on with `writes`. `RunningJob` does not need them: on another machine a copy is for one job at a time.
  `guests.go`: a variable of that machine makes the job use `database`.
- `core/client`: the reports and the `outputs` become things of the folder; `alone.go`: R-5. `Met` says if the other
  one was in the same folder and trun did not know it.
- `core/panel/web/job.js`: next to the job it waits for, Now says why (R-12).
- `core/simulate`: each job of the history says what it shares with the new names (D-27), and `make` works them out
  for the next one that is taken.
- Texts of R-11: `core/install/instructions.go`, `core/commands/help.go`, `core/hook/hook.go`.

## Plan de pruebas

| CA | Test |
|---|---|
| CA-1 | `core/plan/share_test.go` and `e2e/share_test.go` |
| CA-2 | `core/profile/uses_test.go`, `core/plan/share_test.go` and `e2e/share_test.go` |
| CA-3 | `core/profile/uses_test.go`, `core/plan/share_test.go` and `e2e/share_test.go` |
| CA-4 | `core/profile/uses_test.go` and `e2e/share_test.go` |
| CA-5 | `core/plan/share_test.go` |
| CA-6 | `core/client/rounds_test.go` and `e2e/clash_test.go` |
| CA-7 | `core/proc/ports_test.go`, `core/daemon/ports_test.go` and `e2e/ports_test.go`, on Linux and on macOS |
| CA-8 | `core/daemon/ports_test.go` and `e2e/ports_test.go` |
| CA-9 | `core/profile/known_test.go`, `core/hook/hook_test.go`, `core/outcome/outcome_test.go` and `core/recipe/check_test.go` |
| CA-10 | `core/profile/known_test.go` and `core/hook/hook_test.go` |
| CA-11 | `core/simulate/rule_test.go` |
| CA-12 | `core/plan/share_test.go` |
| CA-13 | `core/install/instructions_test.go`, `core/hook/hook_test.go`, `core/plan/share_test.go` and `e2e/share_test.go`; the panel, `e2e/browser_split_test.go` |
| CA-15 | manual: `python3 e2e/ca02.py … --scripts 4` for 30 minutes; the figures, in `docs/results/` |
| CA-16 | `core/daemon/ports_test.go` |
| CA-14 | manual: `trun stats --days 2` two days after installing it, saved in `docs/results/` |

## Impacto

- **A far-reaching decision changes:** until now, what is unknown was supposed to clash; from now on, that it does
  not. ADR 0005, which amends 0003.
- `docs/SPEC.md`: 3.3, RF-01, RF-18, RF-19, RF-64, RF-101, 6.1, 6.3, 6.4, 10.3, 10.4, CA-03 and the change table;
  RF-29 and RF-94 already cover what is new as they are. 0006 R-1 to R-4, R-6, R-7, R-9, R-12, R-18, CA-3, CA-4, CA-6,
  CA-7 and CA-10 point here; 0003 R-9, 0005 R-4 and R-15, 0007 R-13, 0014 R-5 and 0015 R-1 too; 0008 R-6 and CA-3 (`fvm flutter build`
  no longer uses what is common) and 0014 R-3, CA-1 and CA-4 (nor does `go test -bench`: whoever
  measures times asks for `--alone`, as in 0008 D-10). `docs/cases.md`: the last column and the new rows. `README.md`
  if it tells the rule.
- **No project changes, and none has to declare anything.** One that declared `script = […]` because of its unittest,
  its `vue-cli-service` or its checks has to name them, as with Go in 0014.
- A name declared in `[uses]`, such as `vitest = ["db"]`, no longer waits for the scripts of a project that declares
  nothing of them, because they no longer use `common`. It is said in the notes of the version.
- **Two scripts may get in each other's way** the first time trun sees them open a port, or by something it does not
  see: the same database, a file of `/tmp`, a port inside Docker. The way out is `[uses]`. A script is not repeated,
  because it may have effects.
- **More memory at once.** The brake of 0006 (R-13) lets nobody in below 15 %, but it does not hold back those already
  in.
- Whoever has instructions of their own for agents, instead of the block of `trun setup`, has to add R-11 to them:
  trun does not touch that text.
- No data is migrated.

## Preguntas abiertas

None.

## Decisiones

- **D-1** (al escribirla, delicada) Does what trun does not know stop waiting for its project? → Yes, by default (R-1).
  - Por qué: it is what was asked for, and nearly all of the wait. A script that shares something is the exception, and it can be declared.
  - Otras opciones: B) only between different worktrees: 52 h of the 65; C) each project declares it.
- **D-2** (al escribirla, delicada) And Django and Playwright, do they run at once too? → No: each one still waits for its own kind (R-1).
  - Por qué: two Django with the same PostgreSQL delete each other's test database, and two Playwright on the same port test the code of the other branch and pass. It costs 1 h of the 65.
  - Otras opciones: B) free, trusting the repeat alone: a false green is not seen by anyone.
- **D-3** (ronda 1, delicada) What if several heavy jobs fill the memory? → The brake there is stays, and nothing is added (R-4).
  - Por qué: in the simulation the time with much memory in use does not go up; but the brake looks at the memory on letting one in, and not at what it will use.
  - Otras opciones: B) reserve the memory each command used the last times, which is already stored: another spec, if it is seen to be needed.
- **D-4** (la persona) How is it avoided that two tests with the same port clash? → trun learns which port each command opens (R-6, R-7).
  - Por qué: "trun has to be independent of the projects that use it". It holds for any language and tool, and nobody configures anything.
  - Otras opciones: B) change the tests of the project; C) that each project declares it with patterns: both were in the first draft.
- **D-5** (al escribirla) Does a script with `DATABASE_URL` wait for the ones that use the database? → No, only the known tests and the migration tools do (R-1).
  - Por qué: a test framework empties the database it is given; of a script nothing is known, and many carry the variable without using it.
  - Otras opciones: B) yes: the longest ones would still go one at a time.
- **D-6** (al escribirla) Does a build let the tests of its folder run? → No, nor does an installation or any `rm` (R-2).
  - Por qué: `next build` deletes the types that `tsc` reads, and an installation deletes the programs the others are using. It is as now.
  - Otras opciones: B) only one build with another.
- **D-7** (idea) Read the `Makefile` or the script to know what is inside? → Out.
  - Por qué: they carry variables and conditions, and trun would get it wrong without saying so. They no longer wait, which was the problem; to leave, the project declares `outputs`.
  - Otras opciones: B) `make -n`, which runs part of the file.
- **D-8** (al escribirla) Which checks go in the list, if only `ruff` was in the history? → The usual public ones of Python and the web, in one table (R-9).
  - Por qué: it was asked that trun knows these commands, and each one is a line in a table.
  - Otras opciones: B) only `ruff`.
- **D-9** (la persona) Does trun know the quality gate or the scripts of a project by name? → No (R-1).
  - Por qué: they belong to whoever uses trun. As unknown commands they no longer wait, and they stay where they are launched.
  - Otras opciones: B) a list of names of gates, which was in the first draft.
- **D-10** (idea) Stop repeating alone what fails without a sign of a clash? → Out: it stays as it is (R-4).
  - Por qué: of the 149 that had to be repeated in three days, 38 could be checked and none had clashed; but with more jobs at once it is precisely now when it may be of use. It is looked at again with the data of CA-14.
  - Otras opciones: B) remove it now; C) wait only for the ones it overlapped with.
- **D-11** (ronda 1) May a check fail because of a script of its folder? → Yes, and then it is repeated alone (R-5).
  - Por qué: a check takes seconds, and a false red makes an agent fix what is not broken.
  - Otras opciones: B) that checks go on waiting for the scripts of their folder, which gives back part of the wait; C) only say it.
- **D-12** (ronda 1) Do two installations of different worktrees run at once? → No (R-1).
  - Por qué: several worktrees may link to the same environment, and two at once break it. In the simulation it costs nothing.
  - Otras opciones: B) only if the environment is a link.
- **D-13** (ronda 1) Do the tests on a device and the migrations also wait for their own kind? → Yes (R-1).
  - Por qué: the second installation on an emulator replaces the first, and two migrations on one database step on each other.
  - Otras opciones: B) only `manage.py test`; C) declare it in each project.
- **D-14** (ronda 3) If a script clashes with a test or with another script, are those two kept apart, as two tests are? → No (R-4).
  - Por qué: the pair would be of all the scripts of that program, and the queue would come back for a day or a month. A port is learnt, and the test is repeated alone.
  - Otras opciones: B) keep apart only that command; C) keep the pair apart, as now.
- **D-15** (al escribirla) Does the hook start to ask for trun with `python -m unittest`? → Yes, as with any test (R-10).
  - Por qué: without it they run outside the queue and take cores that trun believes free.
  - Otras opciones: B) know it and not block it.

- **D-16** (ronda 2, delicada) Does `django = []`, already written in some project, also let its migrations overlap? → No (R-3).
  - Por qué: whoever wrote it was thinking of tests with SQLite, and two migrations on one database step on each other.
  - Otras opciones: B) a new key for the migrations; C) that it holds for both, which was in the draft.
- **D-17** (ronda 2, delicada) And the first time trun sees a command, when it does not yet know its port? → It does not wait.
  - Por qué: waiting just in case is what is being removed. If they clash, the output says it, and from then on they wait (R-8). In the data the command was already known 100 times out of 173.
  - Otras opciones: B) the first time, alone among what trun does not know: the queue comes back for each new command.
- **D-18** (ronda 2) And if waiting for a port is not needed? → The project declares it in `[uses]`, and a command that changes port is learnt on its own (R-6, R-7).
  - Por qué: `PORT=3001 …` and `PORT=3002 …` are two different ports, and nobody has to say so.
  - Otras opciones: B) count the variables as part of the command: it would be known 57 times out of 173, and not 100.
- **D-19** (ronda 2, delicada) What if ruff has `fix = true` in its configuration? → trun reads it, and it stays where it is launched (R-9).
  - Por qué: on another machine it would fix the copy, say that all is well and lose the changes.
  - Otras opciones: B) `ruff check` only leaves with `--no-fix`.
- **D-20** (ronda 2) Is a test that failed next to a script of its folder repeated? → Yes, as a check; and a check does not stop its project (R-5).
  - Por qué: until now the script had the folder for itself, so it could not happen.
  - Otras opciones: B) only the checks; C) accept the false red.
- **D-21** (al escribirla) Do `make test` and `make build` of one folder run at once, although they may write the same? → Yes (R-2).
  - Por qué: trun does not know it, and keeping all the scripts of a folder apart is half of the wait of today.
  - Otras opciones: B) one script at a time in each folder.
- **D-22** (al escribirla) Do ports count between different projects, and is what one machine learns told to the others? → Yes, and no (R-6, R-7).
  - Por qué: a port belongs to the machine, not to the project; and each one learns after one run.
  - Otras opciones: B) only inside the project; C) share them, for one first time less.

- **D-23** (ronda 3) May an installation break the jobs of another worktree that links to the same environment? → No: they wait for each other (R-2).
  - Por qué: until now they waited because everything did. It only costs when there is a link.
  - Otras opciones: B) that it waits for its whole project; C) accept it.
- **D-24** (ronda 3) Does `stylelint` leave for another machine? → No (R-9).
  - Por qué: its configuration may be a program, so trun cannot know if it asks to fix, and what it fixed there would be lost.
  - Otras opciones: B) read it only when it is JSON or YAML; C) take it out of the table.
- **D-25** (ronda 3, delicada) Is the person told in the panel, on updating, that more jobs overlap? → No, only in the notes of the version.
  - Por qué: it is what was asked for. To go back, `concurrency = "repo"` puts a project one by one, as now, and `script = ["common"]` brings back the rule of before for its scripts.
  - Otras opciones: B) the notice of 0006 (R-16), with a button.
- **D-26** (ronda 3) Do two of different rows of R-1 run at once, such as a Playwright and a migration? → Yes.
  - Por qué: nearly always each one uses something else, and whoever has a Playwright against a real database can declare it.
  - Otras opciones: B) that `browser` also waits for `database`.
- **D-27** (al programar) Is the history of the simulator taken again? → No: the one there is stays, with the new names worked out from what each of its jobs already said.
  - Por qué: `trun.db` no longer has those days. With one of 29 to 31/12 the new rule does better still, but CA-20 of 0006 and CA-9 of 0011 were measured with this one, and are not loosened. Where both ways could be compared, the wait differs by 3.5 %.
  - Otras opciones: B) the new one, and measure those two again; C) both, which doubles the file.
- **D-28** (al programar) Are two `flutter test` of different packages of one worktree kept apart? → No: what they write is compared with its folder (R-2).
  - Por qué: each one makes the `build/unit_test_assets` of its own package.
  - Otras opciones: B) compare only the name, which would make a monorepo wait for nothing.
- **D-29** (al programar) What does it say when one of the two needs the folder whole? → "one of the two needs the whole folder".
  - Por qué: "writes in their folder" is now also true of two that run at once.
  - Otras opciones: B) leave it as it was.
- **D-30** (al programar) Does looking at the ports have a limit? → Yes: `lsof` is stopped after 5 s, and nothing is learnt that time (R-6).
  - Por qué: with a network disk that does not answer it hangs, and trun cannot stop anyone for that.
  - Otras opciones: B) none, as on Linux, where only `/proc` is read.
- **D-31** (al programar) Does a port that the system gives at random say that the command changes port? → No: only another one under 32768 (R-8).
  - Por qué: a browser test opens its own, always the same, and one at random for the driver. Seen once without its own, trun stopped knowing it, and two of them passed against one server.
  - Otras opciones: B) any port, which was in the rule.
- **D-32** (al programar) Is a short run enough to forget a port? → No: it takes two looks, some 6 s (R-8).
  - Por qué: the first look comes early, and the command may open it later. What is short makes the others wait little.
  - Otras opciones: B) look every second, which on macOS is an `lsof` each time.
- **D-33** (al programar) What does it say when a script fails next to others? → That the failure is read first, and how to check it if it can run twice.
  - Por qué: now nearly everything overlaps, and whoever reads "to check it" would launch a migration again.
  - Otras opciones: B) say nothing if there is no sign, which hides that it was not alone.
- **D-34** (idea) "Try again" on a project that is ready, to forget its ports from the panel → Out.
  - Por qué: today the button is only there if something is marked. Meanwhile there is `[uses]`, and a port is forgotten after two runs without it.
  - Otras opciones: B) show the ports of each project in Machines, with the button.
- **D-35** (al programar) A run opens another port while its neighbour has the one of the command: does the command change port? → That run says nothing: they wait for each other until each one is seen on its own (R-8, CA-7).
  - Por qué: the second may have used the server of the first and taken the next free port for the rest, as Vite does. Believing that it changes left both without protection for good.
  - Otras opciones: B) believe that it changes, which was in the rule and saves two waits to `PORT=…`.
- **D-36** (al programar) What does it say after a clash if the project declares `[uses]`, or if trun does not know one of the two? → That it does not keep them apart, and that it is said in `[uses]`.
  - Por qué: "from now on they do not run at once" was not true there, and the agent took it as solved.
  - Otras opciones: B) say nothing.

## Solución

- **What a command shares.** `core/profile/known.go` has it all in one place: `what` says of each part of a command its
  kind, what it shares in its project, what it writes and whether it needs its folder whole, and the table `checkers`
  is that of R-9. `Uses` adds the parts up. `Environs` finds where the dependencies of a folder really are, and
  `Command` is what identifies a command for its ports.
- **Who waits for whom.** `clash` (`core/plan/share.go`), in this order: ports and environments, whatever the
  project; what they use of the project; and the folder.
- **Ports.** `core/proc` says which ones some processes listen on. `core/daemon/ports.go` looks at the jobs that run
  here, keeps who overlapped with whom and learns when the client says how the run ended (`Ran`), which for a job of
  another machine arrives by the channel. What it learns is in `~/.trun/projects.json`, and "Try again" forgets it.
- **Repeating alone.** A check that failed next to something unknown of its folder goes back to the queue needing its
  folder, and not alone in its project (`core/client/alone.go`).
- **What is seen.** `--dry-run` gains `folder`, `ports` and `unknown`; the panel says the reason next to who it waits
  for.

## Resultado

Written, reviewed, tried and installed on both systems on 2026-12-31. To close it, two days of use are missing (CA-14). The
harness does not recognise the tests in Go either (told in 0002). In `docs/results/0016-wait-only-for-cores.md`, the
figures.

## Registro del ciclo

| Fecha | Fase | Resultado |
|---|---|---|
| 2026-12-31 | análisis | 83 % of the wait is the lock of the project or of the folder. Measured with 4,859 jobs of both machines and the planner of 0.3.1 |
| 2026-12-31 | especificación | First draft: 12 rules and 13 criteria |
| 2026-12-31 | ronda 1 | 2 serious, 8 important and 5 minor. Accepted 13. Discarded 2: patterns in `[uses]`, which are no longer needed, and naming the gates |
| 2026-12-31 | especificación | The person asks that trun depends on no project: out go the changes in one of them, its configuration, the patterns and the gates by name; in come the ports (R-6 to R-8) |
| 2026-12-31 | ronda 2 | 2 serious, 5 important and 3 minor, almost all of the ports. Accepted all 10; in the fifth, with the exit through `[uses]` instead of counting the variables |
| 2026-12-31 | ronda 3 | 0 serious, 4 important and 2 minor. Accepted all 6; in the fourth, no pair is kept apart instead of one per command |
| 2026-12-31 | aprobación | "it is time that trun knows those commands, support all of that… and all the improvements you tell me", and later "trun has to be independent of the projects that use it". The report was shown before the code |
| 2026-12-31 | desarrollo | D-27 to D-30. In the simulator the wait goes down 51 % (`docs/results/0016-wait-only-for-cores.md`) |
| 2026-12-31 | puerta | `harness gate feature` green, with `TMPDIR` on the disk because `/tmp` was full. After the first review it was red because of the time: the whole output of a job was read at its end, and one of 199 MB took 39 s instead of 10. Now the lines that cannot speak of a port are dropped first, and it takes 10 again |
| 2026-12-31 | revisión | Round 1, with 4 reviewers. In the ports: one that failed the first time, and one at random, made trun learn wrong. In the texts: they told an agent to do without `--local` for a test that reads the git history. Corrected, with D-31 to D-33 |
| 2026-12-31 | revisión | Round 2, with 3 reviewers: nothing serious. In the ports: a command that had changed forgot the new one if it was not seen once. In the texts: the example of `[uses]` made all the scripts wait again. Corrected, with D-35 and D-36 |
| 2026-12-31 | pruebas | CA-15 passes: 731 jobs in 30 minutes with no failure, 74 % of CPU on average and 5 s at most above 90 % |
| 2026-12-31 | revisión | Round 3 and last, with 2 reviewers: nothing serious. A run that took the next port because of its neighbour still made its command lose its own, and trun promised to keep apart two that `[uses]` lets run at once if the other one declared it. Corrected, with their sequences as tests |
| 2026-12-31 | puerta | `harness gate feature` green. The one before was red in two tests: with the disk busy, trund took 5 s to start and the client waits 3 (RF-11) |
| 2026-12-31 | pruebas | CA-7 passes on a real Mac too, with nothing installed there |
