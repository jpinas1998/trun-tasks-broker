# Map of cases: what goes to another machine and what travels

To see at a glance what trun does with each kind of command, and to note down what it cannot solve yet. The rules are in
`docs/specs/0003-jobs-on-other-machines.md`; if something does not match, they win. Table 1 is checked by
`go test -count=1 ./core/profile -run TestMapOfCases`: if trun changes its answer, the test fails.

## 1. By kind of command

"Wherever there is room" is any machine; "here" is the machine where it is launched, with the reason. The output and the
exit code always come back; then it says which files come back too, and what the command shares: on one machine, two jobs of a
project that share a name go one after the other, and so do two of one folder that write the same thing in it, or one that
needs it whole and any other. "Itself" is the same command again. The rest wait only for cores
(`docs/specs/0016-wait-only-for-cores.md`).

| Command | Kind | Where it runs | Files that come back | What it shares |
|---|---|---|---|---|
| `npx vitest run` | test | wherever there is room | none | nothing |
| `npm test` | test | wherever there is room | none | nothing |
| `npx jest` | test | wherever there is room | none | nothing |
| `pytest -n auto` | test | wherever there is room | none | nothing |
| `flutter test` | test | wherever there is room | none | `build/unit_test_assets` in its folder |
| `venv/bin/python manage.py test` | test | wherever there is room | none | `database` |
| `npx playwright test` | test | wherever there is room | none | `browser` |
| `npx vitest run --coverage` | test | wherever there is room | `coverage/` | `coverage/` in its folder |
| `pytest --junitxml=report.xml` | test | wherever there is room | `report.xml` | `report.xml` in its folder |
| `npx vitest run -u` | test | here: it rewrites files of the project | none | nothing |
| `npx vitest run --changed` | test | here: it looks at the git history | none | nothing |
| `npx vitest run --config /tmp/other.mjs` | test | here: it names a path outside the project | none | nothing |
| `npx vitest watch` | interactive | here: it stays waiting for changes | none | – |
| `npm run dev` | interactive | here: it is a development server | none | – |
| `npx next build` | build | wherever there is room | `.next` | its whole folder |
| `npx vite build` | build | wherever there is room | `dist` | its whole folder |
| `npx tsc --noEmit` | build | wherever there is room | none | nothing |
| `npx vue-tsc --noEmit` | build | wherever there is room | none | nothing |
| `npx tsc` | build | here: trun does not know which files it leaves | none | what tsc leaves in its folder |
| `flutter build web` | build | here: trun does not know which files it leaves | none | its whole folder |
| `fvm flutter test` | test | wherever there is room | none | `build/unit_test_assets` in its folder |
| `fvm flutter build apk` | build | here: trun does not know which files it leaves | none | its whole folder |
| `fvm spawn 3.47.9 test` | script | here: trun does not know which files it leaves | none | itself in its folder |
| `node node_modules/vitest/vitest.mjs run` | test | wherever there is room | none | nothing |
| `npx eslint src` | script | wherever there is room | none | nothing |
| `fvm flutter analyze` | script | wherever there is room | none | nothing |
| `npx eslint --cache src` | script | here: trun does not know which files it leaves | none | `.eslintcache` in its folder |
| `npx eslint --fix src` | script | here: it rewrites files of the project | none | its whole folder |
| `python -m unittest` | test | wherever there is room | none | nothing |
| `npx vue-cli-service test:unit` | test | wherever there is room | none | nothing |
| `npx vue-cli-service build --dest out` | build | wherever there is room | `out` | its whole folder |
| `npm ci` | script | here: trun does not know which files it leaves | none | `dependencies`, its whole folder |
| `alembic upgrade head` | script | here: trun does not know which files it leaves | none | `database`, itself in its folder |
| `ruff check .` | script | wherever there is room | none | nothing |
| `ruff check --fix .` | script | here: it rewrites files of the project | none | its whole folder |
| `ruff format --check .` | script | wherever there is room | none | nothing |
| `black .` | script | here: it rewrites files of the project | none | its whole folder |
| `mypy src` | script | wherever there is room | none | nothing |
| `mypy --junit-xml=types.xml src` | script | here: trun does not know which files it leaves | none | `types.xml` in its folder |
| `npx prettier --check src` | script | wherever there is room | none | nothing |
| `npx stylelint src` | script | here: its configuration may ask stylelint to rewrite | none | nothing |
| `go test ./...` | test | wherever there is room | none | nothing |
| `go test -coverprofile=cover.out ./...` | test | wherever there is room | `cover.out` | `cover.out` in its folder |
| `go vet ./...` | script | wherever there is room | none | nothing |
| `go test -c ./api` | test | here: trun does not know which files it leaves | none | itself in its folder |
| `go test -bench=. ./api` | test | here: it measures how long this machine takes | none | itself in its folder |
| `go test ./api -update` | test | here: it rewrites files of the project | none | nothing |
| `go build ./...` | script | here: trun does not know which files it leaves | none | itself in its folder |
| `make test` | script | here: trun does not know which files it leaves | none | itself in its folder |
| `node scripts/task.mjs` | script | here: trun does not know which files it leaves | none | itself in its folder |
| `bash scripts/gate.sh` | script | here: trun does not know which files it leaves | none | itself in its folder |
| `bash /tmp/loose.sh` | script | here: it names a path outside the project | none | itself in its folder |

- A script run with `npm run`, `pnpm` or `yarn` counts as the commands it has inside: a single one that trun does not
  know is enough for it to stay. In a monorepo, `npm test -w web`, `pnpm --filter web test` or `yarn workspace web test`
  count as the script of that package; for several at once (`pnpm -r test`, `turbo run test`) trun does not see which.
- "Trun does not know which files it leaves" is fixed by declaring it in the project's `.trun.toml`:
  `outputs = ["dist"]`, or `outputs = []` if it leaves nothing.
- A test with a variable of a database (`DATABASE_URL`, or one with `POSTGRES`, `MYSQL` or `MONGO` in its name) shares
  `database`. `[uses]` in `.trun.toml` says otherwise: `django = []`, or `make = ["database"]`; with `script = ["common"]`,
  the scripts of the project wait for whatever the others share.
- trun learns which TCP ports each command opens, and two that open the same one on a machine wait for each other,
  whatever their projects. The first time it does not know it yet (0016, R-6 to R-8).
- What installs dependencies also waits for the jobs of another worktree whose `node_modules`, `venv` or `.venv` is a
  link to the same one, and they for it (0016, R-2).
- Through `fvm`, "wherever there is room" is a machine with `fvm` and the version of Flutter that the `.fvmrc` of the
  project pins. Without that file, with a channel in it such as `stable`, or if git ignores it, the job stays. trun does
  not install versions: `fvm install 3.47.9` on that machine (`docs/specs/0008-known-commands.md`).
- `go test` and `go vet` stay if their module needs a folder out of the project or a `go.work` that git ignores, or if this
  machine has a `GOFLAGS` or a `GOWORK` of its own; and with files, or tests, for a single system or processor, they only go
  to machines with that one (`docs/specs/0014-go-tests.md`).
- `flutter test` asks for 4 cores. With `-d` or `integration_test` it stays where it is launched, unless `--host` says
  otherwise, and shares `device`.
- A check with an option that writes counts as a script. They are ESLint, `flutter analyze`, `dart analyze`, `go vet`,
  `ruff`, `black`, `isort`, `flake8`, `pylint`, `mypy`, `pyright`, `prettier`, `stylelint` and `vue-cli-service lint`: which
  options, in 0016, R-9.
- Inside a `sh -c` or an npm script, `> /tmp/x` keeps any job here, also with `--host`, which then says so and does not
  start; `> report.txt` keeps it too, unless it is among the `outputs` the project declares, or they
  are `[]`: then it leaves. With `> $DIR/x`, which trun does not know, it stays too (0008, R-8).
- A test of Flutter or a `go test -bench` that measures times does not run alone in its project: `trun --alone …`.
- What a job takes from the cores of a machine is what its last runs used, not what it is granted: `trun --dry-run` says
  how much and where that comes from. With fewer than 2 measured runs of that command, and fewer than
  5 of its runner in the project, it takes all it is granted. To go back to that for
  all of them: `trun config set admission.reserve asked`, on each machine (`docs/specs/0009-reserve-what-is-used.md`).
- A pytest with `-n`, a Vitest or a Jest that takes more than a minute and uses up its 2 cores gets 4 the next time, and
  then 8, if they are free: `trun --dry-run` says how many and why. Not if its profile or its task says `cores`. `-n 4`
  or `--cores 2` are the most it gets, and `trun config set admission.test_cores_max 2` turns it off on that machine. If
  it only fails with more, trun says how to check it (`docs/specs/0011-more-cores-for-long-suites.md`).
- A pytest with `-n` that has more than a minute left is also run by a second machine with room that nobody wants: each
  file goes to the first that asks, what fails there is run again next to the rest, and the line `[trun] ■` gives the
  total, because pytest only counts its part. It runs whole with coverage, reports or an option or plugin that trun
  does not know, if a conftest sums the tests up or notes each result, if it shares something with its project or
  declares `outputs`, if it was sent to a machine where that command has never passed, if a script launches it, and
  with `--whole`, `--local`, `--host`, `--cores` or `--alone`. `share = false` in `[profile.test]` turns it off in a
  project; `share = true` says that it does not matter that the hooks of its conftest see only a part of the tests, and
  trun says when that is all that is missing (`docs/specs/0015-share-a-suite.md`).
- Even if it can leave, a job that usually takes less than 20 s stays where it is launched if there is room (R-4).

## 2. What travels with the job

| What | Does it travel? | What to do if it is needed | Rule |
|---|---|---|---|
| Uncommitted code and new files | yes, as they are on disk | nothing | R-10 |
| Git history | no; trun detects the options that look at it, not a test or a script that does so inside, and a test leaves | `--local --reason "reads the git history"` and do not declare `outputs` | R-8, R-11 |
| What git ignores | no | `include` in `[copy]` | R-13 |
| A `.env` that git ignores | no; with a build, the job stays; with a test, it leaves (unless the `--env-file` of `node` or `uv run` names it: 0008, R-5), and `trun recipe` says which of its names the tests ask for | `values` in `[copy]`, with a value only for tests; or `include`, which takes the whole file | R-9, R-13, 0007 R-7 |
| Variables of the terminal | only language, time zone, colour and the ones written in the command | `variables` in `[copy]`: in `.trun.toml`, or in `~/.trun/config.toml` for every project | R-13 |
| Dependencies (`node_modules`, `.venv` or `venv`) | no: they are installed there beforehand, with the lockfiles or the requirements files that match what is installed here, and the same version of Python (`docs/specs/0007-ready-environments.md`) | `trun recipe` says what is used; `steps` or `install` in `[dependencies]` changes it | 0007 R-1 to R-5 |
| Dependencies that another copy of the project already installed there | no: they are cloned, on a Mac, without installing; each copy has its own (`docs/specs/0012-shared-dependencies.md`) | `share` in `[dependencies]`: `true` if the project runs scripts of its own on installing that read no code of the branch, `false` never to share | 0012 R-1 to R-10 |
| Variables an installation needs, such as the token of a private registry | no, not even those of `variables` in `[copy]` | `variables` in `[dependencies]` | 0012 R-2 |
| A package installed here by hand | no: no file of the project asks for it | the line that `trun recipe` gives, in the requirements file | 0007 R-4 |
| Caches in `node_modules/.cache` | no | the command should not depend on them | R-12 |
| Programs (node, flutter, docker…) | no: it goes to a machine that has them | install them there | R-3, R-21 |
| Data on standard input | no: the job stays | `< /dev/null` if the command does not read it | R-8 |
| Submodules or another repository inside | no: the job stays | nothing | R-8 |
| Database and servers on `localhost` | no, and trun does not detect it | if a variable says so, put it in `stay_here` in `~/.trun/config.toml` (in voltia, `TEST_USE_POSTGRES`); if not, `--local --reason "…"` | R-8, RF-08 |
| Playwright browsers | no, and trun does not detect it: if they are missing, it fails there, is repeated here and that command stops going | install them there | R-20 |

## 3. If it goes wrong there

| What happens | What trun does | Rule |
|---|---|---|
| A machine has never tried what the project needs | it is prepared in the background, and meanwhile the job goes to a machine that is ready | 0007 R-8, R-9 |
| A program is missing, the dependencies do not install or no test loads there | that machine gets no more jobs of that runner; `trun recipe` says the cause and how to fix it, and `trun recipe prepare` tries it now | R-21, 0007 R-13 to R-16 |
| Its Python cannot make environments, as in an Ubuntu without `python3-venv` | uv makes them, if it is there; if not, `trun recipe` says what to install | 0007 R-5, D-29 |
| Some test file does not load there and does here | it is repeated here and only that command stops going; with two different commands in a row, the runner | 0007 R-17 |
| A test, a build or a check fails there for the first time | it is repeated here and what comes out here counts | R-20 |
| A test or a check fails there and passes here | that machine stops taking that command, for 24 hours at most | R-20, 0007 R-18 |
| A long test that got extra cores there goes worse than here, with fewer | if it has never passed with that many, that machine is not marked: for 30 days that test gets there, at most, the ones it had here, so the next time both have the same | 0011 R-8 |
| A build fails there and passes here | that machine stops taking that runner of the project, for 24 hours at most | R-20 |
| The connection is cut off | a test, a build or a check is launched again once; a script ends with 76 and is not repeated | R-24, R-25 |

## 4. Noted down: not solved yet

Measured on 26/12/2026 over 1,114 jobs launched on the Ubuntu machine. The hours are reserved cores by time, used or not.

| Case | Jobs | Hours | What happens today | What is missing |
|---|---|---|---|---|
| Whole script from outside the project | 183 | 31.9 | it stays, with whatever it has inside | that agents put `trun` before each command inside (global instructions since 26/12) |
| Quality gate (`harness gate feature`) | 20 | 11.8 | it stays, and it must: tried on the Mac, `ratchets` and `duplication-diff` come out green without comparing with `main`. Launched from another script, the hook does not see it and it runs without a turn | that the harness launches each heavy step with trun, instead of the whole gate |
| Playwright of multitienda | 90 | 3.8 | it is launched with `--local`: on the Mac 21 pages out of 1,102 fail, 10 because of the macOS keyboard. The voltia one already leaves | study the other 11 and move the ones that depend on the machine to another command |
| Job launched from a script read on standard input | 19 | 1.2 | it stays: it looks as if it receives data | decide whether trun can tell them apart; today, `< /dev/null` |
| Newly created folder, without dependencies | 1 | 0 | it waits for a machine that has them ready and runs there; with no other machine, it fails here (0007 R-9, D-12) | decide whether trun prepares this machine too |

## 5. How to add a case

1. `trun --dry-run <command>` says where it would go and why. The reason of those already launched is in the panel's
   history.
2. If it is not in table 1, it is noted down in table 4 with its weight: that way what frees up the most is decided first.
3. Once solved, first the rule (0003 and `docs/SPEC.md`), then the code, and the row moves to table 1.
