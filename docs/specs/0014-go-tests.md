# 0014 · Go tests count as tests, and repeating a job alone waits less

**Estado:** en desarrollo
**Asked by:** Joaquín, in the conversation · **Date:** 2026-12-30 · **Branch:** `feat/profile-go-test`

It is what is left of measuring the 30th on both machines: of all that seemed worth doing, what the figures hold up.

## Análisis

**What was asked**, in their words: "analyse how trun has behaved today with all the metrics, to know where the app can be
improved"; "the goal is that all the jobs can leave, as if I were working on a single machine with many resources"; and,
with the measurements done, "do whatever you think is necessary to improve trun".

**How it works today.** `go test` is a script that trun does not know (`docs/cases.md`): it asks for 4 cores, uses
`common`, writes in its folder and never leaves, because trun does not know which files it leaves
(`core/profile/uses.go::what`, `core/client/leave.go::perOutputs`). A job that has to be repeated alone waits up to 5
minutes for its turn (0006, R-8).

**What the data says.**

- In the whole history of the Mac there are 419 jobs of Go: 400 `go test`, 14 `go build` and 5 `go vet`. 406 of them
  asked for 4 cores. The ones of more than 5 s used 0.8 on average, and nine out of ten less than 1.7.
- On the 30th, the 102 jobs of `go` and `make` all ran on the Mac, or were cancelled, and waited 4.5 h to run for 1.2.
  Meanwhile, the Ubuntu has the same version of Go.
- 36 repeats alone ended "unchecked", and 27 of them had used up exactly the 5 minutes: 2.3 h of wait for nothing. Of the
  20 that did run, 19 had waited less than 3 minutes in all, and the other one 20, counting its first run.

- Of the projects of that day, the ones of `pbx` have no file for a single system. This repository has 9 that only macOS
  builds and 7 tests that ask for the system: on Linux they would be left out, and it would come out green.

**What is gained.** With the jobs of the 30th on both machines and the real planner, played six times with every folder
up to an hour later, the wait goes from 23.0 to 21.2 h, 8 % less, and the wait plus the running time from 52.3 to 50.5,
3 % less. With the cores each suite really used, from 54.5 to 52.6. If this repository could leave too it would be 9 %, but
it cannot (R-10). It is only noticed on the days with work in Go: of the 2.5 h that its jobs waited that day on the Mac, 2 were
of this repository, which will stop waiting for itself but will not leave.

**What was measured and is left out**, because it gains nothing there:

| Idea | From 52.3 h, wait and run |
|---|---|
| Two jobs of one folder at once in the same copy (0003, R-12) | 53.1 |
| Choose the machine where the job would end first, with a perfect estimate | 48.6 |
| The same, with the error that the estimates really have | 51.7 |
| Up to 8 cores for a suite nobody has seen (0011, D-11) | between 1 h less and 0.2 h more |

## Alcance

**In:** `go test` as a test and `go vet` as a check: what they use, their cores, whether they leave and the hook. And how
long a job waits to be repeated alone.

**Out:** `go build`, `go run` and `go generate`, which leave files or can do anything; `make`, which each project can
declare (`outputs` and `[uses]`); reading the summary of `go test` (as with Flutter, RF-68); more cores for the long
suites of Go (0011); and splitting a suite between machines, with the times of each file, which is a spec of its own (RF-83 to RF-85).

## Reglas

- **R-1** `go test`, also behind what trun already sees through (RF-29), with `-C` in any of its two places, and inside a
  `sh -c` or an npm script, is a test: the `test` profile, nothing in common with others of its project, it does not write
  in its folder, it can be repeated, it leaves, and the hook asks for `trun`. A database variable still makes it use
  `database` (0016, R-1). `-C` counts as a `cd` for everything it reads and writes.
- **R-2** It asks for 4 cores, as today and as `flutter test`, whatever its options. From the budget it takes the ones it
  is known to use (0009). trun does not touch its `-p` nor its `-parallel`.
- **R-3** With an option that leaves something, that runs another program or that measures, trun does not know what it
  leaves: it shares nothing (0016, R-1), stays where it is launched unless the project declares its `outputs`,
  and is not launched twice (an exception to 0003, R-20). They are `-c`, `-o`, `-bench`, `-fuzz`, `-exec`, `-toolexec`,
  `-outputdir`, `-artifacts`, `-trace`, `-cpuprofile`, `-memprofile`, `-blockprofile`, `-mutexprofile`, `-gocoverdir` and
  `-mod=mod`, with one dash or two, with `test.` in front or without it, and also inside the `GOFLAGS` of the command,
  where `-coverprofile` is one more. After `-args` only the ones with `test.` count, `-test.coverprofile` included. The same
  holds for a `GOFLAGS` set further in than the start of the command (`env`, `sh -c`, an npm script): R-9 and R-11 would
  not reach it. The `GOFLAGS` this machine gives it are looked at too. With `-bench` it stays even with its `outputs`
  declared, unless `--host` says otherwise: two machines do not compare.
- **R-4** If it rewrites the files it compares with, it stays where it is launched: with any option that starts with
  `-update`, also after `-args`, or with a variable of the command, also exported inside it, that has `UPDATE`
  in its name.
- **R-5** The file of `-coverprofile` comes back, and two that leave the same one in a folder wait for each other, as
  with the coverage of the others (0003, R-18; 0016, R-2).
- **R-6** `go vet` counts as the checks of 0008 (R-6): 2 cores, nothing in common, it leaves, and the hook lets it
  through. With `-fix`, `-vettool`, `-toolexec` or `-mod=mod`, also in the `GOFLAGS` of the command, R-3 holds for it.
- **R-7** A command of Go only goes to a machine that has `go`. trun installs nothing for it: `go` itself downloads there
  the modules it lacks, while it runs.
- **R-8** It stays where it is launched, and says why, if its module is not whole in the copy: the closest `go.mod`, from
  its folder upwards, or a module of its `go.work`, has a `replace` with a folder out of the project, also through a
  link, or one that git ignores; or the `go.work` in use, which is the closest one upwards, is out of the project, has
  such a folder in its `use` or its `replace`, or git ignores it. The `GOWORK` of the command says which one it
  is, or `off`.
- **R-9** Its tests are chosen by the command, not by the machine. If this one has a `GOFLAGS` or a `GOWORK`, in its
  terminal or kept with `go env -w`, that the command does not say, it stays and says so, unless the project makes it
  travel (0003, R-13). A `GOWORK=off` with no `go.work` to leave out does not count. The ones of the machine where it
  runs do not count either: it gets `GOFLAGS=" "` and `GOWORK=auto`, which is what makes `go` ignore the kept ones, or
  the ones of the command.
- **R-10** If its module, one of its `go.work` or the folder of a `replace` has a file that this machine builds and
  another system, or another processor, would leave out, by its name or by its `//go:build` with the `-tags` of the
  command, or a test, or a file that uses `testing`, that names `runtime.GOOS` or `runtime.GOARCH`, it only goes to
  machines with this same system, or processor. macOS and Linux, arm64 and amd64 are compared. The other modules inside them, `vendor`, `testdata` and what
  `go` does not build do not count. If it has files that need cgo, it runs there with `CGO_ENABLED=1`, unless the
  command says otherwise: with no C compiler it fails, instead of leaving them out. This holds for `go test` and `go vet`.
- **R-11** What is repeated, alone (0006, R-8) or here after failing on another machine (0003, R-20), runs with
  `-count=1` added to its `GOFLAGS`, which keep what they had, also with `go env -w`: `go` would give back the result it
  keeps, and nothing would have been checked.
- **R-12** What has to be repeated alone waits 3 minutes at most, and not 5 (0006, R-8), and still does not wait at all if
  it is known that the other one needs longer. `--alone` by hand is as before.
- **R-13** With `--host` it goes where the person says, as before (0003, R-8), although R-9, R-10 or `-bench` would
  keep it, and so does what this machine cannot run: the summary says that it runs without the settings of this machine, or that what is only for its system is left out.
  R-4 and R-8 still hold: there it would lose files or it would not build.

## Criterios de aceptación

- **CA-1** Given two `go test ./...` of two worktrees of one project, or of the same folder, and room, then they run at
  once, and the command is the one that was written. Given one with `DATABASE_URL` set, it waits for the other jobs that
  use the database.
- **CA-2** Given an agent that launches `go test ./...`, `cd api && go test ./...` or `go -C api test ./...` without trun,
  then the hook asks for `trun`. With `go vet ./...`, `go build ./...`, `go version` or `go test -h`, it says nothing.
- **CA-3** Given this machine full and another one with `go`, then `go test ./...` and `go vet ./...` run there, and the
  file of `go test -C api -coverprofile=cover.out` comes back to `api/cover.out`. If that machine has no `go`, they do
  not go there.
- **CA-4** Given `go test -c ./api`, `go test -fuzz=FuzzX ./api`, `go test --cpuprofile cpu.out ./api`,
  `go test -mod=mod ./...`, `GOFLAGS=-mod=mod go test ./...` or `go vet -fix ./...`, then they stay, and only the last one needs
  the whole folder (0016). Given `go test ./api -args -c`, it leaves. Given `go test ./api -update`,
  `go test ./api -args -update-golden` or `UPDATE_SNAPS=true go test ./api`, it stays because it rewrites files.
- **CA-5** Given a `go.mod` with `replace example.com/x => ../../other`, out of the project, then `go test` stays and
  says so; with `=> ./other` or `=> example.com/y v1.2.0`, it leaves. Given a `go.work` that git ignores, or one in a
  folder above the project, it stays and says so; with `GOWORK=off go test ./...`, it leaves.
- **CA-6** Given a job that has to be repeated alone while another of its project runs, and it is not known how long that
  one takes, then after 3 minutes the first result counts, with "unchecked"; if it is known that it needs more than 3, at once.
- **CA-7** Given the jobs of 30/12/2026, then with R-1 and R-10 the wait goes down at least 5 %.
- **CA-8** Given a module with `y_darwin.go`, or a test that names `runtime.GOOS`, launched on a Mac, then it does not go
  to a Linux and `trun --dry-run` says that it does not run macOS; with `y_arm64_test.go`, it does not go to an amd64.
  With `y_linux.go` or `//go:build unix`, it goes. The same if the file is in a module of the `go.work` or in the folder
  of a `replace`. Given a file with `import "C"`, it runs there with `CGO_ENABLED=1`.
- **CA-9** Given `GOFLAGS=-tags=integration` in the terminal, or kept with `go env -w`, then it stays and says so; and so
  with `GOWORK=off` if there is a `go.work`. With `GOFLAGS=-race go test ./...`, or if the project makes it travel, it leaves.
- **CA-10** Given a `go test` that passes next to another job with "address already in use" in its output, then it is
  repeated alone with `GOFLAGS=-count=1`, and keeps the options its `GOFLAGS` already had. Given one that fails on the
  other machine, then the repeat here has it too.
- **CA-11** Given another machine with `GOFLAGS=-run=Nothing` and `GOWORK=off` in its terminal, then `go test ./...` runs
  there with `GOFLAGS=" "` and `GOWORK=auto`.
- **CA-12** Given `go test ./...` or `go test -c ./api`, then it asks for 4 cores; given `go vet ./...`, for 2. Given
  `go test -bench=. ./api`, it stays because it measures. Given `go test -c ./api` with `outputs = ["api.test"]`, it
  leaves, and if it fails there it is not repeated here. Given a `replace` with a folder that git ignores, it stays.
- **CA-13** Given `--host b` and a `GOFLAGS` in the terminal, files for a single system or `-bench`, then it runs on b and
  the summary says what is missing there. Given `GOFLAGS='"-ldflags=-X m.v=a -s"'`, it gets there, and to a repeat, as it is.

## Diseño

- `core/profile/golang.go`, new: what an option of `go test` does, the module of a folder, what it needs out of the
  project and for which system it is (`go/build`, which reads the start of each file). `what`, `check`, `StaysHere`,
  `Reports` and `Tools` ask it.
- `core/profile/profile.go`: `go test` among the patterns of the `test` profile.
- `core/client/leave.go`: a test that leaves something trun does not know stays, unless the project declares its
  `outputs`; and the module of R-8 to R-10, next to the Flutter that `fvm` pins. `core/client/execute.go`: the variables a
  command of Go gets, in a repeat and on another machine (R-9 to R-11). The other machine only runs what it is told: an
  earlier version of trun there also does it.
- `core/client/alone.go` and `core/daemon/overlaps.go`: the 3 minutes, in a single place.
- Texts: "its go.mod uses a folder out of the project: ../../other", "its go.work is out of the project: …", "its module
  needs go.work, which git ignores and is not copied" and "it uses the GOFLAGS of this machine: -tags=integration".

## Plan de pruebas

| CA | Test |
|---|---|
| CA-1 | `core/profile/golang_test.go` and `e2e/go_test.go` |
| CA-2 | `core/hook/hook_test.go` |
| CA-3 | `e2e/go_test.go` and `core/profile/golang_test.go` |
| CA-4 | `core/profile/golang_test.go` and `core/profile/cases_test.go` |
| CA-5 | `core/profile/golang_test.go` and `e2e/go_test.go` |
| CA-6 | `core/daemon/overlaps_test.go` |
| CA-7 | manual: the jobs of the 30th on both machines, exported with `core/simulate/make` and played with the planner |
| CA-8 | `core/profile/golang_test.go`, `core/client/golang_test.go` and `core/plan/plan_test.go` |
| CA-9 | `core/profile/golang_test.go` and `e2e/go_test.go` |
| CA-10 | `core/profile/golang_test.go` and `e2e/go_test.go` |
| CA-11 | `core/profile/golang_test.go` and `e2e/go_test.go` |
| CA-12 | `core/profile/golang_test.go` and `e2e/go_test.go` |
| CA-13 | `core/client/golang_test.go`, `core/profile/golang_test.go` and `e2e/go_test.go` |

## Impacto

- `docs/SPEC.md`: RF-18, RF-94, 6.3 and the change table. 0003: its R-20 has one more exception (R-3). 0006: R-2 and the
  5 minutes of R-8. `docs/cases.md`: the row of `go test`, and its new ones.
- An agent that launches `go test` without trun is told to put it in front, also in this repository.
- The first `go test` of a project on another machine downloads its modules, and with private ones that machine needs its
  own access: without it, it fails there and is repeated here, as any other (RF-93).
- trun does not understand the output of `go test`, so it cannot tell a green with fewer tests: on another machine it says
  so each time, as with Flutter. R-9 and R-10 are what keeps the known causes out.
- The version of `go` is not compared: a test with `//go:build go1.28` is left out by an earlier one, without saying so. A
  module that needs a newer `go` says it in its `go.mod`, and then `go` downloads it.
- A project that declares `script = ["db"]` because of its tests of Go has to say `go = ["db"]`: they are not a script any
  more.
- No data is migrated: what was learnt of the commands of Go as scripts goes by command, and still holds.

## Preguntas abiertas

- [x] Splitting a suite between machines with the times of each file? — Yes, in its own spec: it may gain more than
  this, and it needs to know first why 7 tests failed when their files were shared out in another way.

## Decisiones

- **D-1** (al escribirla) Does the hook ask for `trun` in front of `go test`? → Yes, as with the other tests (R-1).
  - Por qué: without it, trun does not see that work, and it takes the cores of the others without a turn.
  - Otras opciones: B) recognise it only when it already comes with `trun`.
- **D-2** (al escribirla) Are its `-p` and `-parallel` limited to the cores it gets? → No (R-2).
  - Por qué: they use 0.8 cores on average, because they wait more than they compute: with fewer at once they would take longer and free nothing.
  - Otras opciones: B) `-p`, as the workers of the others; C) both.
- **D-3** (ronda 1) How many cores? → 4, as today (R-2).
  - Por qué: on Linux `go` runs as many tests at once as cores the job has: with 2 they would take longer. And what they take from the budget is what they use, not 4 (0009).
  - Otras opciones: B) 2, as the other tests, which is what this spec said at first.
- **D-4** (al escribirla) Who installs the modules on the other machine? → `go`, while it runs (R-7).
  - Por qué: it does it on its own, in a store shared by all the copies. A recipe would repeat what it already does.
  - Otras opciones: B) `go mod download` as a recipe, so that it does not count as time of the test.
- **D-5** (al escribirla) Why 3 minutes and not another number? → It is what was enough for all but one of those that ran (R-12).
  - Por qué: another 27 waited the 5 minutes for nothing. It is a single day: if more end "unchecked", it goes up.
  - Otras opciones: B) leave the 5; C) not wait if it is not known how long the other one takes.
- **D-6** (al escribirla) And `make`? → Each project declares it (out of the scope).
  - Por qué: trun does not read a Makefile, and a target can do anything. On the 30th it was only this repository.
  - Otras opciones: B) read the targets, as the scripts of npm.
- **D-7** (ronda 1, delicada) And a project with files for a single system? → It only goes to machines with that system (R-10).
  - Por qué: on the other one `go` leaves those files out without saying so, and the test would come out green with a Mac file that does not even compile. It costs more than half of what this would gain: this repository stays on the Mac.
  - Otras opciones: B) send it and say it in the summary.
- **D-8** (ronda 1, delicada) And the options that are only of this machine? → It stays (R-9).
  - Por qué: with `-tags=integration` only here, the tests that fail would not even run there.
  - Otras opciones: B) send them with the job, against R-13 of 0003.
- **D-9** (ronda 1) Is the result that `go` keeps good enough to repeat a job alone? → No (R-11).
  - Por qué: it gives back the same output, sign of the clash included, and trun would learn that they do not clash.
  - Otras opciones: B) add `-count=1` to the command, which the person would see changed.
- **D-10** (ronda 2, delicada) And the `GOFLAGS` of the machine where it runs? → They do not count (R-9).
  - Por qué: with `-run=Nothing` kept there, everything comes out green. An empty `GOFLAGS` does not override it and one with a space does, tried with go 1.27.3.
  - Otras opciones: B) that machine looks at its own and refuses the job, which an earlier version of trun would not do.
- **D-11** (ronda 2) And what needs cgo? → It leaves, with `CGO_ENABLED=1` (R-10).
  - Por qué: with no compiler `go` turns cgo off on its own and leaves those files out; asked for by hand, it fails, and it is repeated here.
  - Otras opciones: B) it stays.
- **D-12** (ronda 2) And another version of `go` there? → It is not looked at (Impacto).
  - Por qué: only a test with a `//go:build go1.N` newer than the `go.mod` would be lost. Asking for the same version would keep every job here each time one of the machines is updated first.
  - Otras opciones: B) ask for at least the version of this machine.
- **D-13** (ronda 3) And with `--host`? → It goes, and the summary says what is missing there (R-13).
  - Por qué: it is what the person asked for, and today it goes: without this, nobody could test this repository on the Ubuntu by hand.
  - Otras opciones: B) an error, as with what would lose files.
- **D-14** (idea) Read the output of `go test`? → Out: it is RF-68, as with Flutter.
  - Por qué: without `-v` it does not say how many tests ran, only which packages.
  - Otras opciones: B) count packages.

## Solución

- **What each command of Go does.** `core/profile/golang.go`, without the network and running nothing: the options, the
  `GOFLAGS` with its quotes, the module with its `go.work` and its `replace`, and which files another machine would leave
  out, with `go/build` for the same rules `go` has. A project of 100 files takes 10 to 20 ms, and one of 2,700, 250.
- **What the client does with it.** `core/client/leave.go::goModule`: what is not whole stays also with `--host`; the rest,
  only without it. `core/client/execute.go::varsNow`: the variables of a repeat and of the run on the other machine.
- **What changed on the way.** The settings of the other machine are not looked at there, as it was first thought: a
  `GOFLAGS` with a space and `GOWORK=auto` make `go` ignore them, so the other machine needs no new version of trun. A
  module of cgo leaves, with `CGO_ENABLED=1`, instead of staying. A folder of a `replace` that does not exist made the
  client fail; it was found while measuring, not by the reviews.
- **What is left.** The version of `go` is not compared (D-12). `env -i` or `env -u GOFLAGS` in front of `go` take out what
  trun adds, and nobody does it here.

## Resultado

Programmed, not closed: the harness does not recognise the tests in Go (told in 0002).

The criteria have their test, and CA-7 was done by hand: the wait goes down 8 %, and 5 were asked for. The rules were also
passed over the 122 commands of Go that this Mac had on the 30th, without running them: 9 would leave, 51 only to another
Mac (they are of this repository), 11 stay because of what they write or name, and the folder of the other 51 no longer
exists. It is still to be seen with both machines running this version.

## Registro del ciclo

| Fecha | Fase | Resultado |
|---|---|---|
| 2026-12-30 | análisis | Of the ideas that came out of the day, only two hold up when they are measured one by one: `go test` and the wait to repeat alone |
| 2026-12-30 | especificación | 9 rules and 7 criteria |
| 2026-12-30 | ronda 1 | 2 serious, 5 important and 3 minor, all accepted: a Mac file left out on Linux gave a false green, and a repeat alone could be the result that `go` keeps. `-C`, `-update-golden`, `GOFLAGS`, `go vet -mod=mod` and what 2 cores do on Linux were missing too. The gain goes down from 9 to 3 %. 12 rules and 10 criteria are left |
| 2026-12-30 | ronda 2 | 3 serious, 3 important and 5 minor, all accepted but the version of `go` (D-12): the files for another processor or that need cgo, the `GOFLAGS` of the other machine, and the repeat here with the result that `go` keeps gave false greens. 12 rules and 12 criteria are left; the figures do not change |
| 2026-12-30 | ronda 3 | Nothing serious in the idea; 5 findings, all accepted: quotes inside `GOFLAGS`, the options that travel, the helpers of the tests that ask for the system, `--host` and `-gocoverdir`. 13 rules and 13 criteria are left |
| 2026-12-30 | aprobación | Asked for without stopping, before seeing the spec: "haz lo q consideres necesario paara mejorar trun". What it does and what it leaves out is told on closing; nothing is pushed nor installed |
| 2026-12-30 | revisión | Of the code, twice: 4 serious, 5 important and 6 minor the first time, and 8 minor corners of the fixes the second, all fixed with their test. The serious ones: quotes inside `GOFLAGS`, `-tags` said twice, `// +build` and an `UPDATE` that is exported |
| 2026-12-30 | puerta | Green on the Mac, all the e2e included. One run before it had three groups of e2e in red (load, panel and stats) with the Mac at 100 % of CPU; on their own, and in the whole gate afterwards, they pass. The new tests pass on the Ubuntu too |
