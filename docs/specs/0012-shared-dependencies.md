# 0012 · Dependencies installed once and reused by every copy

**Estado:** en desarrollo
**Asked by:** Joaquín, in the conversation · **Date:** 2026-12-29 · **Branch:** `feat/shared-dependencies`

It changes one decision of [0007](0007-ready-environments.md): there, each copy installs its own (D-7).

## Análisis

What was asked for, in their words: "a lot of dependencies get installed… the idea would be to reuse them: a space where,
if several projects need something, they all point there, and if they need another version of the same thing, it is
another requirement to point to, and they live together". And: "I can have several sessions of the same project, that is,
several worktrees, and each one can send something to run. In the end, if they are part of the same app, they are going to
have the same dependencies".

**What there already is.** Each folder that sends jobs has its own copy on the other machine, `~/.trun/work/<machine>/<copy>`,
and what it needs is installed inside (`internal/remote/install.go`, `installOne`). A fingerprint says what an installation
depends on: its commands, lockfiles, `package.json`, `.npmrc`, `.prisma` files and the versions of Python and Node
(`fingerprint`). Today it only serves to know whether *that* copy has to install again.

**What it costs.** On the Mac on 29/12/2026, for the 17 copies with a `package-lock.json`, if all had theirs installed. It is worked
out with the size of each package where it is installed; those installed nowhere are not counted:

| `node_modules` of all the copies | Takes up |
|---|---|
| Each copy with its own, as today | 18.1 GB |
| One for each different lockfile | 4.0 GB |
| One for each different package and version | 2.6 GB |

The 10 copies of caefy have the same `package-lock.json` and the same requirements. In real use `.trun` reached 29 GB with
the disk at 97 %. As the maximum is 10 GB, what is deleted to get there has to be installed again.

**Why it was left out, and what has changed.** 0007 gave two reasons (D-7):

- *"It takes as long as installing."* It measured from 4 to 16 s, and copying file by file gives the same today: 12.7 s. But
  macOS also clones a whole folder with a single call (`clonefile`): caefy's `node_modules`, 1.3 GB and 76,000 files, takes
  1 s and 23 MB of disk, against 6 s to install it with everything downloaded. Python's `.venv`, 428 MB, takes 0.3 s.
- *"Two mixed branches can give a false green."* True if they shared the same folder. With a clone each one has its own: a
  file changed in one does not change in the other (checked). What is left is an installation that depends on something the
  fingerprint does not see: R-6 to R-9.

**What the test turned up:**

- Installing caefy also leaves `src/generated/`, made by its `postinstall` (`prisma generate`), outside `node_modules`.
  Sharing only `node_modules` would break its tests.
- A Python environment carries its own path in 31 files, `pyvenv.cfg` and those of `bin`. Cloned as it is, its `pytest` runs
  with the Python of the *other* copy. With the path corrected, it runs with its own.
- Those 10 copies of caefy have 7 different `schema.prisma`. If it named the environment, as in 0007, there would be 7 of them.
  But over dependencies cloned from another branch, `prisma generate` makes the code of its own in 1.7 s.
- One of caefy's Vitest files passes with a cloned `node_modules`.
- `system.Size` counts 5.2 GB for four clones that take up 99 MB: the clean-up would delete without freeing anything.
- Four clones at once take 6 s: the disk makes them one by one.

**Between different apps** a whole environment hardly ever matches: `package.json` and the lockfile carry the name of the
project. Loose packages do match. Comparing their content, and not their name and version, with the real environments:

| Environment being installed | Identical to what was already there | Without the packages under 256 KB |
|---|---|---|
| caefy, with another lockfile | 1,282 of 1,581 MB | 1,239 MB |
| voltia's frontend, after caefy | 54 of 385 MB | 45 MB |
| multitienda, after both | 46 of 957 MB | 34 MB |
| aria's Python, after voltia's | 80 of 340 MB | 78 MB |

So it is worth most when a branch changes the lockfile, which is the other half of the request ("if they need another version of
the same thing"). For caefy, the largest, comparing takes from 4 to 5 s and swapping its 218 packages, 2.2 s. The permissions of
the files cannot count: they come from whoever sends the job, and with them nothing matched between two machines.

**What the system says.** The manual of `clonefile` advises against cloning folders and recommends `copyfile`. Going file by
file, measured with `cp -c`, is what takes 12.7 s. That is why trun checks what it clones and has a way back (R-12).

**On Linux** a folder can only be cloned on some disks (Btrfs, XFS), and Ubuntu normally comes with ext4, which cannot.

## Alcance

**In:** on each machine, a store of installed environments for the copies trun makes there, shared whole by the worktrees of
each project; the identical packages, shared by all the projects; which installations can be shared and which cannot; and the
clean-up counting what is really taken up.

**Out:** the `node_modules` and `.venv` of the person's own folders, which
is the next delivery (D-3); Linux (D-4); Dart and pnpm, which already have a store of their own (D-9); and downloading less, which npm, pip and uv
already solve.

## Reglas

The store:

- **R-1** Each machine keeps in `~/.trun/store` the environments it has installed, one for each project (0003, R-28), folder
  and content of what the installation depends on. Two worktrees of a project with the same content use the same one, also if
  they send their jobs from different machines. With another lockfile, or another version of Python or Node, it is another
  one, and both live together.
- **R-2** What the installation depends on is what 0007 (R-12) says and, besides: `.yarnrc.yml`, `.yarnrc`, `uv.toml`,
  `poetry.toml`, `pip.conf` and `.python-version`; the files in `patches/`; and the variables the project names in `[dependencies]
  variables`, also if they come written before the command, such as the token of a private registry (one with a path of the
  project is given that of each copy, and what counts is the content of that file). If one of these changes, the copy installs
  again too. No other variable of whoever launches or of the command reaches the installation, not even those of `[copy]
  variables`: `NODE_ENV=production npm run build` would leave everyone without their test tools. The exceptions are `LANG`,
  `LC_ALL`, `TZ` and `PATH`; this last one counts through the Python and the Node it finds. Those of the machine that installs
  (proxy, certificates, registry) still reach it, and do not count.
- **R-3** When a job or a trial needs to install and the store has that environment, it is put in the copy by cloning it,
  without installing or using the network. If not, it is installed in the copy as until now and, once everything has ended
  well and before the command starts, it is kept in the store.
- **R-4** What is kept is everything the installation created: the dependency folders and what it generated outside them,
  such as `src/generated/` or `.pnp.cjs`. If it writes in a folder that was already there, what is new is not known, and it is not
  kept. The note of each recipe lists every path it left. Before installing or cloning, the following is set aside: the
  dependency folders of that recipe, what its previous note lists (but for what git has there now), everything git does not track that is neither a cache nor in
  the note of another recipe, `*.tsbuildinfo` and `.pnp.*`. So nothing of before is taken for new, and nothing says that something
  that is gone is already compiled. If a recipe of the job has to install, the notes without that list, of the earlier
  version, are dropped before starting with the first one. What is cloned is noted down as installed: the next job does not
  delete it. If the installation changed a file that git tracks, it is not kept; and if in another copy git tracks one of those
  paths, that copy installs its own.
- **R-5** Each copy has its own clone. What a job writes, deletes or installs in it is seen by neither the other copies nor
  the store, where only trun writes and only what has just been installed.

What is not shared, because a copy could end up testing the code of another. It is installed in each copy, as today:

- **R-6** An environment that points to the copy where it was made: a Python project installed inside it (`-e .` or a path),
  or a link with a whole path to the copy. In a Python environment, trun corrects its own path in `pyvenv.cfg` and in the
  text files of its `bin`; that one does not count. It looks for them wherever they are, also in what a command of the
  configuration installs. One of conda carries its path all over, and is not shared.
- **R-7** One whose lockfile, `package.json` or requirements name a package by a path of the project (`file:`) that is not
  installed as a link, or take packages from a folder of the project (`--find-links ./wheels`).
- **R-8** One in which some `package.json` that is installed, workspaces included, has installation scripts of its own
  (`preinstall`, `install`, `postinstall`, `prepublish`, `preprepare`, `prepare` or `postprepare`; `dependencies`, with its `pre` and
  its `post`, which npm runs too) or a `binding.gyp`, or that is
  installed with a command of the configuration: they may read any file of the branch. The ones made only of `husky`,
  `git config`, or `prisma generate` and `patch-package` without options that name a path, do not count, also with `|| true`.
  `prisma generate` does if it is told `--sql`, or if a `.prisma` has a generator that is not one of Prisma's: it may read other
  files. If it is known but its script hides that it fails, it is run once more before storing it, and if it fails nothing is stored.
  For the rest, if what they do does not depend on the code of the branch, the project says it in `.trun.toml` or in its section
  of `config.toml`: `[dependencies] share = true`. With `share = false` nothing of that project is shared.
- **R-9** In a project that is shared and whose only script that generates something is `prisma generate`, the files of
  Prisma, `.prisma` and `prisma.config.*`, those of the whole project, do not name the environment. If those of the copy are not
  the same as those of the store, everything is cloned but what Prisma generated, the `output` of its generators, and `prisma
  generate` is run again in the copy (with another `output`, it is another environment). If it fails, even if the script hides it with `|| true`, the copy installs its own. If they change in a copy, the same is done there,
  without installing again. In the other projects they count as in 0007.
- **R-10** An order from a version of trun that does not say the project. And Dart and pnpm, always.

When it is used:

- **R-11** If several jobs or trials of a machine need the same environment at once and it is not there, one installs it and
  the others wait and clone it, saying so: "waiting for another job to install the same dependencies". If that one is
  cancelled or cut off, the next one takes over; if it fails, or what it installs is only good for its copy, the ones waiting
  install at once, each in its copy. When that
  installation has been going for 10 minutes, they install in their copy too. One that waits can be cancelled as if it were installing.
- **R-12** Nothing halfway is ever used: an environment enters the store, or a copy, under another name, and takes its own only
  when it is whole. If storing or cloning fails, or what was cloned does not have as many files as what was stored, the job
  goes on by installing in its copy, and `daemon.log` says why. What a job sets aside is deleted by `trund`, without the job
  waiting for it, and what a cut-off clone left in a copy, on starting.
- **R-13** Installing from scratch (0007, R-15) does not use the one in the store, and replaces it if it ends well. The
  copies that already had a clone keep theirs, and those clones go on counting once, apart, as one environment more until they
  are deleted.
- **R-14** If the machine cannot clone, or the store and the copies are on different disks, everything is as in 0007. Its page
  says it: "trun cannot share dependencies on this machine".

Cleaning up:

- **R-15** An environment of the store counts once, however many copies use it, and each copy adds only what has been written in
  its clone since it was made and what the disk needs to note down its files, 400 bytes for each: 30 MB in caefy. It holds for `deps_max_gb`, for what is announced and for what a whole copy frees when deleted.
  What is not shared, or what a command installed on its own (`npm ci && …`), counts whole, as until now. What uv installs is
  announced as "up to": it also keeps it in its own cache.
- **R-16** Above the maximum, or with the disk below `min_free_gb`, the environment unused for longest goes first, with all its
  clones. It counts as used when any of its copies is. It is not deleted if one of them is in use or was used in the last hour,
  nor while a job installs it, waits for it or clones it; then, only the clones of its idle copies can go, if they free 1 MB
  or more (R-15). Only what is installed by that recipe is deleted: with Node's, Python's stays. The code of the copies
  stays (0007, R-20 and R-21).
- **R-17** Deleting a copy does not delete the environment it used. One that no copy uses any more is deleted after
  `work_ttl_days` without use, or earlier by R-16. The store keeps when each one was last used. Deleting the copies of the other
  machines, on unlinking them, deletes the store too.
- **R-18** On updating, what is installed stays and is used, but does not enter the store: jobs have already written in it.
  The store fills up, and disk is saved, as each copy installs again: when its dependencies change or after `trun prune`. What
  is confirmed by a person (0007, R-22) does not change.

What is seen:

- **R-19** `trun recipe` says, for each recipe, whether it is shared and with how many copies, or why not and the line that
  changes it; or, if it could already be and the copy has its own from before, that it will be the next time it is installed.
  `trun prune --dry-run` and a machine's page name each environment once, with how many copies use it and what
  deleting it would really free. While cloning, the job says "reusing dependencies".

Packages in common, between any projects:

- **R-20** When an environment that was not in the store has been installed, and before it is kept, each of its packages of 256 KB
  or more that is identical to one of the store is swapped in the copy for a clone of it, whatever project it comes from. A
  package is each folder at the top of `node_modules` or `site-packages`, with everything inside it. It is identical if it has the
  same files with the same content, the same links and the same execution permission; its name, its version and the other
  permissions do not count, nor does `__pycache__`, which Python makes again if it does not match. Nothing is compared on cloning.
- **R-21** An environment that is not kept (R-6 to R-8) also uses the packages of the store, because they have been compared, but
  gives none. With `share = false` it neither uses nor gives. If a package cannot be swapped, the one installed stays.
- **R-22** A package that is in several environments counts once (R-15), and deleting one of them announces only what no other
  has. Deleting it takes nothing from the others.

## Criterios de aceptación

- **CA-1** Given two worktrees of a project with the same lockfile, when the second one sends its first job to a machine
  where the first has already installed, then the installer is not run, the job passes and the network is not used. The same if
  each one sends it from a different machine.
- **CA-2** Given a third worktree with one more package in its lockfile, then it installs its own, the store has two
  environments, and the jobs of all three pass, each with its version.
- **CA-3** Given two worktrees with the same lockfile and different `schema.prisma`, and a `postinstall` that is `prisma generate` in a
  folder that git ignores, then the second does not install, its generated code is that of its schema and its tests pass, in
  the first job and in the following ones. The same after changing the lockfile, after installing from scratch and after a
  clean-up of its dependencies. If only the schema of a copy changes, it is generated again without installing; and if generating
  fails, with `|| true` too, it installs its own. If the installation changes a tracked file, it is not kept; and if in the second
  copy git tracks what was generated, it installs its own.
- **CA-4** Given two copies with the same environment, when a job of one changes, deletes and adds files in
  `node_modules`, then the other copy and the store are as they were, and a third copy receives it whole.
- **CA-5** Given a Python environment that comes from the store, then `pytest`, `python -m pytest` and `pip install` run with
  the Python of their own copy, and no text file in its `bin` or `pyvenv.cfg` names another one; also with spaces in the
  path and with an environment made by uv.
- **CA-6** Given two worktrees with different code, then each one's tests see their own, and neither uses the environment of the
  other, with: a Python project installed with `-e .`; a `file:` package that is copied; a link with a whole path to the copy;
  and a workspace whose `prepare` compiles its `dist/`.
- **CA-7** Given a project with a script of its own on installing, then it is not shared; with `share = true` it is; and with
  `share = false`, nothing enters the store or comes from it. A `binding.gyp`, a `postprepare` or a `prisma generate --schema=other`
  do not share without declaring it. Given `share = true`, a `prepare` that compiles `dist/` and a `prisma generate`, two worktrees
  with different schemas have an environment each, and both have their `dist/`.
- **CA-8** Given `NODE_ENV=production npm run build` as the first job of a project, then the `vitest` of another worktree finds
  its tools. Given two Codex sessions, with another `TERM`, another width of window and another `SECRET_KEY` that travels, then they
  share. A change in `patches/`, in `.yarnrc.yml` or in one of `[dependencies] variables` installs again; `NPM_TOKEN=x npm test`
  installs from the private registry if it is named there; and `PATH=<another Node>:$PATH npm test` installs with that Node, in an
  environment apart.
- **CA-9** Given two different projects with the same lockfile, or an order from an earlier version of trun, or a project with
  pnpm or Dart, then nothing is shared and the jobs pass as today.
- **CA-10** Given four jobs of four worktrees that start at once without the environment there, then it is installed once, the
  other three say that they are waiting, and all four pass. If the one installing is cancelled or gets a `kill -9`, another
  installs, once. If it fails, the other three install at the same time. If it hangs, they install in 10 minutes. One that
  waits, if cancelled, ends in under 12 s. A trial that waits does not count it in its 15 minutes.
- **CA-11** Given `kill -9` or a full disk while it is being stored or cloned, then no job uses anything halfway, the next
  one passes, and what was left is deleted when `trund` starts. If the clone comes out with files missing, the job installs.
- **CA-12** Given a recipe that is tried again from scratch, then it is installed, the store is left with the new one, and
  another copy that had a clone passes its tests with the one it had; the total counts both, and goes down when that copy is
  deleted.
- **CA-13** Given a machine that cannot clone, or the store on another disk, then everything of 0007 still holds and the
  machine's page says so.
- **CA-14** Given 10 copies with the same 1 GB environment and a maximum of 10 GB, then nothing is deleted and they count as
  about 1 GB. If a job writes 500 MB in its `node_modules`, even with old dates, as 1.5 GB; and if another runs `npm ci && …`,
  its 1 GB counts whole.
- **CA-15** Given two environments that go over the maximum, then the one unused for longest is deleted with all its clones,
  the code of the copies and what other recipes installed in them stay, and the disk recovers what `trun prune --dry-run`
  said, within 10 % (with uv, that much at most); the same with a whole copy. If a copy of it is in use, only the idle clones go.
- **CA-16** Given a clean-up just when a job is waiting for, storing or cloning that environment, repeated 100 times, then the
  job never runs with it halfway, and neither holds the other up for more than 2 s.
- **CA-17** Given an environment that no copy uses, then it is deleted after `work_ttl_days` since its last use, and not before if
  there is room. Given that the machines are unlinked deleting the copies, then nothing is left in the store.
- **CA-18** Given a machine updated with dependencies installed by the earlier version, then its next jobs do not install
  again, and nothing of that enters the store; and after `trun prune`, the first copy installs and the others clone. Given `vitest &&
  pytest` in one of those copies, where Python has to install again and Node does not, then both pass. Given a workspace whose
  `prepare` is `tsc -b`, installing again leaves its `dist/`; and with Yarn PnP, the second worktree loads its packages.
- **CA-19** Given `trun recipe`, then it says "shared by 3 copies", or the reason it is not with the line that changes it; the
  machine's page shows the environment once, with its copies and its size; and the job that clones says "reusing
  dependencies".
- **CA-20** Given the real caefy on the Mac, with 10 worktrees that send jobs and at least 5 different schemas, then all their
  dependencies take up less than 3 GB, and putting them in a new copy takes less than 8 s. A branch with one more package in its
  lockfile adds less than 500 MB, and comparing and swapping takes less than 10 s.
- **CA-21** Given two different projects that install the same package of 1 MB, also from two machines with different
  permissions, then it counts once and both pass their tests; and if a job of one changes a file of that package, the other one
  and the store do not see it.
- **CA-22** Given two projects with the same package and version, but one with a patch, or with one more file, or with a file that
  can be executed, then it is not swapped. A project that is not shared uses the package of the store and gives none; and with
  `share = false`, it does not use it either.
- **CA-23** Given two environments with packages in common, when one is deleted, then what is announced is only what the other does
  not have, what the disk recovers matches it within 10 %, and the other one passes its tests.

## Diseño

- `internal/store`, new: `Get(key, copy)`, `Put(key, copy, files)`, `List` and `TakeOut`. One folder for each environment,
  `~/.trun/store/<key>/`: `files/`, with the same paths as in the copy, and `card.json` with the project, the paths, how many
  files, its size, when it was last used, the fingerprint of its Prisma files and an `id` of its own for each installation (R-13).
  It is written as `<key>.new` and renamed at the end. `<key>.lock` serves R-11 and R-16: whoever waits asks for it every so
  often, looking at whether the job has been told to stop (`e.stopped`, which does not cancel `ctx`); the clean-up only tries it,
  without waiting, because it holds `d.mu`. Whoever fails leaves it written next to the lock before releasing it: that is how a
  failure is told from a cut-off. Whoever
  swaps a package takes the lock of the environment it comes from, without waiting: if it is taken, it keeps its own.
- `internal/store/packages.go`, new: the packages of an environment and their fingerprint, made with as many threads as cores the job
  has; `card.json` keeps, for each one, its fingerprint, its path and its size. There is no folder of packages apart: a package is
  looked for in the environments of the store, so that deleting one leaves nothing loose. A copy that is not kept has the same list
  in its note, for R-22.
- `internal/system`: `Clone(from, to)`, with `unix.Clonefile` on macOS and "it cannot" elsewhere (R-14). `golang.org/x/sys` is
  already a dependency.
- `internal/remote/install.go`: `installOne` asks the store after `setAside`, which follows R-4, and stores after `noteDown`.
  After cloning it writes `installed` and, if needed, runs the script of R-9 with `step`. The installation has its own list of
  variables, apart from `e.env`. `TakeOut` also accepts `store`.
- The note of each copy (`dependencies.json`) keeps its `fingerprint` as it is, and gains, for each recipe, `inputs` (what R-2
  adds), `left` (every path), `prisma` (the fingerprint of its files, apart), `store` (the `id`) and `cloned` (when). A note without `inputs` is from the earlier version, and
  is good (R-18). What a
  copy has written is what has a `ctime` later than `cloned`: uv and tar bring old modification dates.
- `internal/remote/shareable.go`, new: R-6 to R-10, with the reason in one line, tested with sample folders and no network.
- `remote.Order` gains `project`, `share` and the variables of the installation: additive, an earlier version ignores them.
  `.trun.toml` gains `share` and `variables` in `[dependencies]`.
- `internal/daemon/cleanup.go`: what is deleted is no longer the dependencies of a copy but a group: an environment and its
  clones, or those of a copy that does not share. `tooMany` goes over groups, and of one in use it takes the idle clones.
- `internal/daemon/guests.go`: `deleteCopies` also removes `store`. `internal/daemon/trials.go`: the time of a trial does not count what it
  waits for another.
- Documents: `docs/SPEC.md` 1.6 (RF-43, RF-95, RF-102, 6.1, 6.4, 10.6) before the code; `docs/cases.md`; an ADR, "Environments are cloned,
  whole and one by one", with the warning of `clonefile`; 0003 (R-13) and 0007 (R-8, R-10, R-12, R-20, CA-7 and D-7) pointing here.

## Plan de pruebas

The `e2e` ones use a false installer that notes down each time it runs. The automatic run is on Linux, which does not clone:
there, `TRUN_TEST_CLONE=copy` puts an ordinary copy in the place of the clone, so that all the rules are tested. What depends on
the real clone (CA-4, CA-14, CA-15, CA-20 and CA-23) is also run on the Mac before closing, and its output is stored in `docs/results/`.

| CA | Test |
|---|---|
| CA-1, CA-2, CA-3, CA-8, CA-9, CA-10 | `e2e/shared_test.go` and `internal/remote/shared_test.go` (the other machine, the turns, the versions) |
| CA-4, CA-11, CA-12, CA-13 | `internal/store/store_test.go` and `internal/remote/shared_test.go` |
| CA-5, CA-18 | `internal/remote/shared_test.go` and, with the real pip and uv, `e2e/real_test.go` |
| CA-6, CA-7 | `internal/remote/shareable_test.go` and `e2e/shared_test.go`; the workspace, with the real npm, `e2e/real_test.go` |
| CA-14, CA-15, CA-16, CA-17 | `internal/daemon/environments_test.go` |
| CA-18, after `trun prune` | `e2e/shared_test.go` |
| CA-21, CA-22, CA-23 | `internal/store/packages_test.go` and `internal/daemon/environments_test.go` |
| CA-10, a trial that waits | `internal/daemon/environments_test.go` |
| CA-19 | `internal/cli/recipe_test.go`, `e2e/shared_test.go` and, with the page of CA-13, `e2e/browser_ready_test.go` |
| CA-20 | manual: the real caefy on the Mac, with `du`, `df` and the times of `trun stats`, stored in `docs/results/` |

## Impacto

- **Disk:** on the Mac, the `node_modules` of today's copies would go from 18.1 to about 4 GB, once each one has installed again
  (R-18): it is not noticed on the day it is updated. `trun prune`, which only you can run, brings it forward.
- **Time:** the first job of each new worktree saves the installation if another one has already done it. Installing an environment
  that was not there takes up to 7 s more with caefy, the largest, to compare and swap its packages.
- **Between apps:** from 50 to 80 MB for each one; between two lockfiles of caefy, 1.2 GB of 1.6.
- **It changes how it installs today**, also in what is not shared: the variables of the command and those of `[copy] variables` no
  longer reach the installation (R-2). Whoever needs one, such as a token, names it in `[dependencies] variables`.
- **By project:** caefy and multitienda share without writing anything. voltia needs `share = true` for its frontend, because its
  `prepare` runs a script of its own; written there, it holds from the next time it installs.
- **Risk:** an installation that reads something trun does not see. Until now the damage stayed in one copy; now it would reach
  the other worktrees. R-6 to R-10 narrow it: in doubt, it is not shared.
- **Data that already exists:** nothing is deleted or moved on updating. Going back to the earlier version works: it ignores the
  store, which would have to be deleted by hand.
- **Between versions:** the machine that installs is the one that shares, but the one that launches has to be updated too (R-10).

## Preguntas abiertas

None.

## Decisiones

- **D-1** (al escribirla, delicada) Do all of them point to the same folder, or does each one have a clone? → A clone, which takes up almost nothing (R-5).
  - Por qué: Vite, Prisma and others write inside `node_modules`. With a single folder, one job would break the others halfway.
  - Otras opciones: B) a link to the same folder: it saves 1 s and 23 MB for each copy.
- **D-2** (la persona) Are dependencies shared between different apps too? → Yes, package by package and by their content (R-20 to R-22).
  - Por qué: "yes, share between different apps too". It drags along R-15 and R-19, which now count each package once.
  - Otras opciones: B) only between the worktrees of each app, as was proposed.
- **D-3** (la persona) Do your own worktrees reuse them too, those of `~/Documents/projects`? → In the next delivery, with a spec of its own.
  - Por qué: "as you see best". There trun would write in your folders for the first time (0007, D-12), and it needs this store first.
  - Otras opciones: B) adding it to this delivery.
- **D-4** (la persona) And on the Ubuntu? → It goes on installing in each copy (R-14).
  - Por qué: "as you see best". Its usual disk, ext4, cannot clone. The alternative, hard links, shares the file itself: a job that rewrites one changes it for all.
  - Otras opciones: B) hard links, as pnpm does; C) a disk with Btrfs or XFS for `~/.trun`, and cloning there file by file.
- **D-5** (ronda 1, delicada) What if a project runs scripts of its own on installing? → It is not shared, unless they are known or you declare it (R-8).
  - Por qué: checked: a worktree received the `dist/` compiled with the code of another, and its tests would have passed with it.
  - Otras opciones: B) sharing them always; C) never, not even caefy, which runs `prisma generate`.
- **D-11** (ronda 2) And the code Prisma generates, if each branch has its own schema? → Each copy makes its own over the shared dependencies (R-9).
  - Por qué: your 10 copies of caefy have 7 different schemas: without this, they would hardly share. It takes 1.7 s.
  - Otras opciones: B) one whole environment for each schema.
- **D-6** (ronda 1) What if several worktrees need the same thing at once and it is not there? → One installs and the others wait; if it fails, they all install at once (R-11).
  - Por qué: installing it four times takes longer. And if it fails, waiting in turn would add up all the failures.
  - Otras opciones: B) each one installs, and the first to finish keeps it.
- **D-7** (al escribirla, delicada) What does the clean-up delete? → The least used environment, with all its clones (R-16).
  - Por qué: deleting the clone of a single copy frees almost nothing.
  - Otras opciones: B) copy by copy, as today.
- **D-8** (ronda 1) Do the variables of the command and of the session reach the installation? → No longer, except `PATH`, the language and those you name for installing (R-2).
  - Por qué: `NODE_ENV=production` makes npm leave out the test tools, and every worktree would receive it like that. And each Codex session carries a number of its own: none would share.
  - Otras opciones: B) that they reach it and make it another environment.
- **D-9** (ronda 1) Why not pnpm or Dart? → They already have their own store, and pnpm writes the path of the copy inside (R-10).
  - Por qué: there is hardly anything to gain.
  - Otras opciones: B) correcting those paths too.
- **D-10** (ronda 1, delicada) Is `clonefile` used although Apple advises against it for folders? → Yes, counting the files afterwards and installing if it fails (R-12).
  - Por qué: going file by file takes 12.7 s, twice as long as installing.
  - Otras opciones: B) file by file: the same disk, without saving time.
- **D-12** (al escribirla) When is one package the same as another? → When their files are identical, not when they have the same name and version (R-20).
  - Por qué: a patch or an installation script may have changed one, and an app would run with that of another.
  - Otras opciones: B) by name and version, without comparing: it saves from 4 to 5 s in caefy each time a new environment is installed.
- **D-13** (al programar) How long may `trun prune` take to answer? → Up to 3 minutes, saying what it is doing, and what it has measured is not lost if it is cut off.
  - Por qué: with ten copies of caefy it did not answer in the 20 s it had, and each time it began again.
  - Otras opciones: B) answering with what was known at the last look, which may be 10 minutes old.

## Solución

- **The store.** `internal/store/store.go`: `Keep` clones a copy's installation into the store, `Env.Give` puts it in another
  copy and says what it could not undo, `Lock` gives the turn, and `Tidy` deletes what was left halfway. Beside each
  environment there may be `<key>.failed` (R-11: whoever waited installs its own at once) and `<key>.apart` (why it is only good
  for its own copy, so that the next one does not wait for nothing; it is forgotten after 30 days).
- **By package.** `packages.go`: the fingerprint of each one and `Swap`. A package that was swapped keeps, in `Same`, the
  identity of the one it comes from: two with the same `Same` are the same bytes of the disk, and count once (R-22).
- **What can be shared.** `internal/remote/shareable.go`, with no network, over the files git tracks. `trun recipe` uses it
  too, here, to say why not.
- **The job.** `internal/remote/shared.go` decides between what the copy has, cloning, waiting and installing;
  `install.go` keeps installing as before, and its note says what each recipe left.
- **The clean-up.** `internal/daemon/environments.go` puts together the notes of the copies and the store, with no disk of
  its own, and `cleanup.go` deletes by environment.
- **What is seen.** The query `shared` answers `trun recipe`; `installed.js`, the machine's page.

## Resultado

Programmed, not closed: the harness does not recognise the tests in Go (told in 0002).

- **With the real caefy** (CA-4, CA-15, CA-20 and CA-23): [docs/results/0012-shared-dependencies.md](../results/0012-shared-dependencies.md). Ten worktrees take up 1.7 GB
  instead of 13, and a new copy has its dependencies in 5 s instead of 17.
- **With the real tools** (pip, uv, npm, pytest, Django and Vitest), on the Mac: `e2e/real_test.go` passes.
- **On the Ubuntu,** joined with 0008 to 0011: `scripts/test-on.sh` passes, with the e2e in groups. There each copy installs its own
  (D-4). A test needed the `npm` of the machine, and no longer does.

## Registro del ciclo

| Fecha | Fase | Resultado |
|---|---|---|
| 2026-12-29 | análisis | Cloning a whole folder takes 1 s and 23 MB, not from 4 to 16 s: D-7 of 0007 no longer holds. What is installed also generates files outside `node_modules` (caefy) and Python keeps its path inside |
| 2026-12-29 | especificación | 17 rules and 18 criteria. Sharing by package, the person's folders and Linux are left out |
| 2026-12-29 | ronda 1 | 4 serious, 7 important and 3 minor, all accepted: a worktree could receive code compiled in another, what is generated outside `node_modules` was lost, and `NODE_ENV` left everyone without test tools. It is now shared by project |
| 2026-12-29 | ronda 2 | 3 serious, 5 important and 3 minor, all accepted: with its 7 schemas caefy would hardly share, neither would two Codex sessions, and it was not known what each installation had left. Because of the serious ones there is a third |
| 2026-12-29 | ronda 3 | 2 serious, 3 important and 3 minor, all accepted; the approach does not change. Setting aside what is generated without its cache left a workspace uncompiled, and Prisma run again left out what other scripts compile. `depends_on` is taken out: no project of today needs it |
| 2026-12-29 | aprobación | Joaquín, on being asked for the OK or which of three points to change: "yes, share between different apps too. 2- as you see best. 3- as you see best". D-2 changes and adds R-20 to R-22 and CA-21 to CA-23 |
| 2026-12-29 | especificación | Measured with the real environments before writing R-20: by content, two apps have from 46 to 80 MB in common, and two lockfiles of caefy, 1.2 GB |
| 2026-12-30 | programación | With a test for each criterion that does not need the real caefy. Two rules come from measuring it: 3 minutes to answer `trun prune`, and 400 bytes for each file of a clone |
| 2026-12-30 | revisión 1 | Two reviewers, 21 findings, 3 of them serious, all corrected with tests |
| 2026-12-30 | revisión 2 | Two reviewers, 28 findings, 1 serious, all corrected with tests: with `install` in the configuration, a copy could run the Python of another |
| 2026-12-30 | revisión 3 | One reviewer, 11 findings, 3 serious, all corrected with tests: a job could run without files of git, updating trun installed everything again, and code generated from the schema of another branch was left. It was the last of the three rounds: these corrections have their tests, but nobody else has reviewed them |
| 2026-12-30 | puerta | `harness gate feature`, on the Mac: 16 of 16 green |
| 2026-12-30 | unión | It was 0008 until it met `feat/more-capacity`, made on the Ubuntu at the same time, which brings 0008 to 0011. Eight conflicts; an installation is not touched if the Flutter it asks for is missing (0008, R-4) |
| 2026-12-30 | puerta | Again on the joined branch, `harness gate feature` on the Mac: 16 of 16 green |
