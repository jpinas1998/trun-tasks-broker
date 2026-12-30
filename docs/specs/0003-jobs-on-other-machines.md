# 0003 · Run the jobs on any of your machines, in the order you choose

**Estado:** en desarrollo
**Asked by:** Joaquín, in the conversation · **Date:** 2026-12-25 · **Branch:** `feat/remote-jobs`

One of three that go together: [0002](0002-link-machines.md) (linking), this one and [0004](0004-panel.md) (the panel).

## Análisis

What was asked, in their words: "implement an application that would share out the workload between the Mac and the
Ubuntu PC"; and, on seeing the first design, "[…] give priority to and you choose the devices that are connected […]
but they should talk to each other and the tests should run and that's it […]".

**What there was.** `internal/plan` already decided over several machines, but the service only gave it its own, with
no copy of the code or running on another machine. `docs/SPEC.md` described them over SSH.

**What can give a false result**, the worst that can happen with an agent in front:

- A test that fails there only because the database, a `.env` or a tool is missing. The agent would "fix" a failure
  that does not exist. Covered by R-13, R-20 and R-21.
- A green that is not one: tests skipped there because a variable is missing, or a build made without its `.env`.
  Covered by R-9 and R-27.
- A job that ends well there and does not leave its files here. Covered by R-9 and R-18.
- A command that looks at the git history or rewrites files of the project. Covered by R-8.

**Checked on 2026-12-25:** Claude Code launches commands with an empty standard input (`/dev/null`), so staying here
when a command reads from a pipe (R-8) does not affect agents.

## Alcance

**In:** choosing the machine, the order and the "Use" switch; the copy of the code and its dependencies; running there
with the same output; bringing back the files of the builds; and what happens when something is cut off or missing.

**Out:** splitting one test suite between machines (RF-83 to RF-85), Docker (RF-34) and moving a job that is running.

## Reglas

Which machine it goes to:

- **R-1** All machines are equal. The person chooses "In my order" (the default) or "To the most idle one". The order,
  the mode and the "Use" switch hold for all, wherever they are changed (panel, menu, `trun order` or `trun drain`). If
  changed on two that are not connected, 0002 decides (D-12); one that was down gets the change when it comes back. A
  new machine goes in last.
- **R-2** "In my order": the first of the list that can give all the cores asked for; if none can, the first with any
  free. "To the most idle one": the one with the most left (0009, R-5); in a tie, the order. The pause between two jobs of
  one machine (RF-16) does not change the order: if that is all the first one lacks, it is waited for.
- **R-3** A machine can do a job if it has the system and the tools it needs and does not carry the mark of R-20 or R-21
  for that project. And it admits it right now if it is connected, with "Use" on, the same version of trun and disk
  (R-15), below its CPU limit (or completely idle: RF-17) and with no job in its way (0006 R-1). The tools come from
  `requires`, the runner, the lockfile and `.fvmrc` (0008); `xcodebuild` and `flutter build ios`, `ipa` or `macos` need
  a Mac.
- **R-28** Two folders, on the same machine or on two, are the same project if they share their `[project] name`; with
  none, the owner and repository of their `origin`, however it is written; with no `origin`, the name of the
  repository's main folder, which its worktrees share; and without git, the folder's name. "One per project", the marks
  and the colour depend on that.
- **R-4** A job that usually takes under 20 s stays on the machine where it is launched, if there is room. "Usually" is
  the median of the last 5 runs of that command in that project, on any machine, without the wait or the copy; with no
  history, it is shared out.
- **R-5** With "Use" off, a machine gets no jobs, not even its own, but it can send them. If no other can, its own run
  on it, with a notice: trun never gets in the way of work.
- **R-6** Each machine decides about itself: the one that launches asks for room and the other gives it or not, with
  its own limits. If two ask at once, the second goes on to the next machine.
- **R-7** If none admits it now, the job waits in the queue and says why, naming the machine or the job that takes it
  up. It does not hold back those behind that fit on machines it cannot use. If the only ones that can do it are not
  taking jobs (offline, "Use" off, another version or low disk), it waits 10 minutes at most ("waits for Mac mini";
  `[admission] machine_wait_s`, and `--max-wait` overrides it) and ends with 75 and `PEER_UNREACHABLE`. If none in the
  group can because of `requires`, `NO_CAPABLE_MACHINE`. If only a tool that nobody has is missing, it fails at once,
  as without trun; if machines do not announce that tool, another is tried first. A mark does not leave a job without a
  machine either: if all those with the system and the tools are marked, it goes to the first of them, and if something
  is missing there again it ends with the output and code of what failed. `--local` and `--host` override the order,
  "Use" and the marks. With `--host`, or if this machine cannot do it, a script with no known outputs goes too, and it
  says which files it left, ignored or not; what R-8 does not let out returns 2 and says why.

What stays where it is launched:

- **R-8** These stay: anything interactive and watch modes; a command that gets data on standard input (D-20); one that
  names paths outside the project, also indirectly or through a link; one that rewrites files of the project (`-u`,
  `--update`, `--update-snapshots`, `--snapshot-update`, `--update-goldens`, `--fix`, `--write`); one that looks at the
  git history (`-o`, `--onlyChanged`, `--only-changed`, `--changed`, `--changedSince`, `--lastCommit`, `--affected`); a
  project with submodules or with another repository inside (its own worktrees do not count, and are not copied); the
  home folder; without git, a folder over 500 MB; and one that has, in the command or in the terminal, a variable of
  `stay_here` (`[copy]` of `config.toml`). 0008 adds `fvm` with no exact version, what `>` writes and, without
  `--host`, a test on a device or a `node --env-file` that git ignores. The same inside an npm, pnpm or yarn script.
  `trun --dry-run` says why.
- **R-9** A build or a script only goes to another machine if trun knows which files it leaves: those the project
  declares in `outputs` (empty: none) or the known ones (`next build`: `.next`; `vite build`: `dist`; `tsc --noEmit` and
  the checks of 0008: none). It stays if trun does not know, if git tracks those outputs, or if there is a `.env*` here
  that git ignores, even inside an ignored folder, and the project has not declared it (R-13): without it, the build
  would end well with empty values. The summary says why it stayed and how to declare it.

The copy of the code:

- **R-10** The project is copied as it is on disk when the job starts, not when asked for: what is saved but not
  committed, and new files, also those git does not track yet. It arrives byte for byte: no filters, no changed line
  endings, and with the names on disk. Nothing in the repository is touched and its hooks are not run. It never goes
  through GitHub or any remote.
- **R-11** Only what has changed since the last time travels, without the commit history: there, the copy is a
  disposable git with no commits (ADR 0002), so `git ls-files` answers and what looks at the history fails. If reading
  and copying takes more than 2 s, the progress is shown.
- **R-12** Each folder of each machine has its own copy at the destination: two worktrees, or the same project launched
  from two machines, do not mix. While a job uses a copy nobody changes it: another from the same folder waits or goes
  to another machine, even if the project admits several at once. Dependencies and caches (`.next/cache`) are kept
  there, and what the previous job left is removed. Without git, `vendor`, `Pods`, `.yarn` and `target` travel too (the
  last one not with Cargo or Maven).
- **R-13** What git ignores is not copied and the variables of your terminal do not travel, except the ones written in
  the command and a fixed list with no secrets: `LANG`, `LC_ALL`, `TZ`, `CI`, `TERM`, `COLUMNS`, `NO_COLOR`,
  `FORCE_COLOR` and the agent's mark. The project asks for what it needs in `.trun.toml` (0012):
  `[copy] include = [".env.test"]` and `variables = ["DATABASE_URL"]`; and you, in `config.toml`, `variables` for all
  projects. If a job fails there with an undeclared `.env` here, the summary says so.
- **R-14** What the project needs is installed there first, and again if it changes. What it is, and how it is
  prepared beforehand, is in 0007 (R-1 to R-13).
- **R-15** Copies not used in 30 days, or of a folder that no longer exists (being unreadable is not enough), are
  deleted by themselves; `trun prune` does it at once (a person). A machine with under 5 GB free takes no jobs from
  others. How often, and the maximum for what is installed, in 0007 (R-19 to R-23).

Running there:

- **R-16** The output arrives with standard output and error kept apart, live (except for what R-20 says), and the exit
  code is the command's. In a terminal the colours are shown. Ctrl-C, `--timeout` and cancelling end the whole tree
  there. The paths of the copy come out as the ones here, and the project's paths in the command are translated there.
- **R-17** The job runs with the same limits as one of that machine's own, with the environment of that machine's
  terminal (read at start-up and every hour, 5 s at most; if that fails, the previous one is used), with the default
  permissions of whoever launches and with the project's tools first (`.venv/bin`, `node_modules/.bin`).
- **R-18** When it ends, pass or fail, the files of `outputs` come back, and the ones the command itself names
  (`--junitxml`, `--outputFile`, coverage reports), these with the paths from here. A known output folder fully
  replaces the one here, with no remains; of the declared ones and the reports, only what was created or changed there
  comes back, deleting nothing (D-13) and not overwriting what has changed here meanwhile. Of `.next`, `cache`, `dev`
  and `lock` stay where they are. Nothing that git tracks is overwritten, nor a folder with its own repository, and
  nothing is put in place until this result is known to count. If the job created or changed other project files there,
  such as a new snapshot, the summary names them with the notice `FILES_LEFT` and says `--local` would leave them here.
  If what comes back has programs of another system, that is said too (`FOREIGN_BINARIES`).
- **R-30** If a build with known outputs, not declared, ends well but one is missing or it left files somewhere else,
  ignored or not (not counting dependencies, caches, `*.tsbuildinfo` or `next-env.d.ts`), it is repeated here. From
  then on it stays here until the project declares `outputs`, and the summary says which line to add.
- **R-19** The summary says which machine it ran on, over which network, and whether it was relaunched or repeated. The
  history keeps it.

For the result to be trusted:

- **R-20** The first time a test, a build or a check fails on a machine where that command has never passed, trun
  repeats it where it was launched, and the result here always counts. Only that same command passing counts as having
  passed. If the same tests fail here (or, with no parser, code and output are the same), the machine is taken as good
  for that command; if unclear whether the reason is the same, nothing is noted. If here it passes, fewer fail or others
  fail, that machine stops getting that command or, with a build, that runner of that project, with the reason in sight,
  until `.trun.toml` or the lockfile change, 24 hours go by or "Try again" is pressed; then it counts as the first time
  again. If the code changed between the two, nothing is marked. A mark does not count for the machine that launches.
  If it overlapped, 0006 R-10. With extra cores, 0011 R-8. If some tests did not load there, 0007 R-17.
- **R-31** While it is not known which one counts, an agent gets the output at the end, only the one that counts, and a
  notice that it is the first time (0006 R-12). In a terminal, or if the machine was already tried, it is shown live
  and, if it is repeated, it says before the second run that this one counts. If cut off halfway through the repeat, it
  releases the output it held and says that it was never checked.
- **R-27** A green is checked here too, even if the machine was already tried, if no test ran there, if more were
  skipped than the last time it was checked, or if any was skipped and it has never been checked. If fewer are skipped
  here or any fails, the result here counts and the machine is marked as in R-20. If as many or more are skipped, the
  number is kept as good: one repeat per command, not one every time. With no parser, the summary says it is not known
  how many ran.
- **R-29** Not repeated here: what was cancelled, ran out of time, was launched with `--host` or has `forbid`, and what
  this machine cannot do for lack of system or tools. Then the result there counts, the summary says "First time on Mac
  mini, unchecked" and the machine still counts as untried. If this machine is only busy, the job waits its turn, and
  if `--max-wait` runs out first, the result there counts, unchecked; with "Use" off, it is still checked, with a
  notice. `--timeout` counts for each run. Every failure elsewhere ends with how to check it:
  `trun --local …`, or fewer cores (0011).
- **R-21** If a tool is missing there or the dependencies do not install, the job goes on to the next machine and that
  one gets no more of them, with the reason, until what 0007 says (R-13 to R-16) or "Try again" is pressed.
- **R-22** If the copy fails, it is sent again whole and, if that fails, the job goes on to the next machine.

If it is cut off halfway:

- **R-23** A machine that loses the connection with whoever launched the job ends it in under 20 s and frees its cores.
- **R-24** Tests, builds and checks are relaunched once on the next machine with room, with a notice; if cut off again,
  they run where they were launched. If they cannot (`--host`, `forbid`), 76, as in R-25.
- **R-25** Any other script is never repeated on its own (R-20, R-24), because it could do the same thing twice: it ends
  with `LINK_LOST` and code 76, and says that it may or may not have finished. With `repeat = true` in its profile, it
  is treated as a test. If cut off before starting, it does go to another machine; and its own 127 is not taken for a
  missing tool.
- **R-26** `local_fallback` still rules by profile or project. `allow`: the normal case. `forbid`: it never runs where
  it was launched, not even by order; once the wait of R-7 is over, or if R-8 does not let it out, 75 and
  `FALLBACK_FORBIDDEN`. `warn`: it marks as "not equivalent" only what came back here because no other could.

## Criterios de aceptación

- **CA-1** Given my order NucBox, PC, Mac and the default pause between jobs, when I launch at once three tests of
  different projects that fit on NucBox, then all three go to NucBox; if only one fits, they go to the three in that
  order; and if the order is changed from another machine, the next job already follows it.
- **CA-2** Given "To the most idle one", then each job goes to the one with the most cores left.
- **CA-3** Given an uncommitted change and a new file, when a test that depends on them runs on another machine, then
  it sees them; and here `git status`, `git stash list`, `git log` and the `.git` folder stay identical.
- **CA-4** Given a queued job, when I edit a file before it starts, then it runs with the edit.
- **CA-5** Given a test that writes to both outputs and ends with 3, then it looks the same here as without trun, byte
  for byte and kept apart, and the code is 3; also with `FORCE_COLOR`, `TZ` and `LANG` set.
- **CA-6** Given a failure on another machine, then the paths in the error and the summary are the ones from here, and
  no path of the copy appears in the output.
- **CA-7** Given a changed lockfile, then it is installed first; and with no changes, the phase takes 0 s.
- **CA-8** Given two clones of the same project in different paths, launched from two machines, and two worktrees, then
  there is one copy per folder, none sees another's changes and, with "one per project", they do not run at once on the
  same machine. With two at once, two jobs from the same folder do not share a copy.
- **CA-9** Given a project whose integration tests need a database that is only here, when the unit tests pass on
  another machine and then the integration ones fail there, then the result is from here, the code is 0, an agent sees
  the output of a single run and that machine is marked. With a really broken test that fails the same on both, it is
  red and the machine is taken as good. With 200 failures there and 1 here, the one here is shown and it is marked.
- **CA-10** Given a machine without `flutter`, when I launch `trun flutter test`, then it goes to the next one with it.
  The same if what is missing is found out on running, or the dependencies fail, and it is marked with the reason until
  "Try again".
- **CA-11** Given a job halfway through on another machine, when its network is cut, then in under 20 s it is
  relaunched on another, once, with no process left there; and if cut off again, it finishes here.
- **CA-12** Given a script halfway through on another machine, when it is cut off, then it is not repeated and returns
  76.
- **CA-13** Given `next build` on another machine, then `.next` ends up here, made there and not repeated, also if git
  ignores `next-env.d.ts`; the same with `tsc --noEmit` and `incremental`; and a build with no known outputs stays here
  and says how to declare them.
- **CA-14** Given Ctrl-C, `--timeout` or cancelling from another machine, then in under 12 s no process is left there.
- **CA-15** Given a `.env` ignored by git, then it is not in the copy; and declared in `include`, it is. No variable of
  my terminal gets there unless it is in the command, declared or in the list of R-13.
- **CA-16** Given each case of R-8, then it runs here and `--dry-run` says the reason.
- **CA-17** Given a machine with "Use" off, then it gets nothing and can send; and if it is the only one, it runs there
  with a notice.
- **CA-18** Given all the others off, when I launch a test, then it runs here with no wait but that of its queue.
- **CA-19** Given 20 changed files, over the Wi-Fi, then the copy takes under 3 s.
- **CA-20** Given two machines that ask at once for the last cores of a third, then one gets in, and the other goes to
  the next or waits.
- **CA-21** Given a job that usually takes 5 s, then it runs where it is launched; one of 60 s follows the order.
- **CA-22** Given a task with `requires = ["macos"]` and the only Mac off, then it waits, says for which one and, after
  the maximum, ends with 75 and `PEER_UNREACHABLE`; meanwhile, the other jobs move on. If there is no Mac in the group,
  `NO_CAPABLE_MACHINE`.
- **CA-23** Given a repository with a Git LFS file, one with CRLF line endings, one with `skip-worktree` that was
  edited, one renamed only in letter case between two copies and one that git tracks but ignores, then all arrive as
  they are on disk, and the renamed one, only with the new name.
- **CA-24** Given a build with an ignored and undeclared `.env.local`, then it stays here and says how to declare it.
- **CA-25** Given tests that are all skipped there because a variable is missing, then they are checked here and the
  result here counts.
- **CA-26** Given `trun pytest --junitxml=r.xml` on another machine, then `r.xml` is from that run, pass or fail; and a
  new snapshot is named with `FILES_LEFT`. A file that git tracks is not overwritten.
- **CA-27** Given a job launched with `--host`, with `forbid` or that could not run here, when it fails there for the
  first time, then it is not repeated and the summary says "unchecked".
- **CA-28** Given `forbid`, then it does not run where it was launched even if that is first on the list; and given
  `warn`, only what came back here because no other could is marked.
- **CA-29** Given a copy that fails halfway, then the second goes whole, and if that fails too, the job goes to another
  machine.
- **CA-30** Given a copy not used in 30 days or of a deleted folder, then it disappears by itself; and a machine with
  under 5 GB free takes no jobs from others.
- **CA-31** Given a test that creates a file and looks at its permissions, then it sees the same ones as here.
- **CA-32** Given a `tsc --noEmit` that fails on another machine for lack of a generated type that git ignores, then
  the result here counts and the code is 0.
- **CA-33** Given tests that skip 33 there and here too, then they are repeated here once; the next time, with 33, no;
  and with 40, yes, even if that machine was already tried. If none is skipped here, the result here counts, the
  machine is marked and the next one does not go to it.
- **CA-34** Given this machine with "Use" off or with the CPU busy, when a test fails for the first time on another,
  then it is still checked here.
- **CA-35** Given that the only Mac of the group has "Use" off, when I launch from another machine something that needs
  a Mac, then it ends with 75 after the maximum and says what to turn on.
- **CA-36** Given a build that leaves another ignored folder besides its known output, then it is repeated here, both
  are from that run with no remains, and the summary says what to declare.
- **CA-37** Given a file corrected between the run there and the one here, then the machine is not marked; and a mark
  goes away when `.trun.toml` changes.
- **CA-38** Given the service really registered and a project in Documents, when I launch a test that goes to another
  machine, then the copy goes out without macOS asking for anything.
- **CA-39** Given two clones whose `origin` is written differently (`https`, `git@` or an SSH alias), then they are the
  same project; and a worktree inside the project does not stop it from leaving.
- **CA-40** Given that the only machine with Flutter fails on `flutter pub get`, when I launch `trun flutter test` from
  one without Flutter, then it ends with the output and the code of that installation, the first time and after,
  without being left waiting.

## Diseño

- `internal/plan`: the order, the mode, "Use", the marks per project and the usual duration come in as data; it still
  has no I/O or clock. `decide` no longer prefers the machine's own; the spacing makes a job wait for the chosen
  machine, not jump to another; and a job that waits no longer holds back the whole queue.
- `internal/repo`: the identity goes from the path of `.git` to the one of R-28.
- `internal/mirror`: its own git store per folder, outside the repository
  ([ADR 0002](../adr/0002-copy-with-its-own-git-store.md)), tested with all of CA-23. The `trun` command reads the
  project and writes the outputs, with the permission of your terminal, never `trund` (CA-38).
- `internal/remote`: the conversation of each job, in frames, over `internal/channel` (0002). Both sides launch with
  `internal/process`: limits, terminal and the end of the process tree.
- The environment of each machine's terminal is read by `trund`, and the job is launched with it and the permission
  mask of whoever launches, not the service's.
- At the destination: `~/.trun/work/<machine>-<fingerprint>/<project>@<worktree>-<fingerprint of the path>` and
  `~/.trun/mirrors/` likewise. The marks of R-20 and R-21, in `~/.trun/projects.json` of the machine that runs, which
  announces them with its state.
- `internal/client`: holding the output the first time (R-20) and relaunching (R-24) live here, next to the local
  fallback there already is with no daemon.
- `.trun.toml` gains `[copy]`, `outputs` and `repeat`. New command: `trun order [machine…] [--free]`.

## Plan de pruebas

The `e2e` start several `trund` on this machine, each with its own `TRUN_HOME`, port, name and PATH, and launch from
different folders: otherwise, some criteria would pass by chance. "Both `e2e`" are `e2e/remote_test.go` and
`e2e/cases_test.go`.

| CA | Test |
|---|---|
| CA-1 | `internal/plan/plan_test.go` and both `e2e` |
| CA-2 | `internal/plan/plan_test.go` |
| CA-3 | `internal/mirror/mirror_test.go` and `e2e/remote_test.go` |
| CA-4 | `e2e/remote_test.go` |
| CA-5 | `e2e/remote_test.go` |
| CA-6 | `internal/remote/paths_test.go` and both `e2e` |
| CA-7 | `internal/remote/remote_test.go` |
| CA-8 | `internal/mirror/mirror_test.go`, `internal/plan/plan_test.go` and both `e2e` |
| CA-9 | `e2e/remote_test.go` and `e2e/cases_test.go` |
| CA-10 | `internal/plan/plan_test.go`, `internal/daemon/learned_test.go` and both `e2e` |
| CA-11 | `e2e/remote_test.go` and manual: turn off the Wi-Fi of the Ubuntu |
| CA-12 | `e2e/remote_test.go` |
| CA-13 | `internal/profile/leave_test.go`, `internal/remote/remote_test.go` and both `e2e`; and manual: a real Next.js project |
| CA-14 | `internal/remote/remote_test.go` and both `e2e` |
| CA-15 | `internal/mirror/mirror_test.go` and `e2e/remote_test.go` |
| CA-16 | `internal/profile/leave_test.go`, `internal/mirror/mirror_test.go` (submodules, repositories inside and folders without git) and `e2e/cases_test.go` |
| CA-17 | `internal/plan/plan_test.go` |
| CA-18 | `e2e/remote_test.go` |
| CA-19 | manual: with both machines on the Wi-Fi |
| CA-20 | `e2e/remote_test.go` |
| CA-21 | `internal/plan/plan_test.go`, `internal/history/history_test.go` and `e2e/cases_test.go` |
| CA-22 | `internal/plan/plan_test.go` and `e2e/cases_test.go` |
| CA-23 | `internal/mirror/mirror_test.go` |
| CA-24 | `e2e/remote_test.go` |
| CA-25 | `e2e/remote_test.go` |
| CA-26 | `internal/profile/leave_test.go`, `internal/remote/remote_test.go` and both `e2e` |
| CA-27 | `internal/plan/plan_test.go` and both `e2e` |
| CA-28 | `internal/plan/plan_test.go` and `e2e/cases_test.go` |
| CA-29 | `internal/mirror/mirror_test.go`, `internal/remote/remote_test.go` and `e2e/cases_test.go` |
| CA-30 | `internal/daemon/cleanup_test.go`, `internal/plan/plan_test.go` and `e2e/cases_test.go` |
| CA-31 | `internal/remote/remote_test.go` and `e2e/remote_test.go` |
| CA-32 | `e2e/remote_test.go` |
| CA-33 | `e2e/remote_test.go` |
| CA-34 | `e2e/remote_test.go` and `e2e/cases_test.go` |
| CA-35 | `internal/plan/plan_test.go` and `e2e/cases_test.go` |
| CA-36 | `internal/remote/remote_test.go` and both `e2e` |
| CA-37 | `e2e/remote_test.go` and `e2e/cases_test.go` |
| CA-38 | manual: on the Mac, after `trun setup` |
| CA-39 | `internal/repo/repo_test.go` and `internal/mirror/mirror_test.go` |
| CA-40 | `internal/plan/plan_test.go` and `e2e/remote_test.go` |

## Impacto

- **Your code is copied** to the machines that run it, in `~/.trun/work`, and takes up disk (R-15).
- **The jobs run as your user** on each machine, with access to all that user has there.
- **RNF-01** (CPU below 90 %) now holds for every machine that takes jobs.
- **Performance:** the first copy of a project is whole; then, only changes.
- **Documentation:** `docs/SPEC.md` 1.4 (3.3, 4.5, 4.6, 6.4, 7.4 and 7.5) and `AGENTS.md`.

## Preguntas abiertas

None.

## Decisiones

- **D-1** (la persona) Who goes first? → The one you put first; or "To the most idle one" (R-1, R-2).
  - Por qué: "give priority to and you choose the devices that are connected".
  - Otras opciones: B) the machine's own first, the proposal, now discarded.
- **D-2** (la persona) Do the tests already run on the other machines? → Yes, in this block.
  - Por qué: "they should talk to each other and the tests should run and that's it".
  - Otras opciones: B) leave it for the next one, the proposal, now discarded.
- **D-3** (al escribirla) What always stays where it is launched? → What takes seconds and what would go wrong there (R-4, R-8).
  - Por qué: sending it would take longer, or give a different result.
  - Otras opciones: B) send everything and let the project say what not to.
- **D-4** (ronda 2) And if something fails on a machine where it has never passed? → It is repeated here once, tests and builds, and the result here counts; if it goes better here, that machine is skipped for that project for a day or until its configuration changes (R-20, R-29).
  - Por qué: without that, an agent would try to fix a failure that is only a missing database. The cost is a repeat the first time each command fails on each machine. If something later changes only here, it is not detected: so every failure elsewhere says how to check it.
  - Otras opciones: B) repeat every failure here, always: safer and twice as slow; C) always trust the other machine.
- **D-5** (ronda 1, delicada) Are the `.env` and other files that git ignores copied? → No, except the ones the project declares; and a build with an undeclared `.env` does not leave here (R-9, R-13).
  - Por qué: they usually hold passwords, and a build made without them ends well with empty values.
  - Otras opciones: B) always copy them between your machines: more convenient, with your secrets on all of them.
- **D-6** (al escribirla) And the files a build leaves? → They come back here; if trun does not know which, the build does not leave here (R-9, R-18).
  - Por qué: a build that ends well and leaves nothing here is misleading.
  - Otras opciones: B) leave all builds where they are launched.
- **D-7** (al escribirla, delicada) Is a script that is cut off halfway repeated? → No, unless its profile allows it (R-25).
  - Por qué: it could send an email twice or write twice to a database.
  - Otras opciones: B) repeat it like the tests.
- **D-8** (al escribirla) With the git history? → Without it: the files are copied, not the commits (R-11).
  - Por qué: the first copy is much faster; what looks at the history stays here (R-8).
  - Otras opciones: B) copy the whole repository.
- **D-9** (al escribirla) And a folder without git? → It is copied too, if not over 500 MB (R-8).
  - Por qué: it works the same on every system and there is nothing to install.
  - Otras opciones: B) those folders do not leave here.
- **D-11** (ronda 1) How long to wait for a machine that is off and the only one that can? → 10 minutes, and it ends with a code that says "try again later" (R-7).
  - Por qué: an agent cannot be left stopped for ever (RNF-06).
  - Otras opciones: B) end at once; C) wait until it comes back.
- **D-12** (ronda 1) When are two folders the same project? → When they share a declared name or `origin` (R-28).
  - Por qué: so that two copies of one project with the same database do not run at once.
  - Otras opciones: B) only by the name of the folder.
- **D-13** (ronda 2, delicada) Which files does trun write in your folder at the end? → The known outputs, which fully replace the ones there were; of the declared ones, what was created or changed there; and the reports the command itself asks for; never what git tracks (R-18, R-30).
  - Por qué: otherwise, an agent would read the previous report or a mixed build would be left. A declared folder may hold things of yours, and replacing it all would delete them: changed when reviewing the code.
  - Otras opciones: B) bring nothing back and only say what was left there.
- **D-14** (al escribirla) If the connection is cut, is it waited for? → No: after 15 or 20 seconds it is relaunched on another, and if cut off again, here (R-23, R-24).
  - Por qué: it is simple and never leaves two copies running.
  - Otras opciones: B) go on there and get the output back on return, even over another network: it can be added later.
- **D-15** (al escribirla) Are there turns between machines? → No: each machine has its queue, and the one that runs gives the room to the first that asks (R-6). 0006: yes.
  - Por qué: a common turn would need them all always connected.
  - Otras opciones: B) turns by order of arrival on the machine that runs.
- **D-16** (al escribirla) First of your list with few cores, or second with all of them? → The second with all (R-2).
  - Por qué: the job ends sooner.
  - Otras opciones: B) always the first one with something free.
- **D-10** (idea) Split one test suite between several machines at once? → Out for now (RF-83 to RF-85).
  - Por qué: it needs this to work first, and each runner is split in its own way.
  - Otras opciones: B) include it in this block.
- **D-17** (ronda 2) And if it passes there, but with skipped tests? → It is checked here once and the number skipped is kept; then it is only repeated if more are skipped (R-27).
  - Por qué: a green with 33 tests skipped for lack of a variable is not a green.
  - Otras opciones: B) do not repeat and only give a notice.
- **D-18** (al escribirla) Is a build made on another system any use here? → It comes back, with a notice if it has programs of that other system (R-18).
  - Por qué: it is almost always launched to see if it compiles, and is what uses the most CPU.
  - Otras opciones: B) builds only go to machines with the same system.
- **D-19** (al escribirla) What counts as short, and what is low disk? → Under 20 s and under 5 GB (R-4, R-15).
  - Por qué: below 20 s, copying costs more than it saves.
  - Otras opciones: B) other figures, set in the configuration.
- **D-20** (al programar) And an open pipe that brings nothing yet? → A test or a build still leaves, and another silent pipe waits there; if data arrives later, it is ended there and run here (R-8). A script stays; a check, no.
  - Por qué: some tools leave the input open without using it; closing it there would change the result, and here they would never be shared out.
  - Otras opciones: B) stay here with any pipe.
- **D-21** (al programar) How long does the room another machine gives last? → As long as the connection that asked for it, not renewed every 30 s or expiring at 90.
  - Por qué: the connection is already watched every 5 s.
  - Otras opciones: B) renew and expire, as the SPEC said (RF-51).
- **D-22** (al programar) And the undeclared `.env` with `tsc --noEmit`? → It does not stop it from leaving: it neither reads the `.env` nor leaves files (R-9).
  - Por qué: it is an agent's most frequent check.
  - Otras opciones: B) the same rule for all builds.
- **D-23** (al programar, delicada) How are the passwords in a machine's environment masked in the history here? → That machine sends its secret values over the encrypted channel to whoever launched the job, which keeps them only in memory and masks them.
  - Por qué: a test there can print them (RNF-14).
  - Otras opciones: B) mask the output there, which would then differ from the command's; C) do not mask them.
- **D-24** (al programar) Is a whole machine trusted when the full suite passes? → No: each command separately (R-20).
  - Por qué: the command does not tell whether it is the whole suite.
  - Otras opciones: B) count it, as the rule said.
- **D-25** (la persona) And if the test runner does not even start there? → Only that command is skipped, not the whole runner (R-20).
  - Por qué: it is usually a temporary test with paths of its own machine.
  - Otras opciones: B) the whole runner, as before.
- **D-26** (la persona) And if a Playwright page fails there? → Only that command is skipped (R-20).
  - Por qué: each one fails for its own reason (fonts, keyboard).
  - Otras opciones: B) all of the project's Playwright, as before.

## Solución

As in "Diseño". What is not seen there:

- `internal/client/rounds.go` decides what happens after each attempt (repeat here, relaunch elsewhere, mark, leave
  it); `away.go`, an attempt on another machine; `leave.go`, whether the command can leave. Output not yet known to
  count is held in memory, up to 32 MB; beyond that it is released, and it says so.
- What each machine knows of each project (what has passed there, skipped tests, marks and reason) lives in
  `internal/daemon/learned.go` and travels with its state. A mark also goes if what failed there now works.
- What comes back waits in `.trun-<pid>-<n>/`, in the project and outside git, until it is known to count; what a dead trun
  left behind is cleaned up by itself.
- The header of each job and `trun --dry-run` say why it did not go to the first on your list.
- A job waits up to 5 s for the previous one of its folder to close on its machine, instead of going to another.
- The terminal environment is also read again when the settings change and with "Try again".
- Not fixed: a process there that detaches with `setsid` survives the cut-off; two files that differ only in letter
  case are one on a Mac.
- `trun prune` is for a person, like everything that deletes. `trun cancel <machine>/<id>` cancels one launched from
  another.
- "Try again" is only in the panel (0004): in the console, `--host` overrides the mark and, if the failed installation
  now works there, removes it.

A Tailscale SSH session has no `XDG_RUNTIME_DIR`, and `systemd-run` failed: fixed in `internal/system/system.go`.

## Resultado

Built, not closed. The gate passes and, on the Ubuntu, so do the same tests; between the two, CA-19 and the service
going down of CA-11. Left to do by hand: CA-11 without Wi-Fi, CA-13 with a real Next.js and CA-38; and the harness part
told in 0002.

## Registro del ciclo

| Fecha | Fase | Resultado |
|---|---|---|
| 2026-12-25 | análisis | The planner already admits several machines; the copy, running there and the order are missing. The risk is a false result, not speed |
| 2026-12-25 | especificación | 26 rules and 23 criteria. Split from 0002 when the person asked for the tests to run on the other machines |
| 2026-12-25 | ronda 1 | 4 serious, 5 important and 1 minor, all accepted: any one test made it trust the whole machine; nothing guarded against a false green; "the same project" was not defined; and the wait for a machine that was off could be endless |
| 2026-12-25 | ronda 2 | 3 serious and 3 important, all accepted, and 5 more outside the limit: a build failing on another machine was not checked; a green with skipped tests counted; and with this machine busy nothing was checked |
| 2026-12-25 | ronda 3 | 2 serious and 2 important, all accepted: a green already proved wrong counted the next time; and with the only possible machine marked, the wait was endless. Now 31 rules and 40 criteria. No new reviewer has read these fixes |
| 2026-12-25 | aprobación | "yes, you have the OK", asked whether it was OK to build all three, copy trun to their Ubuntu over SSH and run its tests there |
| 2026-12-25 | desarrollo | Built, with D-20 to D-22. Between the two real machines, over the Wi-Fi: `uv run pytest` from the Mac to the Ubuntu in 1 s with the dependencies, and back; 20 changed files, in 0.1 s (CA-19); when one side goes down halfway, it is relaunched and nothing is left there (CA-11) |
| 2026-12-25 | revisión, vuelta 1 | `reviewer` and `spec-checker`: 20 findings, fixed and with a test: a declared output deleted what was already in that folder; what was edited here meanwhile was overwritten; and a script that ends in 127 could be launched twice (D-13, D-23, D-24) |
| 2026-12-25 | revisión, vuelta 2 | 11 findings, fixed and with a test: what came back could delete a repository inside an output; a repository inside was silently left out; `rm` only ran there and deleted nothing here; and a job cancelled as it started came out as cut off. |
| 2026-12-25 | puerta | `harness gate feature` green with the final code; the same tests, on the Ubuntu |
| 2026-12-26 | tras el uso | R-8, R-13, R-14 and R-20 change (D-25, D-26); Django counts as a test |
