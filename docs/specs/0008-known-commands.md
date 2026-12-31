# 0008 · Recognise the commands that today count as unknown scripts

**Estado:** en desarrollo
**Asked by:** Joaquín, in the conversation · **Date:** 2026-12-29 · **Branch:** `feat/more-capacity`

It is the first of the ones that come out of measuring what holds the machines back. The next one, reserving the cores
a job really uses, leans on this one: it learns by runner.

## Análisis

What was asked, in their words: "I want all the possible optimisations, to have the most computing capacity"; and, on
being shown the list with "recognise `fvm flutter` and `node …/tsc`" in second place: "go ahead, start with all of them".

**How it works today.** `unwrap` (`core/profile/profile.go`) looks for the real runner behind `env`, `npx`, `uv run`
and the like (RF-29). It does not know `fvm`, the program that launches the version of Flutter a project pins, nor
`node` launching a program of `node_modules`. What it does not know is a script: 4 cores, its workers untouched, it
stays where it is launched and uses `common`, so it goes one at a time in its project (0006, R-2).

**What the data says** (3,890 jobs of the Ubuntu, from 25 to 29/12/2026):

- 799 jobs go through `fvm`, none recognised: 694 `flutter test`, 86 `flutter analyze` and 18 `flutter build`. They ran
  for 12.5 h.
- On the 29th, with 0006 installed, from 08:45 to 17:00, all the jobs together waited 12.1 h. In 4.4 h of them, one `fvm`
  waited for another one, 0.7 h of those in the same folder; in 1.2 h, a pytest or a script of that project waited for an
  `fvm`.
- `flutter test` without `--concurrency` opened 8 testers inside a limit of 4 cores.
- Since 0006, 71 `flutter analyze` waited 0.4 h and 3 ESLint 0.06 h. They read the code and write nothing, and they count
  as `common`.
- `node node_modules/typescript/bin/tsc` and the like are only 8 jobs.
- The hook only stops what trun recognises (RF-58): an agent that writes `fvm flutter test` without trun runs it with no
  turn and no limit.

**What is gained.** The jobs of the 29th, run again with the real planner. With "One per worktree", which is what is set
today, from 9.4 h of wait to 5.1; with "All that do not clash", from 8.5 to 4.2. With one per project, as that day was,
it gives 11.8 h, and 12.5 were waited in reality. The repeats that these rules may bring are not counted.
Besides, Flutter jobs can leave for the Mac, if it has `fvm` with that version: it is still to be checked. It is not that
a job on its own ends sooner: `fvm flutter test` keeps the 4 cores it has today.

## Alcance

**In:** `fvm`, the programs of `node_modules` launched with `node`, and the checks that only read the code (ESLint,
`flutter analyze` and `dart analyze`): what they use, their workers, their cores and whether they leave.

**Out:** the cores a job really uses, which is the next spec; `python -m unittest` and other people's scripts, which can
use anything; `fvm spawn` and `fvm flavor` (D-5); reading the summary of `flutter test`, which is RF-68; and compiling the
tests of Flutter together, which belongs to each project.

## Reglas

- **R-1** `fvm flutter …`, `fvm dart …` and `fvm exec <command>`, also with a `sh -c` inside, count as the command they
  launch: its profile, its workers, what it uses, whether it leaves and the hook. The command that is run is still the one
  that was written, with `fvm`. `fvm` followed by anything else stays as today. A test of Flutter with `-d` or `integration_test`
  stays where it is launched unless `--host` says otherwise, with `fvm` or without it: the device is of that machine.
- **R-2** `flutter test` asks for 4 cores, with `fvm` or without it, unless the person or the project says otherwise.
  Its workers are the cores it gets, as today (RF-26): a smaller number written by hand is respected. It writes
  `build/unit_test_assets` in its folder (0016, R-2): two of the same folder go one after the other, and two of
  different worktrees, at once.
- **R-3** A command that goes through `fvm` asks for `fvm` and for the version of Flutter the project pins, and never for
  the `flutter` or `dart` of the PATH. Where it is launched, only `fvm` is looked at. The version is the one in the
  closest `.fvmrc`, from the folder where `fvm` starts upwards, without leaving the project; if git ignores that file, it
  does not count. Each machine announces
  the versions `fvm` has installed whole, as it does with those of Python (0007, R-5). If there is no such file, or its
  version is not a plain number such as 3.47.9, the command stays where it is launched and says why; with `--host`, it
  does not start and says why. The same if what goes through `fvm` is the `install` or a step that the project declares for it. trun never installs a version of Flutter: it says `fvm install 3.47.9`.
- **R-4** On another machine, the dependencies of a project whose command goes through `fvm` are installed and checked
  through `fvm` too: `fvm flutter pub get` and `fvm flutter --version` (0007, R-3 and R-13). The version is part of the
  recipe, as that of Python is: if it changes, they are installed again. Before calling `fvm` there, also with `--host`,
  it is checked that the version of the copy is installed; if not, `fvm` is not called, because it would download it on its own.
- **R-5** `node`, with its own options or without them, followed by a program inside a `node_modules` counts as that
  program if it is one of those of the table in "Diseño". Any other file stays as today. With `--watch`
  among the options of `node`, it is still interactive, and with an `--env-file` that git
  ignores, it stays where it is launched, as with that of `uv run`; with `--env-file-if-exists`, if the file is there. With `--inspect…`, `--watch…`, `--prof`, `--cpu-prof`, `--heap-prof` or
  `--heapsnapshot…` it stays as today: `node` waits for a debugger of this machine, or leaves a file. An npm script with
  a single part that trun knows as a test, a build or a check asks for the cores that part would; any other, as today.
- **R-6** `eslint`, `flutter analyze` and `dart analyze` count as `tsc --noEmit` does in what they use, in what they
  write, in whether they leave and in what is repeated: they use nothing in common, do not write in their folder, leave
  also with a silent pipe as input, are repeated if they fail the first time on another machine or the connection is
  cut off, and never because of an overlap (0006, R-7), except with something unknown in their folder (0016, R-5). If
  one fails there and passes here, only that command stops going, as with a test (0007, R-18). They stop counting so
  with an option that writes: `--fix` and the ones that start like that, `--cache`, `--output-file`, `-o`, `--write`,
  `--init`, `--inspect-config`, `--suppress-all`, `--suppress-rule` or `--prune-suppressions`. With any option, they
  ask for 2 cores. What a check leaves on another machine does not come back, and it is no reason to repeat it or to
  stop sending it. They are still scripts for the hook, which lets them through without trun, as today. 0016 (R-9)
  adds `ruff`, `mypy`, `prettier` and others.
- **R-7** What the project declares in `.trun.toml` or in `config.toml` still rules over all of this: its `[uses]`, and
  its profiles, whose cores are the ones asked for by any command they recognise by a pattern, or whose profile has its
  own. A task that names a profile has the cores of that profile, unless it is the one of what it runs.
- **R-8** Inside a `sh -c` or an npm script, a file that a redirection names counts as one the command names: out of the
  project, the job stays (0003, R-8); inside, whatever writes it stays too, a test as well, because trun does not bring it
  back (0003, R-9), unless it is among the `outputs` that the project declares, or they are `[]`: nothing it leaves matters. The ones of `/dev` do not count, except `/dev/shm`. A name
  with a variable, except `$HOME`, is not known: it is taken as one of the project, and the job stays.

## Criterios de aceptación

- **CA-1** Given two `fvm flutter test` of two worktrees of the same project and 8 free cores, on a machine with `fvm` and
  without `flutter` on its PATH, then both run there at once, each with 4 cores and `--concurrency=4`, and the command
  starts with `fvm flutter test`. With `--concurrency=1` written by hand, it stays at 1. If both are of the same folder,
  they go one after the other.
- **CA-2** Given an agent that launches `fvm flutter test` or `fvm exec dart test` without trun, then the hook asks for
  `trun`, with the same command after it. With `fvm flutter run`, `fvm flutter --version`, `fvm install` or
  `fvm flutter analyze`, it says nothing.
- **CA-3** Given `fvm flutter test integration_test`, `fvm flutter build apk` and `fvm spawn 3.47.9 test`, then the
  first one uses the device of its project and stays where it is launched, and the other two share nothing with their
  project; the build needs its whole folder (0016, R-1 and R-2).
- **CA-4** Given a project that pins 3.47.9, then its `fvm flutter test`, and `fvm exec sh -c "cd app && flutter test"`,
  go to another machine that has `fvm` with that version, and there the dependencies are installed with
  `fvm flutter pub get`, as `trun recipe` says even before the first one. If that machine only has another version, or no `fvm`, they do not go there and
  `trun --dry-run` says what is missing. If the project pins `stable` or nothing, or git ignores its `.fvmrc`, they stay
  and say why, and with `--host` they do not start.
- **CA-5** Given a machine with the environment ready for 3.47.9, when the project moves to 3.48.0 with the same
  `pubspec.lock`, then `fvm flutter test --no-pub` does not run there with what was installed: it is installed again. If
  3.48.0 is not there, not even with `--host` is `fvm` called.
- **CA-6** Given `node node_modules/typescript/bin/tsc --noEmit`, `node --max-old-space-size=8192
  node_modules/.bin/vitest run`, `node -r dotenv/config node_modules/@playwright/test/cli.js test` and `pnpm eslint src`,
  then they count as `tsc --noEmit`, `vitest run`, `playwright test` and `eslint src`, also in their workers.
  `node scripts/task.mjs` stays a script. An `npm run lint` that does `eslint .` asks for 2 cores, and an `npm test` that
  does `node --test`, for 2 as today.
- **CA-7** Given `eslint src` and a script of the same project, or `eslint src` and `vitest run` of the same folder,
  with "All that do not clash", then they run at once. `eslint --fix src` waits only for what runs in its folder
  (0016, R-2), and stays where it is launched; `sh -c "eslint src > report.txt"` also stays, without waiting. Given
  `fvm flutter analyze` launched with a silent pipe as input and this machine full, then it goes to another one that
  can, with 2 cores; and if it fails there and passes here, the `fvm flutter test` of that project still go there.
- **CA-8** Given `[uses] flutter = ["phone"]` in the project, then two `fvm flutter test` of it go one after the other.
- **CA-9** Given the jobs of 29/12/2026, then with these rules the wait goes down at least 40 % with "One per worktree"
  and with "All that do not clash", compared with the same setting without them. Each job is classified by its command, not
  by the runner that was stored, and its folder is the root of its worktree.

## Diseño

- `core/profile`: `unwrap` gains `fvm` and `node`, also as wrappers that say which program it is (`before`), and
  carries `fvm` into a `sh -c`; `what` gains the checks of R-6, next to `tsc --noEmit`; `Leaves` says that they leave
  nothing; `Tools` asks for `fvm` and its version. The cores of `flutter test` and of the checks go with the base rules,
  by runner. Options of `node` with their value apart: `-r`, `--require`, `--import`, `--loader`, `--env-file`,
  `--env-file-if-exists`, `-C` and `--conditions`. What each package calls its program:

  | Program | Package, and its file inside it |
  |---|---|
  | any of the ones below | its name in the `.bin` folder |
  | `tsc`, `vue-tsc` | typescript: bin/tsc, vue-tsc: bin/vue-tsc.js |
  | `vitest`, `jest` | vitest: vitest.mjs, jest: bin/jest.js |
  | `playwright` | @playwright/test: cli.js, playwright: cli.js |
  | `vite`, `next` | vite: bin/vite.js, next: dist/bin/next |
  | `eslint` | eslint: bin/eslint.js |

- `core/system`: `fvm` among the tools, and the versions of `$FVM_CACHE_PATH/versions`, or `~/fvm/versions`, that have
  `bin/cache/dart-sdk` inside. The variable is the one of the person's terminal (RF-49).
- `core/plan`: `flutter3.47.9` is asked for as `python3.12` is; where it is launched, it is not looked at.
- `core/recipe` and `core/remote`: the Dart steps through `fvm`, its version in the recipe and in the note of what
  is installed, and the check before installing. `trun recipe` says `fvm install 3.47.9`, and in a folder with a pinned version it
  supposes `fvm flutter test`.
- Nothing new in the channel or on disk: both machines carry the same version of trun to send each other jobs.

## Plan de pruebas

| CA | Test |
|---|---|
| CA-1 | `core/profile/profile_test.go` and `e2e/through_test.go` |
| CA-2 | `core/hook/hook_test.go` |
| CA-3 | `core/profile/uses_test.go` |
| CA-4 | `core/recipe/recipe_test.go` and `e2e/through_test.go` |
| CA-5 | `core/recipe/recipe_test.go` and `e2e/through_test.go` |
| CA-6 | `core/profile/profile_test.go` |
| CA-7 | `core/profile/uses_test.go`, `e2e/through_test.go` and, for the cut, `e2e/remote_test.go` |
| CA-8 | `core/profile/uses_test.go` |
| CA-9 | manual: those jobs through `core/simulate`, with the figures written in "Resultado" |

The rules that no criterion names are in `core/profile`: R-8 in `leave_test.go` and `core/shell/shell_test.go`, the
devices, the `.fvmrc` and the options of `node` in `through_test.go`.

## Impacto

- `docs/SPEC.md`: RF-18, RF-29, RF-39, RF-46, RF-53, RF-93, RF-94, 6.3, 10.1 and the change table. 0003: R-3, R-8, R-9, R-20, R-24, R-25 and
  D-20. 0006: the table of R-2, R-4, R-7, R-11, R-12 and CA-6. 0007: R-1, R-12, R-13 and R-18. `docs/cases.md`: rows for `fvm`, ESLint
  and the checks, and the row of table 4 about ESLint goes away. `core/simulate/make`, which copies that table. The history of the simulator stays: 0009 takes it again.
- What whoever launches a `fvm flutter test` will notice: the output comes at the end, not live (0006, R-12;
  `trun logs <id> -f` meanwhile); each red on another machine is repeated here until that command has passed there once,
  and here, a red that overlapped with another job of the project, until the pair is proven, because trun cannot read its
  summary yet; and the hook stops it if it goes without trun, and `fvm flutter build` as well.
- A test that measures times no longer runs alone in its project: it is asked for with
  `trun --alone fvm flutter test …`. One in four of the history names a file of `perf`, `bench` or the like.
- What was learned of a command that counted as a script is not used any more: the first time it goes to another machine
  it is checked, as any other (RF-93).
- `flutter test` without `fvm` goes from 2 cores to 4: there are 45 in the stored history. If RNF-25 changes by more than
  5 %, the new figure is stored and written here.

## Preguntas abiertas

- [ ] Does the Mac have `fvm` with 3.47.9? It is looked at when it is open; without it, everything here works, but Flutter
  jobs stay on the Ubuntu.

## Decisiones

- **D-1** (al escribirla) Does `flutter test` stay at the 2 cores of a test? → No, 4 (R-2).
  - Por qué: it is what the ones with `fvm` get today, and going down to 2 would make them slower. Measured: one that names 4 files or more uses 2.6 cores, and the whole suite, 3. The small ones use 0.8: the next spec takes care of that.
  - Otras opciones: B) 2, as the other tests: more jobs at once, each one slower.
- **D-2** (al escribirla) Are the checks that only read the code included? → Yes: ESLint and the ones of Dart (R-6).
  - Por qué: they were not in the list by name, but it is the same fault. It is little wait, 0.5 h on the 29th, and it is cheap to do. They ask for 2 cores because `flutter analyze` uses 1.8 in the median.
  - Otras opciones: B) leave them for later.
- **D-3** (al escribirla) Does trun install the version of Flutter that a machine lacks? → No (R-3 and R-4).
  - Por qué: it is more than 1 GB, and trun does not install tools (SPEC, 10.1). `fvm install` on that machine is enough, and trun notices.
  - Otras opciones: B) let `fvm` download it with the first job, which would make it wait for minutes.
- **D-4** (al escribirla) Does the hook start stopping `eslint` and `flutter analyze`? → No (R-6).
  - Por qué: they last seconds, and today nobody asks for it.
  - Otras opciones: B) stop them too, so that all of them have a limit of cores.
- **D-5** (al escribirla) And `fvm spawn` and `fvm flavor`? → Out: they stay as scripts (R-1).
  - Por qué: there is none in the history, and they run another version than the pinned one. With `--host` they are launched
    there as they are written, and `fvm` may download it: whoever writes the version asks for it.
  - Otras opciones: B) recognise them too.
- **D-6** (ronda 1) Do two `flutter test` of the same folder run at once? → No (R-2).
  - Por qué: Flutter deletes and makes again `build/unit_test_assets`, and one would leave the other without them. It is 0.7 of the 4.4 h.
  - Otras opciones: B) let them, and trust the repeat alone, which stops once the pair is proven.
- **D-7** (ronda 1) Which program does a command with `fvm` ask for? → `fvm` and its version, never `flutter` (R-3).
  - Por qué: the Ubuntu has no `flutter` on its PATH. Asking for it would leave the jobs waiting for the Mac.
  - Otras opciones: B) only for the direct ones, with `fvm exec sh -c` still a script.
- **D-8** (ronda 1) And if the version of the project changes? → Its dependencies are installed again (R-4).
  - Por qué: with the same `pubspec.lock`, the other machine would go on with the previous version, and 3 in 10 tests are launched with `--no-pub`.
  - Otras opciones: B) only add `.fvmrc` to the files that make it install again: `fvm` could still download a version on its own.
- **D-9** (ronda 1) Is the old file of `fvm` read, the one in its `.fvm` folder? → No, only `.fvmrc` (R-3).
  - Por qué: git ignores it, so it does not travel, and there the tests would pass with another version. All the projects looked at have `.fvmrc`.
  - Otras opciones: B) read it if git does not ignore it.
- **D-10** (ronda 1) And the tests that measure times? → They are asked for with `--alone` (Impacto).
  - Por qué: guessing it from the name of the file would be wrong both ways.
  - Otras opciones: B) the ones of `test/perf` and `test/bench` use what is common.
- **D-11** (idea) Read the summary of `flutter test`, to count its tests and know whether two reds are the same. → Out (RF-68).
  - Por qué: it is another piece of work, and nothing here needs it.
  - Otras opciones: B) do it here.

- **D-12** (al escribirla) And a project that pins a channel, such as `stable`? → Its jobs stay where they are launched (R-3).
  - Por qué: the same name can be a different version on each machine. No project looked at does it.
  - Otras opciones: B) compare the real version of that channel.
- **D-13** (al escribirla) And ESLint with `--cache`? → It counts as a script that writes, as today (R-6).
  - Por qué: it leaves a file in the folder. The `npm run lint` of voltia does it, so it gains nothing here.
  - Otras opciones: B) let it through if the cache is inside `node_modules`.
- **D-14** (al programar) Does `[uses] script = […]` reach the checks? → No, as with `tsc`; `eslint = […]` does (R-6 and R-7).
  - Por qué: it speaks of what trun cannot tell apart, and a check is told apart. No project looked at has it.
  - Otras opciones: B) yes: a project that declares it would go on having its checks one at a time.
- **D-15** (al programar) And a file written with `>` inside a `sh -c`? → It counts (R-8).
  - Por qué: until now it was not seen. With the checks leaving, the report would stay on the other machine with exit 0; a `pytest > /tmp/x` already did. The tests that write inside the project were added in the second review: an old `run.log` that git ignores was taken for the new one. There are 8 in the history. The third one found that any `outputs` let them leave, even without that file.
  - Otras opciones: B) only for the checks; C) bring the file back, which with `>>` would lose what was in it.

## Solución

- `core/profile/through.go` holds what is new: the files of `node_modules` that are a program, the version that a
  `.fvmrc` pins, from where `fvm` starts, and which options make a check write. The rest of the package looks at it:
  `unwrap` goes through `fvm` and `node`, a part knows the folder its `fvm` starts from, and `coresOf` asks for the cores
  of what is really going to run.
- A check has a kind of its own inside, `check`, next to test, build and script. Its profile is still `script`: that is
  why the hook lets it through and `config.toml` rules over its cores.
- The machine that receives a job looks at the version of the copy with its own eyes (`noFlutter`, in
  `core/remote/install.go`) before each call to `fvm`: with `--host`, the one that launches sends it there even if
  something is missing.
- `core/shell` says which files the redirections of each command name, and a part carries them (R-8).
- The real `fvm` 4.3.2 leaves nothing in the folder when it launches a version that is already there.

## Resultado

- **CA-9.** The 569 jobs of 29/12/2026 from 08:45, classified by their command with these rules and run again with the real
  planner on the Ubuntu alone:

  | Setting | Wait without this | With this | 95th percentile |
  |---|---|---|---|
  | "One per worktree" | 10.72 h | 5.73 h (−47 %) | 476 → 170 s |
  | "All that do not clash" | 9.89 h | 4.90 h (−50 %) | 476 → 118 s |

  With one job per project, as that day, they were 14.35 h.
- The rest of the criteria have their test, and all of them pass on the Ubuntu, also with the real pip, uv, npm, pytest,
  Django and vitest (`TRUN_REAL=1`).
- Left for when the Mac is open: whether it has `fvm` with 3.47.9, and the gate there.

## Registro del ciclo

| Fecha | Fase | Resultado |
|---|---|---|
| 2026-12-29 | análisis | One in five jobs goes through `fvm` and trun takes it for an unknown script: almost half of the wait of the 29th |
| 2026-12-29 | especificación | 7 rules and 7 criteria |
| 2026-12-29 | ronda 1 | No serious ones, 9 important and 6 minor, all accepted: a job with `fvm` would have asked for `flutter`, which the Ubuntu does not have; the version was not part of the recipe; two tests of one folder delete each other's files; and nothing checked the gain. `ruff check` goes out: 3 uses. 7 rules and 9 criteria are left |
| 2026-12-29 | ronda 2 | No serious ones, 1 important and 6 minor, all accepted: a check that failed on another machine would have kept all the Flutter tests of the project out of it |
| 2026-12-29 | ronda 3 | Neither serious nor important ones, 4 minor, all accepted. The figures were worked out again, with the root of the worktree as the folder: 5.1 h and not 3.8 |
| 2026-12-29 | aprobación | Joaquín: "si", in answer to "Do you give me the OK to program 0008, 0009 and 0011 in trun […], each thing in its branch and without a push? With that OK, splitting jobs between the two machines is left for later", after the three reports |
| 2026-12-29 | desarrollo | 8 rules: `fvm`, the programs of `node_modules`, the checks and what a redirection writes. With the real installers, green |
| 2026-12-29 | puerta | On the Ubuntu, 16 of 16. Three end-to-end tests of earlier specs that depended on how busy the machine was were fixed on the way |
| 2026-12-29 | revisión, vuelta 1 | `reviewer`, `spec-checker` and `docs-sync`: fixed what held. From it come the rule of the cores a profile has of its own and R-8 |
| 2026-12-29 | revisión, vuelta 2 | `reviewer` and `spec-checker`: no serious ones, 2 important and 15 minor. Fixed: a test that writes its output inside the project left without it (R-8, D-15); a name with `=`, one before any command and one of `/dev/shm` were not seen; `-dlinux`, a tag called `integration_test`, an `--env-file-if-exists` that is not there, and the steps of a project through `fvm` (R-3). Left as they are: a pattern of the person without cores asks for the ones of its profile (R-7), and `(cd web; a) > ../x`, which nobody writes |
| 2026-12-29 | revisión, vuelta 3 | With 0009, `reviewer` and `spec-checker`: 1 important, any `outputs` let a test that redirects leave even without its file (R-8), and 3 minor: the suggestion through a link, `--env-file` of `uv run` in the help and what a variable means in R-8. All fixed |
