# trun — Functional and technical specification v1

Version 1.5.1 · 29/12/2026 · Joaquín

> This file is the original since 1.3. Version 1.2 is at https://claude.ai/artifact/FcmqK1GLuEUazTgT43Q2vr

## 1. Purpose, scope and principles

trun is a local broker for heavy jobs: every test, build or script that uses a lot of CPU goes through a single point that decides when it runs and on which of your machines, so that the CPU of each one stays below 90 % and agents do not get in each other's way.

This document is the only reference for version 1. Every requirement has an identifier (RF-xx, RNF-xx, P-xx) and an acceptance criterion; a change of scope only counts if it is recorded in 10.6.

### 1.1 Problem

- Several code agents (Claude Code, Codex) launch test suites at once on one machine, and each runner uses every core by default: the CPU is saturated and the machine is no good for anything else.
- There are other machines switched on, with any system, whose capacity goes unused.

### 1.2 Goals

1. Keep the total CPU of the work machine below 90 % while heavy jobs run.
2. Centralise the running of heavy tests, builds and scripts of Python, TypeScript/Next.js and Flutter in a single point of control.
3. Share the work out among all the linked machines, in the order the person chooses, and carry on locally when there is no other one.
4. Make agents use trun without depending on them remembering it.
5. Offer a graphical interface to see and control in real time what runs, where and why.
6. Be generic: adding another machine, whatever its system, must not need code changes or make the person think about its system.

### 1.3 Platforms

To the person, all machines are the same. Inside:

- macOS 14 or later on Apple Silicon, and Ubuntu 22.04 or later: in v1, both send and receive jobs.
- Windows: in v1, right after the previous ones (milestone H2b), when there is a machine to test it on.

### 1.4 Non-negotiable principles

1. **Transparent to the agent:** `trun <command>` behaves like `<command>`: same output and same exit code, except that it waits its turn.
2. **Never block forever:** if trun fails or the daemon does not answer, the job runs locally with low priority and a notice is given.
3. **Shared out by cores and CPU, not by "free machine":** several jobs share a machine according to the cores granted.
4. **Always protect the user's machine:** every local job is launched with low operating system priority.
5. **Do not touch the user's repository:** no branches, no index, no stash, no visible commits, no GitHub.
6. **Equal machines:** the same package on all of them; any of them can send and receive jobs, and the person sets the order.
7. **A single source of truth:** the CLI, the panel and the menu bar icon show the same state, which comes from the daemon's API.

## 2. Glossary

| Term | Definition |
| --- | --- |
| Job | One run of a heavy command that goes through trun (a test, a build, a script). It has an id, a profile, cores requested and granted, a machine, a state and a result. |
| Compound job | A job split into pieces (shards) with a common result (v2, 4.12). |
| Profile | A rule that recognises a kind of command and sets its default cores, whether it can go to another machine, its outputs and its local fallback policy. The base ones are in 6.3. |
| Runner | The tool that runs the job: pytest, Vitest, Jest, Playwright, flutter test, dart test, next build, tsc. |
| Machine (node) | A computer with trun installed, with any system. |
| Group | The machines linked to each other. They share the order, the names and the settings. |
| Order | The list of machines the person puts in order (RF-47). |
| Channel | The encrypted connection of trun's own between two linked machines, over the Wi-Fi or over Tailscale. |
| Coordinator | The `trund` of the machine where a job is born. It decides where it runs. |
| Worker | A node that runs jobs from others. |
| trun | The command (client). |
| trund | The service (daemon). One per machine (3.1). |
| Admission | The decision to let a job in the queue start. |
| Core budget | Cores of each machine for trun's jobs (RF-13). |
| Hysteresis | A rule with two CPU thresholds to stop admitting jobs and to start again (RF-15). |
| Lease | A reservation of cores for a job. It lasts as long as the connection of whoever launches it. |
| Snapshot | A copy of the work tree as a git object in a store of trun's own (RF-35). |
| Remote work directory | A persistent copy of a repo on the worker, one per origin machine and folder: `~/.trun/work/<machine>-<fingerprint>/<repo>@<worktree>-<fingerprint>`. |
| Local fallback | Running a job where it was launched (RF-52, RF-53). |
| Recipe | What a project needs to run on another machine: versions, steps, variables and check (RF-39). |
| Hook | Claude Code's `PreToolUse` (RF-58). |
| Watchdog | The function of `trund` that detects heavy processes that did not go through trun (RF-69). |
| Capabilities | What a machine announces it has: OS, architecture and tools (python, node, flutter, docker, ios…). |

## 3. Architecture

Each machine runs the same package: the `trun` command and the `trund` service.

### 3.1 Components and deployment

```mermaid
flowchart LR
  subgraph MAC["Machine where it is launched (coordinator)"]
    A1["Agents + hook"] --> T1["trun (command)"] --> D1["trund (service)<br/>admission, queue, CPU, leases<br/>watchdog, history, API 127.0.0.1:7878"]
    P1["Web panel + menu bar"] --> D1
  end
  subgraph LNX["Another machine of the group (worker)"]
    A2["Agents + hook (optional)"]
    D2["trund (service)<br/>its own admission and limits"] --> W2["Mirrors and directories<br/>~/.trun/work/machine/repo@worktree"]
  end
  D1 -. "encrypted channel :7879" .- D2
```

The dashed line is the only connection between machines: trun's own channel (7.4). Either of the two can open it.

| Component | Responsibility | Requirements |
| --- | --- | --- |
| Agents' hook | Blocks heavy commands without trun and suggests the corrected command. | RF-58 to RF-62 |
| `trun` (command) | Classifies the command, asks for a turn, reads the project to copy it, launches, writes its outputs and returns output, exit code and summary. | RF-01 to RF-33, RF-63 to RF-68 |
| `trund` (service) | Admission, queue, choice of machine, transport of the copy, environments, watchdog, history, API and panel. | RF-13 to RF-23, RF-35 to RF-57, RF-69 to RF-76 |
| Channel between machines | Inside `trund`: checks the other one's key, receives jobs and returns the output. | RF-36, RF-41, 7.4 |
| Web panel | Graphical interface served by `trund` at `127.0.0.1:7878`. | Section 8 |
| Menu bar icon | Summary in the macOS menu bar (SwiftBar or xbar in v1). | P-03 |
| Store | `~/.trun/`: configuration, SQLite history, logs, mirrors and work directories. | 6.1 |

### 3.2 Flow of a job

```mermaid
flowchart TD
  C["Heavy command (test, build, script)"] --> P["Classify profile"] --> AD["Admit and choose machine<br/>free cores, CPU, heartbeat, capabilities"]
  AD -- "no other one can, or short job" --> L["Local: nice / taskpolicy -b, workers adjusted"]
  AD -- "the first of your order with room" --> R["Remote: git snapshot + dependencies"] --> S["Run there (limits, local paths)"]
  S -. "if it is cut off: another machine, and then locally" .-> AD
  L --> RES["Result to the agent: same output, exit code and summary"]
  S --> RES
```

If a machine is cut off halfway through a job, RF-53 applies.

### 3.3 Admission rule

The coordinator evaluates it every 0.5 s and each time a job arrives or ends, for the first job in the queue that can move:

1. It discards the machines that are offline, with "Use" off, with another version of trun, without the capabilities the job requires or marked for that project (RF-93).
2. It discards the ones already running a job of the same project that uses the same thing (RF-18), and the ones that do not have its environment (RF-102). On different machines they do not wait for each other.
3. It discards the ones whose CPU is held back (above `cpu_high` and not yet below `cpu_low`), unless they are running nothing: then they admit one with 1 core. With little memory, the same, without lowering the cores (RF-101).
4. It discards the ones without at least 1 free core in their budget. If the chosen one has admitted something less than `admit_spacing_s` ago, it is waited for; the job does not skip to another one.
5. It chooses according to RF-47 and asks the chosen one for `min(requested, free)` cores. Each machine decides about itself: if it says no, the next one is tried.
6. If none is left, the job stays queued with its reason in sight, without holding up the ones behind it that fit on machines that are no good for it.

## 4. Functional requirements

There are 102 requirements: 91 belong to v1 (RF-76 only in part), 9 to v2 and 2 are retired. Each one can be verified with the criteria of section 9. "Must" means mandatory in the version shown.

### 4.1 Client and execution

| ID | Requirement | Version |
| --- | --- | --- |
| RF-01 | `trun [options] [VAR=value…] <command>` must run the command in the current directory and return its standard output and error live, without altering them; those of a test or a build without a terminal, when it ends (0006). | v1 |
| RF-02 | trun's exit code must be the command's. If the command dies from a signal N, it must return 128+N. | v1 |
| RF-03 | While it waits its turn, trun must print on stderr its position in the queue, the jobs running, the CPU and the reason for the wait, at most once every 15 s or when the position changes. | v1 |
| RF-04 | On starting, trun must print a line `[trun] ▶` with profile, machine, cores, OS limit, time waited and the final command if it differs from the original. | v1 |
| RF-05 | `--timeout S` must terminate the whole process tree once it goes over S seconds (SIGTERM, and SIGKILL after 10 s) and return 124. | v1 |
| RF-06 | `--max-wait S` must leave the queue after S seconds and return 75 with a message that says to try again. | v1 |
| RF-07 | `--cores N` must ask for N cores instead of the profile's, limited to the machine's budget. | v1 |
| RF-08 | `--local` must force running locally, `--host <name>` on a given machine, and `--no-rewrite` must turn off the adjustment of flags. An agent gives the reason with `--reason`, which stays in the history. Without it, the hook blocks it (RF-58); with no hook, as in a script, if it could go to another machine a notice is given (`LOCAL_FORCED`) and it runs all the same. | v1 |
| RF-09 | `--dry-run` must show machine, cores, final command, OS limit and the reason for the decision, without running anything. | v1 |
| RF-10 | Ctrl-C, SIGTERM and SIGHUP on trun must reach the command and all its descendants, locally and remotely. | v1 |
| RF-11 | If the local daemon does not answer within 3 s, trun must start it. If it still does not answer, it must run locally with low priority and give a notice. | v1 |
| RF-12 | A trun launched inside a job that is already admitted (for example, `npm test` calling `trun pytest`) must not queue again. | v1 |

### 4.2 Admission and queue

| ID | Requirement | Version |
| --- | --- | --- |
| RF-13 | Each machine must have a core budget for trun, by default `floor(logical cores × 0.75)` and configurable as a fraction or a number. | v1 |
| RF-14 | A job must only be admitted if there are free cores left in the budget. It gets what it asked for or what is left free, whichever is less. | v1 |
| RF-15 | Admission must use hysteresis on the total CPU: do not admit above `cpu_high` (85 %) and admit again below `cpu_low` (70 %). | v1 |
| RF-16 | Between two admissions on the same machine at least `admit_spacing_s` seconds (1.5 s) must pass, so that the CPU measurement reflects the previous job. | v1 |
| RF-17 | If the CPU is above the threshold but no job is running, one must be admitted with 1 core, so that the queue does not stop altogether. | v1 |
| RF-18 | On one machine, two jobs of the same project must not run at once if they use the same thing: Vitest, Jest, pytest, Flutter and `tsc` use nothing in common; Django, Playwright, builds, scripts and anything unknown go one at a time. It must be possible to change it per project, with `uses` or to one, "per worktree" or N. They are the same project if they share `[project] name` or, without it, `origin`. Detail in `docs/specs/0006-lock-by-resource.md`. | v1 |
| RF-19 | The queue of each machine must be FIFO. A job that waits must not keep back others that fit on machines that are no good for it, nor those of other projects. | v1 |
| RF-20 | If a client disappears (process dead, connection closed), its lease must be released in less than 2 s locally. | v1 |
| RF-99 | When `trund` restarts, the jobs under way go on and are counted again. Until all of them are back, or 5 s pass, no new one is admitted, not from another machine either. | v1 |
| RF-21 | It must be possible to pause and resume the queue. While paused, the jobs under way finish and no new ones are admitted. | v1 |
| RF-22 | It must be possible to cancel a job that is queued or running, and to bump a job up the queue. | v1 |
| RF-23 | It must be possible to change the budget and the thresholds live, without restarting the daemon. | v1 |

### 4.3 Operating system limits and adjustment of runners

| ID | Requirement | Version |
| --- | --- | --- |
| RF-24 | On macOS, every local job must be launched with `nice -n 10`. If it starts with the CPU over `mac_background_above` (60 %), it stays on the E-cores until the CPU goes down; then it gets all the cores back, one job at a time. The policy must be configurable: auto, background (always on the E-cores), nice or none. | v1 |
| RF-25 | On Linux, every job must be launched inside `systemd-run --user --scope` with `CPUQuota = cores × 100 %` and `CPUWeight = 20`. If systemd is not available, with nice. | v1 |
| RF-26 | trun must adjust the workers to the number of cores granted: pytest `-n N` and Django `--parallel N` (if they already use them), Jest `--maxWorkers=N`, Vitest `--maxWorkers=N`, Playwright `--workers=N`, Flutter and Dart `--concurrency=N`. | v1 |
| RF-27 | trun must export `TRUN_CORES=N`, `PYTEST_XDIST_AUTO_NUM_WORKERS=N`, `DJANGO_TEST_PROCESSES=N` and, unless it is turned off, `OMP_NUM_THREADS`, `MKL_NUM_THREADS`, `OPENBLAS_NUM_THREADS`, `NUMEXPR_NUM_THREADS` and `VECLIB_MAXIMUM_THREADS` set to 1. | v1 |
| RF-28 | What comes after `--` in the command must not be modified. | v1 |

### 4.4 Profiles and classification

| ID | Requirement | Version |
| --- | --- | --- |
| RF-29 | trun must recognise the real runner even if it comes after `VAR=x`, `env`, `time`, `nice`, `timeout`, `npx`, `pnpm exec`, `uv run`, `poetry run` or `python -m`. | v1 |
| RF-30 | It must include the base profiles `test`, `build` and `script`, and the profile `interactive` (development servers, watch, simulators), which never goes to another machine. | v1 |
| RF-31 | Each profile must define patterns, default cores, whether it can go to another machine, required capabilities, local fallback policy and outputs. | v1 |
| RF-32 | It must be possible to extend or override the profiles in the global configuration and in each repo's `.trun.toml`. | v1 |
| RF-33 | It must be possible to define named tasks in `.trun.toml` (`trun test`, `trun e2e -- tests/auth`), with an `{args}` placeholder and a summary. `trun tasks` lists them. | v1 |
| RF-34 | `docker` profile: `docker build` on another machine, over the channel. | v2 |

### 4.5 Remote execution and synchronisation

| ID | Requirement | Version |
| --- | --- | --- |
| RF-35 | To run on another machine, trun must create, when the job starts, a snapshot of the work tree (including uncommitted changes and new files that are not ignored), without modifying the user's branch, index, stash or `.git` folder. | v1 |
| RF-36 | The snapshot must be sent over the channel to a mirror repo on the other machine, only with the differences and without the commit history. It must never be sent to GitHub or to any remote of the user's. | v1 |
| RF-37 | The other machine must keep a persistent work directory per origin machine and folder, and leave the snapshot in it, with nothing left over from the previous job. If the project uses git, there it must be a disposable repository of its own, with the same files and no commit at all. | v1 |
| RF-38 | The worker must keep the directories that only exist on it (`.venv`, `node_modules`, `.dart_tool`, caches). | v1 |
| RF-39 | The environment of a project on another machine must come from the recipe of the one that launches: its lockfiles or requirements, compared with what works on it, and what is declared. If it changes, it is installed first. npm, in the exact version `package.json` pins; Python, in the same one as here. Detail in `docs/specs/0007-ready-environments.md`. | v1 |
| RF-40 | The directories of two different origins (machine, path or worktree) must never coincide or mix. | v1 |
| RF-41 | The output of the remote job must arrive over the channel, with stdout and stderr separate and live, except for what RF-01 says, and the exit code must be the command's. | v1 |
| RF-42 | In the output, the absolute paths of the remote directory must be rewritten to the equivalent local ones; in the command, those of the project, to the remote ones. | v1 |
| RF-43 | `trun prune` and a clean-up every `every_days` days (1) must delete the copies of worktrees that were deleted or not used in `work_ttl_days` (30) and, above `deps_max_gb` (10), the least used dependencies. Never what is in use. | v1 |
| RF-44 | A folder that is not a git repo must be copied with the same mechanism, with its index outside it and default exclusions (`node_modules`, `.venv`, caches and the `.env*` files except `.env.example`). The home folder and those over 500 MB are not copied. | v1 |
| RF-45 | At the end, pass or fail, the files in `outputs` and the ones the command names (`--junitxml`, coverage) must come back, without overwriting what git tracks or what changes here in the meantime; the others that change are named. Of what is declared, what was created or changed comes back, without deleting anything; what is known replaces the whole folder. A build or a script without known outputs, or a build with an ignored and undeclared `.env`, must not go to another machine. | v1 |

### 4.6 Choice of machine and local fallback

| ID | Requirement | Version |
| --- | --- | --- |
| RF-46 | The coordinator must discard the machines without the required capabilities: those in `requires`, those of the runner and the lockfile, and macOS for what only exists there (`xcodebuild`, iOS builds). | v1 |
| RF-47 | With "In my order" it must choose the first one on the list that can give all the cores requested and, if none can, the first one with any free. With "To the most idle one", the one that has the most. A job that usually takes less than `local_preference_s` (20 s) stays where it is launched, if there is room. | v1 |
| RF-48 | trun must choose the network between two machines on its own: the local network if it answers, and Tailscale only if it does not. Both are tried at once, with a margin of 500 ms to open the port and 2 s to validate the local one, and it goes back to the local one in less than 40 s. Addresses are discovered on their own, and it is enough for one of the two to be able to open the connection. | v1 |
| RF-49 | Jobs must run with the environment of the person's terminal on each machine, which `trund` reads on starting and every hour, with the project's tools (`.venv/bin`, `node_modules/.bin`) in front. | v1 |
| RF-50 | Machines must send each other heartbeats every 5 s. A machine without a heartbeat for 15 s must be marked as down and left out of the choice. | v1 |
| RF-51 | The room a machine gives to a job from another must last as long as the connection that asked for it, and be released 20 s at most after losing it. | v1 |
| RF-52 | If no other machine can take the job and the policy allows it, it must run where it was launched, and say so. | v1 |
| RF-53 | If the connection is cut off halfway through a remote job, trun must relaunch it once on the next machine with room and, if it is cut off again, where it was launched, saying so in the output and in the panel. A script is not repeated unless its profile allows it. | v1 |
| RF-54 | The local fallback policy must be configurable per profile or project: `allow` (by default), `forbid` (never where it was launched; once the wait of RF-55 is over, 75) or `warn` (run and mark as "not equivalent" what came back because no other one could). | v1 |
| RF-55 | While a job waits, it must be said which jobs or which machine hold it up. The only machine that can, if it takes no jobs right now (offline, "Use" off, another version or low on disk), is waited for `machine_wait_s` (600 s) at most. | v1 |
| RF-56 | `trun unlock <machine>` must release the room given or requested between the two whose job no longer exists. | v1 |
| RF-57 | Retired in 1.4: every machine has `trund`. | — |

### 4.7 Integration with agents

| ID | Requirement | Version |
| --- | --- | --- |
| RF-58 | `trun hook` must work as a `PreToolUse` hook of Claude Code. If a Bash command contains a segment of a heavy profile without `trun`, it must block it (exit 2) and return on stderr the corrected command with `trun` in front, and that trun chooses the machine: without `--local` or `--host`. It also blocks `trun --local` without `--reason` (RF-08). | v1 |
| RF-59 | The hook must parse compound commands (`&&`, `\|\|`, `;`, `\|`, line breaks, subshells) and not mistake `2>&1` for a separator. | v1 |
| RF-60 | `trun setup` must install the hook in the `settings.json` of each Claude Code folder (`~/.claude` and the one in `CLAUDE_CONFIG_DIR`) without deleting other hooks, with a backup, and optionally extend Claude Code's Bash timeouts. | v1 |
| RF-61 | trun must provide a block of instructions for `CLAUDE.md` and `AGENTS.md` (Codex and other agents) that asks for trun to be used for heavy tests, builds and scripts. | v1 |
| RF-62 | Packaging as a Claude Code plugin: hook, instructions skill and `/trun:setup` command. | v2 |

### 4.8 Output for agents

| ID | Requirement | Version |
| --- | --- | --- |
| RF-63 | At the end, trun must print a summary line `[trun] ■` with exit code, duration, machine and, if the runner is known, passed, failed and skipped. | v1 |
| RF-64 | It must parse the output of pytest, Django, Vitest and Jest to get the counts and the list of failures with file, line and message (already with local paths). | v1 |
| RF-65 | If the runner did not run any test, the summary must say so explicitly ("0 tests run"), even if the exit code is 0. | v1 |
| RF-66 | With `--json` or `TRUN_FORMAT=json`, trun must emit JSON events on stderr per phase (queue, admission, synchronisation, dependencies, run, result) without altering the command's output. | v1 |
| RF-67 | trun's own errors must carry a stable code and a suggestion to fix them (section 7.5). | v1 |
| RF-68 | Parsers for Playwright, flutter test and dart test. | v2 |

### 4.9 Watchdog for heavy processes

| ID | Requirement | Version |
| --- | --- | --- |
| RF-69 | `trund` must detect processes that did not go through trun and go over `watch_cpu_pct` (200 %) for `watch_seconds` (60 s), leaving out those on an allow list (browser, editor, Camtasia, trund itself…). | v1 |
| RF-70 | The processes detected must have their priority lowered (taskpolicy -b on Mac; renice on Linux) and be shown in the panel. It must be possible to undo it. | v1 |
| RF-71 | From the panel, it must be possible to turn a detected process into a profile rule in one click, so that next time it goes through trun. | v2 |

### 4.10 Observability and history

| ID | Requirement | Version |
| --- | --- | --- |
| RF-72 | Each finished job must be stored in a SQLite history with: id, origin (agent, terminal, panel, watchdog), repo, worktree, profile, runner, original and final command, machine, cores, times of queue, synchronisation and run, exit code, test results and whether there was a local fallback. | v1 |
| RF-73 | The full output of each job must be stored in `~/.trun/logs/` for `log_ttl_days` (7) and be available from the CLI and the panel. | v1 |
| RF-74 | `trun status [--json]`, `trun stats` and `trun logs <id>` must show the state, the statistics (RF-100) and the output of a job. | v1 |
| RF-75 | `trun top` must show in the terminal a live view of machines, what is running and the queue. | v1 |
| RF-76 | RAM, disk and network metrics per machine in the API and in the panel; GPU when there is one. | v1 (RAM and disk), v2 (network and GPU) |

### 4.11 Installation and management of machines

| ID | Requirement | Version |
| --- | --- | --- |
| RF-77 | `trun setup` must create the configuration, register `trund` as a service (launchd on macOS, `systemd --user` on Linux) and start it. | v1 |
| RF-78 | Retired in 1.4: RF-86 and RF-87 replace it. | — |
| RF-79 | `trun doctor` must check the platform, P-cores and E-cores, taskpolicy or systemd, git, Tailscale, the port of the channel, the connection with each machine, the PATH, the capabilities and the hook. It must return 1 only if something prevents running. | v1 |
| RF-80 | `trun drain <machine>` and the "Use" switch must stop sending it new jobs without cancelling the ones it has. A machine like that can go on sending its own. | v1 |
| RF-81 | `trun provision` must compare the required capabilities with those of each machine and offer to install what is missing, asking for confirmation. | v2 |
| RF-82 | Self-update from the internet (`trun update`) and completion for zsh, bash and fish. | v2 |
| RF-86 | `trun link` must list the machines of the same Tailscale account and link the ticked ones with a single confirmation. It is linked once and all those of the group know each other. Detail in `docs/specs/0002-link-machines.md`. | v1 |
| RF-87 | `trun unlink <machine>` must remove it from all of them, and an unlinked machine must not be able to send jobs over any network to any that already knows; the removal wins over any other change. The newly linked one must be able to undo it with "It wasn't me". | v1 |
| RF-88 | Only a person can link, accept, undo and unlink, in a terminal or in the panel, never an agent. The same goes for updating another machine, deleting copies, confirming the clean-up, closing notices and putting the hook on others. | v1 |
| RF-89 | Each remote job, `status`, `top` and the panel must say which network is used: `local Wi-Fi` or `Tailscale`. | v1 |
| RF-90 | A machine with trun must give a line to install it on another, only over Tailscale and to machines of the same account. | v1 |
| RF-91 | `trun` without arguments must open a menu if a person runs it in a terminal; with an agent or without a terminal, the help and exit 2. | v1 |
| RF-92 | With different versions of trun, jobs must not be sent; a person must be able to update the older one from the newer one. | v1 |
| RF-93 | The first time a test or a build fails on a machine where that command has never passed, trun must repeat it where it was launched. That result counts and, if it is better, the machine does not get that command for 24 hours, or until "Try again". A green one without tests, or with more skipped than the last time it was checked, is checked all the same. Detail in 0003 and 0007. | v1 |
| RF-94 | What would go wrong on another machine must stay where it is launched: data on standard input, paths outside the project, commands that rewrite files or look at the git history, projects with submodules, the home folder and what uses a variable of `stay_here`. | v1 |
| RF-95 | What git ignores and the environment variables must not travel, except what is declared in `[copy]` (of `.trun.toml`; the variables, also in `config.toml`, for every project) and a fixed list without secrets (language, time zone, colours). | v1 |
| RF-96 | The order, the mode, "Use", the pause and the settings must hold for the whole group, wherever they are changed. | v1 |
| RF-97 | The panel must show and manage what belongs to all the connected machines, whichever one it is opened on. Detail in `docs/specs/0004-panel.md`. | v1 |
| RF-98 | The panel must be able to put the hook on the connected machines, in each Claude Code folder they use, and remove it, when a person asks for it. | v1 |
| RF-100 | trun must store how long and why each job waits, even if it never starts, and the CPU and memory it uses, and say whether the targets are met. Detail in `docs/specs/0005-measure-the-split.md`. | v1 |
| RF-101 | If what a test or a build gave may have come from coinciding with another of its project, trun must repeat it alone and, if they clash, keep them apart. With less than 15 % of memory available, a machine with something running admits no more (0006). | v1 |
| RF-102 | trun must prepare and check in the background the environments of the other machines, and not send them jobs if they are broken or half done. A broken one says its cause once (0007). | v1 |

### 4.12 Compound jobs

| ID | Requirement | Version |
| --- | --- | --- |
| RF-83 | It must be possible to split a suite into N pieces with the runner's native split: Jest, Vitest and Playwright `--shard=i/N`; Flutter `--total-shards N --shard-index i`; pytest by directories or with a splitting plugin. | v2 |
| RF-84 | Each piece must go through normal admission. The combined result must be a single exit code (failure if one piece fails) and a joint summary. | v2 |
| RF-85 | Options per compound job: stop at the first failure, maximum number of pieces at once and pin pieces to machines. | v2 |

## 5. Non-functional requirements

The main metric is RNF-01.

| ID | Area | Requirement | Measure |
| --- | --- | --- | --- |
| RNF-01 | Performance | The total CPU of each machine must stay below 90 % with 4 concurrent jobs of the test repos. | Peaks above 90 % of 5 s at most; average below 80 % in a 30 min session. |
| RNF-02 | Performance | Overhead of trun in a local job without a queue. | Less than 150 ms from `trun` to the start of the command. |
| RNF-03 | Performance | Incremental synchronisation of a snapshot with fewer than 50 changed files over LAN. | Less than 3 s. The first synchronisation of a repo has no limit, but it shows its progress. |
| RNF-04 | Performance | What `trund` itself uses at rest. | Less than 1 % of a core and less than 80 MB of RAM. |
| RNF-05 | Performance | Latency of an order over the channel once it is open. | Less than 50 ms to a machine on the same network. |
| RNF-06 | Reliability | No failure of trun can leave an agent blocked with no way out. | Always: either it runs (with a notice) or it returns a documented error code. |
| RNF-07 | Reliability | No cores can stay reserved by dead jobs. | Locally they are released in less than 2 s; between machines, in less than 20 s. |
| RNF-08 | Reliability | No orphan processes can be left after a timeout or a cancellation. | The whole tree is terminated, locally and remotely. |
| RNF-09 | Reliability | The history and the configuration survive restarts and power cuts. | SQLite in WAL mode; the configuration is written atomically. |
| RNF-10 | Security | All communication between machines goes over the channel of trun's own: encrypted, and with each one's key checked by the other. A machine from outside the group only gets in over Tailscale, from the same account and from the one that installed it, or with a "yes" on the one that receives. | A single new port (7879), which without a linked key only gives the installer and linking, and only over Tailscale. |
| RNF-11 | Security | The API and the panel only listen on 127.0.0.1. Each machine opens its own. | Verifiable with `lsof`/`ss`. |
| RNF-12 | Security | The local socket has 0600 permissions, and every request to the API carries the browser's token or the local token (7.3). | Another user of the machine cannot use it. |
| RNF-13 | Security | trun never pushes code to remotes of the user's or to GitHub, never reads protected folders and never touches `~/.ssh`. | Code review and test. |
| RNF-14 | Security | The stored logs do not include environment variables with secrets. | Names such as `*TOKEN*`, `*SECRET*`, `*KEY*` and `*PASSWORD*` are filtered, also those of the machine that ran the job. |
| RNF-15 | Compatibility | macOS 14 or later on Apple Silicon, and Ubuntu 22.04 or later; Windows 11 in H2b. Intel Mac without an effective taskpolicy -b: nice only. | Tests on each platform. |
| RNF-16 | Compatibility | No system dependencies beyond git and, to link, Tailscale. It is distributed as a single Go binary per platform (macOS arm64, Linux amd64 and arm64; Windows in H2b), with the web panel embedded. | Installation on a clean machine. |
| RNF-17 | Usability | Install and link two machines in less than 15 minutes following the panel or `trun link`. | Test with a stopwatch. |
| RNF-18 | Usability | Everything in English: code, CLI, panel and docs. Error codes are stable. | Review. |
| RNF-19 | Usability | The panel updates in real time. | Less than 1 s between an event and its showing in the panel. |
| RNF-20 | Accessibility | The panel meets 4.5:1 contrast, can be used with the keyboard and its controls are real elements with a label. | Review with an accessibility tool. |
| RNF-21 | Maintainability | The planner only sees machines with their state and their room; launching a process is common to the two ways of running in v1: on this machine and over the channel. | Adding another kind of machine does not touch the planner. |
| RNF-22 | Maintainability | Test coverage of trun itself of at least 80 % in the planner, hook parser, flag rewriting and output parsers. | Coverage report in CI. |
| RNF-23 | Scalability | Up to 8 machines and 50 simultaneous jobs without design changes. | Load test with simulated jobs. |
| RNF-24 | Observability | `trund` writes a rotated log with each admission decision and its reason. | At most 10 MB × 5 files. |
| RNF-25 | Performance | A change cannot make the split worse. | With a real history, the wait does not go up by more than 5 % (0005). |

## 6. Configuration, profiles and data model

There are two levels of configuration: the global one of each machine in `~/.trun/config.toml` (not versioned) and the one of each repo in `.trun.toml` (versioned). The repo's overrides the global one, which can carry the same for one project in `[project."owner/repo"]`.

### 6.1 Files on disk

| Path | Content |
| --- | --- |
| `~/.trun/config.toml` | Budget, thresholds, OS policies, clean-up, ports, global profiles and the watchdog's allow list. |
| `~/.trun/config.valid.toml` | The last valid configuration, which is used if the other one has an error. |
| `~/.trun/config.seen.json` | The common settings `config.toml` had the last time, to know what somebody has changed. |
| `~/.trun/trun.sock` | The daemon's Unix socket (0600). |
| `~/.trun/trun.db` | SQLite history (WAL mode). |
| `~/.trun/logs/<id>.log` | Full output of each job, with an expiry. |
| `~/.trun/key` | The machine's own key (0600). It never leaves it. |
| `~/.trun/group.json` | Linked machines, with their public key, name, order and common settings (0600). |
| `~/.trun/projects.json` | Which projects this machine can do, and why not the others. |
| `~/.trun/bin/` | The program for each system, to install it on others. |
| `~/.trun/objects/` | A git store of its own per folder, outside the user's repo. |
| `~/.trun/sessions.json`, `~/.trun/token` | Fingerprint of the panel's sessions and local token for programs (0600). |
| `~/.trun/cleanup.json`, `~/.trun/cleaned.json` | The days the clean-up uses and the ones a person has to confirm; when it was cleaned and the confirmed maximum. |
| `~/.trun/notices.json`, `~/.trun/machines.json` | Notices already closed and the last thing known about each machine. |
| `~/.trun/group.before.json`, `~/.trun/group.broken.json` | Order and settings from before joining the group, and the group that could not be read. |
| `~/.trun/AGENTS.md` | The text for other agents. |
| `~/.trun/mirrors/`, `~/.trun/work/` | Mirrors and work directories, per origin machine and folder. |
| `~/.trun/recipes.json` | The last good recipe of each project (0007). |
| `~/.trun/daemon.log` | The daemon's rotated log. |
| `<repo>/.trun.toml` | The project's profiles, tasks, dependency installation and policies. |

### 6.2 Global configuration (default values)

```toml
[admission]
budget = 0.75            # fraction of cores, or a whole number
cpu_high = 85                 # % total CPU: stops admitting
cpu_low = 70                  # % total CPU: admits again
admit_spacing_s = 1.5
concurrency = "resource"      # resource | repo | worktree | N
free_ram_pct = 15             # with less, and something running, it admits no more
local_preference_s = 20
machine_wait_s = 600         # for the only machine that can, if it takes no jobs right now

[os]
mac_policy = "auto"         # auto | background | nice | none
mac_background_above = 60
linux_policy = "auto"       # auto | systemd | background | nice | none
nice = 10
one_blas_thread = true

[cleanup]
work_ttl_days = 30
log_ttl_days = 7
min_free_gb = 5               # with less free disk, it takes no jobs from others
every_days = 1
deps_max_gb = 10              # what is installed for others

[watchdog]
active = true
watch_cpu_pct = 200
watch_seconds = 60
allow_list = ["Google Chrome", "Safari", "Camtasia", "Code", "trund"]

[panel]
port = 7878

[network]
port = 7879                 # the same on every machine

[copy]                       # for every project
variables = ["SECRET_KEY"]    # of your terminal, and they travel
stay_here = ["USE_POSTGRES"]  # with one of these, the job does not leave here
```

### 6.3 Base profiles

| Profile | Detects | Cores | Remote | Local fallback | Outputs |
| --- | --- | --- | --- | --- | --- |
| test | pytest, py.test, vitest, jest, playwright test, flutter test, dart test, manage.py test, `npm/pnpm/yarn test*` | 2 | yes | allow | — |
| build | next build, vite build, tsc, vue-tsc, flutter build, `npm/pnpm/yarn run build` | 4 | if its outputs are known | allow | declared per project, or the known ones |
| script | the user's patterns (for example `python scripts/heavy_*.py`, `ffmpeg *`) | 4 | if its outputs are known | allow | declared per project, or the known ones |
| interactive | next dev, vite, `--watch`, flutter run, simulators | — | never | — | — |
| docker (v2) | docker build, docker compose build | 4 | over the channel | allow | image on the worker |

### 6.4 Repo configuration (example)

```toml
[project]
name = "api-core"
concurrency = "resource"      # resource | repo | worktree | N
requires = ["python>=3.12", "uv"]

[dependencies]
lockfiles = ["uv.lock"]
install = "uv sync --frozen"

[copy]
include = [".env.test"]       # ignored by git but copied
variables = ["DATABASE_URL"]  # environment variables that do travel
values = { SECRET_KEY = "only-for-tests" }

[profile.build]
outputs = ["dist"]            # they come back at the end

[uses]
django = []                   # nothing in common with other jobs

[profile.test]
cores = 4
local_fallback = "allow"

[profile.script]
patterns = ["python scripts/heavy_*.py"]

[task.test]
run = "pytest -n auto {args}"
summary = "Full suite"

[task.e2e]
run = "pytest tests/e2e {args}"
requires = ["docker"]
local_fallback = "forbid"
```

### 6.5 Data model

**Job** (table `jobs`)

| Field | Type | Notes |
| --- | --- | --- |
| id | integer | Consecutive on the machine that launches it, which keeps its output; the others keep a digest. Between machines it is named by the machine's key and the number. |
| origin | text | `agent`, `terminal`, `panel` (relaunched from it), `watchdog`; with the agent's name if it is known. |
| repo, worktree, cwd | text | Root of the repo, name of the worktree and directory it was launched from. |
| profile, runner | text | For example `test`, `pytest`. |
| cmd\_original, cmd\_final | text | The one the agent asked for and the one that ran. |
| machine | text | Name of the machine that ran it. |
| cores\_requested, cores\_granted | integer |  |
| os\_limit | text | For example `nice 10`, `CPUQuota=400%`. |
| state | enum | `queued`, `copying`, `installing`, `running`, `ok`, `failed`, `cancelled`, `timeout`, `cut_off`, `abandoned`. |
| t\_queued, t\_start, t\_end | timestamp | For the wait, the synchronisation and the duration. |
| t\_sync\_ms, t\_deps\_ms, cpu\_ms, cpu\_invalid\_ms, ram\_mb | integer |  |
| wait\_causes, wait\_with\_room, wait\_exhausted, seen, local\_reason, repeated\_for, alone | JSON, integer and text | Why it waited and was repeated (0005). |
| exit\_code | integer |  |
| tests\_ok, tests\_failed, tests\_skipped | integer | Null if the runner is not parsed. |
| failures | JSON | List of `{file, line, message}` with local paths. |
| local\_fallback | boolean + reason |  |
| network | text | `local Wi-Fi` or `Tailscale`; empty if it did not leave the machine. |
| relaunched\_from, repeated\_from | text | Machine where it was cut off, or where it failed the first time (RF-93). |
| snapshot | text | Hash of the git object sent. |
| log | path | File with the full output. |
| journey, turn, needs, cancelled\_from | JSON and text | Where it went, its turn to bring the others up to date, what it needs and from which machine it was cancelled. |
| repeatable, relaunch | boolean, JSON | Whether it can be relaunched without asking, and with what (0004, R-9). |
| project, fingerprint, machine\_key, loose | text and boolean | Which project it belongs to, which machine it ran on and whether it belongs to none. |

What finished on the other machines is kept apart, in the table `digests`: the same job, without its output. What is measured about them, in `measures`; and the daily use of each machine, in `usage`.

**Machine** (state in memory and announced by heartbeat): name, public key, addresses, network in use, latency, version of trun, logical cores, budget, cores in use, CPU, RAM, free disk, state (`online`, `held_back`, `down`, `unused`, `other_version`) and why it takes no jobs, if that is the case, capabilities, projects it can do and last heartbeat.

**Lease**: machine that launches, job number, machine and cores. It lives as long as its connection.

## 7. Interfaces

The CLI, the panel, `trun top` and the menu bar icon are clients of `trund`'s API.

### 7.1 Command line

| Command | What it does | RF |
| --- | --- | --- |
| `trun [opts] [VAR=v…] <cmd>` | Runs a job. Options: `--cores N`, `--timeout S`, `--max-wait S`, `--local`, `--reason "reason"`, `--host H`, `--alone`, `--no-rewrite`, `--dry-run`, `--json`, `--quiet`. | RF-01 to RF-12 |
| `trun <task> [args] [-- flags]` | Runs a task from `.trun.toml`. | RF-33 |
| `trun tasks` | Lists the tasks of the repo. | RF-33 |
| `trun status [--json]` | State: machines, what is running, queue. | RF-74 |
| `trun top` | Live view in the terminal. | RF-75 |
| `trun stats [--days N] [--summary] [--json]` | How the split is going, its targets and the figures per repo and runner. | RF-74, RF-100 |
| `trun logs <id> [-f]` | Output of a job, with follow. | RF-73 |
| `trun cancel [<machine>/]<id>` / `trun bump <id>` | Cancels or bumps a job; with the machine, one launched from another. | RF-22 |
| `trun pause` / `trun resume` | Pauses or resumes the queue. | RF-21 |
| `trun setup [--no-hook] [--timeouts]` | Configuration, service and hook. | RF-60, RF-77 |
| `trun link` / `trun unlink <machine>` | Links or unlinks machines. | RF-86, RF-87 |
| `trun order [machine…] [--free]` | Shows or changes the order; `--free`, to the most idle one. | RF-47, RF-96 |
| `trun` | Menu, for a person in a terminal. | RF-91 |
| `trun drain <machine>` / `trun undrain` | Takes a machine out of service or puts it back. | RF-80 |
| `trun unlock <machine>` | Releases stuck reservations. | RF-56 |
| `trun prune [--dry-run]` | Deletes now the copies and dependencies not in use, on all the connected machines. Only a person; `--dry-run`, anyone. | RF-43 |
| `trun recipe [prepare [machine]]` | The recipe of this folder, its state on each machine and how to fix it; or prepares it now. | RF-102 |
| `trun doctor` | Diagnosis. | RF-79 |
| `trun config [get\|set]` | See or change the configuration live. | RF-23 |
| `trun hook` | PreToolUse hook (reads JSON on stdin). | RF-58 |
| `trun panel` | Opens the panel in the browser. | P-01 |
| `trun install --from <folder>` | Puts trun on this machine from a folder with its programs; `make install` and the install line use it. | RF-90 |
| `trun --version`, `trun --help` | Version and help. | — |
| `trun provision`, `trun update`, `trun completion` | v2. | RF-81, RF-82 |

### 7.2 Agents' hook

- **Input:** the JSON of Claude Code's `PreToolUse` on stdin; trun uses `tool_name` and `tool_input.command`.
- **Output:** exit 0 if there are no heavy segments without trun. If there are, exit 2 and on stderr the corrected command and how to use trun. Also exit 2 with a `trun --local` without `--reason` if there are other linked machines. The texts are in `internal/hook/hook.go`.
- **Installation:** an entry in `hooks.PreToolUse` of the `settings.json` of each Claude Code folder (`~/.claude` and the one in `CLAUDE_CONFIG_DIR`) with `matcher: "Bash"` and the absolute path to `trun hook`. Optionally, `BASH_DEFAULT_TIMEOUT_MS` (15 min) and `BASH_MAX_TIMEOUT_MS` (60 min) in `env`.
- **Failure of the hook itself:** if the hook fails (not because of an exit 2), the command is not blocked. A failure of trun must never prevent anyone from working.

### 7.3 trund's local API

HTTP at `127.0.0.1:7878` (RNF-11). The `/api/…` routes require one of two headers: `X-Trun-Session`, with the token `trun panel` gives the browser in exchange for a single-use code, without cookies; or `X-Trun-Token`, for programs, with the value of `~/.trun/token` (0600). `Host` and `Origin` are checked. Linking, answering, cancelling or undoing a link, unlinking, leaving the group, updating, putting or removing the hook, deleting copies or outputs and closing notices are only accepted with the session, not with the token. Errors are JSON with `error` and, if there is one, `code`: 401 `no_session`, 403 `person`, 404 `not_there`, 410 `deleted` and 503 `offline`; the rest, 400.

| Method and route | What it returns or does |
| --- | --- |
| `POST /api/session` · `GET` · `DELETE` | Changes the single-use code for the browser's token, with its expiry; says whether the one asking is a person or a program; and closes the session. |
| `GET /api/status` | Summary: machines, running, queued, CPU, pause, settings and notices. |
| `GET /api/machines` | Detailed state of each machine (model 6.5). |
| `GET /api/machines/{peer}/networks` · `/projects` | The two networks with their time, and which projects it can do. |
| `GET /api/jobs?state=&repo=&since=&before=&n=` | Filtered jobs: `state` is `active`, `finished` or `failed`. |
| `GET /api/jobs/{peer}/{id}` | Detail and journey by phases of a job. |
| `GET /api/jobs/{peer}/{id}/log` | The last lines of the output (`?n=`, 5,000 at most); with `?q=`, how many contain that text in the whole output and the first 500; with `?follow=1`, whole and live, from byte `?from=`. |
| `POST /api/jobs/{peer}/{id}/download` | A single-use address, which expires in 30 s, to download the whole output (`GET /download/{code}`). |
| `GET /api/stats?days=7` | Aggregate statistics. |
| `GET /api/waits?cause=&room=&days=7&n=` | Jobs that waited because of that. |
| `GET /api/timeline?minutes=60` | Bars of the timeline per machine. |
| `GET /api/events` | SSE stream: `job.queued`, `job.admitted`, `job.phase`, `job.output`, `job.finished`, `machine.update`, `machine.down`, `machine.up`, `watch.detected`, `queue.paused`, `config.changed`, `link.update`; on connecting, `hello` with the name of the connection and `link.update`; and `state` with everything, then and on each change. |
| `POST /api/events/{connection}/follow` · `/unfollow` | Starts or stops sending over that connection the live output of a job (`job.output`). |
| `POST /api/jobs/{peer}/{id}/cancel` · `/bump` · `/rerun` | Actions on a job, from any machine. |
| `POST /api/queue/pause` · `/resume` | Pause of the queue. |
| `POST /api/machines/{peer}/drain` · `/undrain` · `/unlock` · `/rename` · `/cores` · `/update` · `/retry` · `/hook` | Actions on a machine. |
| `PUT /api/order` | Order and mode of sharing out. |
| `PATCH /api/config` | Live settings, for all the machines: `{"settings": {key: value}, "days": [outputs, copies]}`. The keys are `cpu` (`[stop, resume]`), `at_once`, `pause_s`, `cede` (`auto`, `discreet`, `power`), `log_days` and `copy_days`. `days`, to lower the days by deleting, are the ones the person has seen, with a zero in the one that does not go down: if they are no longer those, nothing is saved. Only with the session. |
| `GET /api/cleanup?outputs=&copies=` · `POST` | How many outputs and copies would be deleted on all the machines if those days were saved; and confirm or reject the pending clean-up: `{"yes": bool, "days": [outputs, copies]}`. |
| `POST /api/notices/{id}/close` | Closes a notice. |
| `GET /api/agents` · `POST /api/hook` | The text for other agents, and put or remove the hook on all the machines. |
| `GET /api/link` · `POST /api/link/preview` · `/start` · `/cancel` · `/answer` · `/undo` | Assistant to link: machines, what is going to happen, state, the person's answers and "It wasn't me". |
| `GET /api/install` | The line to install trun on another machine. |
| `POST /api/machines/{peer}/unlink` | Unlinks a machine. |
| `POST /api/watch/{pid}/restore` | Undoes the lowered priority of a watched process. |

Local clients (`trun`) use the Unix socket with one JSON message per line: `run`, `queued`, `admit`, `phase`, `done`, `status`, `reload` and `stop`, among others (`internal/daemon/protocol.go`). The local lease lasts as long as the connection does (RF-20).

### 7.4 Protocol between machines

- **Transport:** the channel of trun's own, on port 7879. TLS 1.3 with one certificate per machine and the other one's key pinned on linking. One control connection per pair, with one JSON per line, and one more for each job (with its copy), panel query or program being updated. Either of the two opens it.
- **Linking:** only over the Tailscale address. The one that receives checks with its own Tailscale (`whois`) that the connection is from its same account, and then the public keys are exchanged.
- **Control messages:** `heartbeat` (the machine's state, its jobs and its version; it is answered with `echo`, which says whether the other one is there and how long it takes), `group` (machines, order, settings and colours), `dial` (asks the other one to open the connection itself, if this one cannot), `message` (what one `trund` asks of or tells another: cancel, update itself, try again, clean up, release cores and the digests of what has finished), `removal` and `understood` (unlinking).
- **A job** goes over its own connection, in frames (`internal/remote/frames.go`): the order, which copy is already there, the copy, the phase, the output, the keys and the size of the terminal, the signals, what comes back and the end.
- **Synchronisation:** a git pack with what is missing, over the channel, to the mirror; from there it goes to the work directory and, if a lockfile changed, the dependencies are installed.
- **Two ways of running (RNF-21):** `internal/client` launches on this machine and `internal/remote` on another; both use `internal/process` for the terminal, the limits and the end of the process tree.

### 7.5 Exit codes and error codes

| Exit code | Meaning |
| --- | --- |
| The command's | Normal run. |
| 128+N | The command died from signal N. |
| 124 | trun's timeout (`--timeout`). |
| 75 | It never ran: `--max-wait` ran out, no machine can or `forbid` does not let it run here. The reason is in the message. |
| 76 | It was cut off halfway on another machine and it is not known whether it finished: a script, or a test or a build that can no longer be repeated anywhere else. |
| 127 | Command not found. |
| 2 | Wrong use of trun, or blocked by the hook. |

| Error code | When | Suggestion shown |
| --- | --- | --- |
| `DAEMON_UNAVAILABLE` | The daemon does not start or answer. | Check `~/.trun/daemon.log`; it ran locally. |
| `QUEUE_TIMEOUT` | `--max-wait` was exceeded. | Try again or raise `--max-wait`. |
| `NO_CAPABLE_MACHINE` | No machine meets the required capabilities (75), or the one in `--host` does not exist (2). | Run `trun doctor` or check `requires`. |
| `FALLBACK_FORBIDDEN` | There is no other machine, or the command cannot leave, and the policy forbids the local fallback. | Wait or change the policy. |
| `PEER_UNREACHABLE` | The machine asked for with `--host`, or the only one that can, does not answer. | Check that it is on and has a network. |
| `VERSION_MISMATCH` | The other machine has another version of trun. `trun doctor` says so. | Update it from the panel or with `trun link`. |
| `LINK_LOST` | A job that cannot be repeated was cut off. | Check on the other machine whether it finished. |
| `REMOTE_PATH_MISSING` | A command is missing in the remote PATH. | Install it on that machine; in the meantime, the job goes to another one. |
| `SYNC_FAILED` | Notice: the project could not be copied to a machine, in two attempts, or what comes back could not be written here. | The job goes to another machine. |
| `DEPS_INSTALL_FAILED` | The installation of dependencies failed on the other machine. | See the log; the job goes to another one. |
| `FILES_LEFT` | Notice: the job created or changed files on the other machine. | Declare them in `outputs` or repeat with `--local`. |
| `FOREIGN_BINARIES` | Notice: what has come back contains programs for another system. | Repeat with `--local` if it is going to run here. |
| `LOCAL_FORCED` | Notice: an agent has asked for `--local` without a reason and the job could go to another machine. | Remove `--local` or give the reason with `--reason`. |
| `COMMAND_NOT_FOUND` | The program cannot be found (127). | Check the name or the terminal's PATH. |
| `CONFIG_INVALID` | `config.toml` or `.trun.toml` have an error. | Fix the line it says; in the meantime, the previous settings still apply. |
| `NO_TESTS_COLLECTED` | Notice: the runner did not run any test. | Check the filter or the path. |

## 8. Screens

The approved design is the ["For approval" page](https://claude.ai/artifact/RwNqUz4MYHJyUAUVxHtYQZ) (25/12/2026) and it rules over the form. What each screen does, with its criteria, is in `docs/specs/0004-panel.md`. All the content comes from the API (7.3) and is updated over SSE.

### 8.1 Common rules

- **Style:** plain background, no cards, thin lines and a two-sentence headline per screen. Host Grotesk for text and JetBrains Mono only for commands and outputs. Light or dark according to the system.
- **Colour:** it only means project, the same one everywhere; red, only that something failed. Never colour alone: always with text or shape (RNF-20).
- **No operating systems:** a machine's system only appears in its technical details, when installing trun and when a project needs it.
- **Empty states:** each list says what to do when there is nothing.
- **No connection with the daemon:** it is said at the top and tried again every 2 s.
- **Destructive actions:** they are confirmed in the same row, not in a browser window.
- **Responsive:** it works from 390 px wide.
- **Format:** durations as `1 m 42 s`; local times in 24 h format; numbers with a decimal point.

### 8.2 Screens of v1

| ID | Screen | What it answers | RF |
| --- | --- | --- | --- |
| P-01 | Now | What is running, where, what is waiting and why. One little bar per core of each machine. Pause and cancel. | RF-21, RF-22, RF-55, RF-97 |
| P-02 | A job | Whether it passed, what fails and where, the output, the journey and the command. Relaunch. | RF-41, RF-42, RF-63 to RF-67, RF-73 |
| P-03 | Menu bar icon (macOS, H3) | The state without opening the browser, with the piece of the logo as the signal. | RF-74 |
| P-04 | Settings | CPU limits, how many at once, priority, agents and clean-up, for all the machines. | RF-23, RF-96, RF-98 |
| P-05 | A machine | Cores for trun, network in use, which projects it can do, what is installed for others, state, name and unlink. | RF-43, RF-76, RF-87, RF-93, RF-102 |
| P-06 | Link | Choose machines, a single "yes", the progress and what to do if one fails. Install trun on another. | RF-86, RF-90 |
| P-07 | Machines | The order, "In my order" or "To the most idle one", and "Use". | RF-47, RF-80, RF-96 |
| P-08 | History | The timeline, how the split is going, the finished jobs, what reserves the most cores and what each machine did. | RF-72, RF-74 |

The processes outside trun (RF-69 and RF-70) are added to P-01 and P-04 in H3, with their mock-up approved beforehand.

## 9. Phases and acceptance criteria

v1 is delivered in milestones. Each one is closed only when all its acceptance criteria (CA) pass.

### 9.1 Milestones

| Milestone | Scope | Closed with |
| --- | --- | --- |
| H1 · Local core on the Mac | Client and execution, admission and queue, OS limits, adjustment of runners, profiles and tasks, hook and `AGENTS.md`, output for agents, history and query CLI, `trun setup` and `trun doctor`. RF-01 to RF-33, RF-58 to RF-61, RF-63 to RF-67, RF-72 to RF-75, RF-77, RF-79, RF-99. | CA-01 to CA-10, CA-17, CA-18, CA-23 |
| H2 · Several machines and panel | Link machines and choose the network (`0002`); order, copy of the code, running on other machines and what happens if something fails (`0003`); panel P-01, P-02 and P-04 to P-08 (`0004`), on Mac and Linux. RF-35 to RF-56, RF-76, RF-80, RF-86 to RF-98. | CA-11 to CA-16, CA-21, CA-22, CA-24 and those of specs 0002, 0003 and 0004 |
| H2c · Performance | Measure the split (`0005`), what runs at once (`0006`) and ready environments (`0007`). RF-100 to RF-102, RNF-25. | Those of these three specs |
| H2b · Windows | The same as H1 and H2 on Windows 11: service, limits, terminating processes and installer. It needs a machine to test it on. | The criteria of H1 and H2, on Windows |
| H3 · Watchdog and menu bar | Processes outside trun in P-01 and P-04, and the menu bar icon (P-03). RF-69, RF-70. | CA-19, CA-20 |
| v2 | Docker, Claude Code plugin, more parsers, rule in one click, provision, update, compound jobs. | It will be specified in a revision of this document. |

### 9.2 Acceptance criteria

Test environment: a Mac, a desktop Linux and three repos: Python with pytest-xdist, Next.js with Vitest and Flutter.

| ID | Test | Expected result | Validates |
| --- | --- | --- | --- |
| CA-01 | `trun python -c "import sys; print('x'); sys.exit(3)"` | It prints `x`, the output is identical to the command's without trun and the exit code is 3. | RF-01, RF-02 |
| CA-02 | Launch at once on the Mac, without the Linux, 4 suites with `pytest -n auto` and `vitest run` for 30 min, measuring the CPU every second. | CPU above 90 % for 5 s in a row at most; average below 80 %; every job ends with its correct exit code. | RNF-01, RF-13 to RF-17, RF-24, RF-26 |
| CA-03 | On the same machine and at once, from different worktrees of the same repo, two Django jobs and a Vitest one, and one from another repo. | The Django ones, one after the other; the rest do not wait. | RF-18, RF-19 |
| CA-04 | `kill -9` on a queued trun and on another that is running. | Cores released in less than 2 s; no child process alive. | RF-20, RNF-07, RNF-08 |
| CA-05 | `trun --timeout 5 sleep 60` | Exit 124 in less than 16 s; no process alive. | RF-05 |
| CA-06 | With the queue full, `trun --max-wait 3 pytest` | Exit 75 after 3–4 s, with the message to try again. | RF-06 |
| CA-07 | With the daemon stopped, and then with the daemon broken. | Stopped: trun starts it and runs. Broken: it runs locally with the notice `DAEMON_UNAVAILABLE`. | RF-11, RNF-06 |
| CA-08 | Suite of unit tests of rewriting (at least 40 cases: `pytest -n auto`, `-n4`, `--numprocesses=8`, `uv run pytest`, `python -m pytest`, `npx vitest run`, `pnpm jest -w 8`, `flutter test -j 6`, `… -- --flag`). | Every case gives the expected command; what comes after `--` stays intact. | RF-26 to RF-29 |
| CA-09 | Suite of the hook (at least 30 commands): block `pytest`, `cd x && npm test`, `FOO=1 vitest run`, `pnpm build`; allow `trun pytest`, `git status`, `ls 2>&1 \| grep test`, `cat tests.txt`. | All classified as expected; the blocking message suggests the corrected command. | RF-58, RF-59 |
| CA-10 | Run `trun setup` twice on a `settings.json` with other hooks. | A single trun hook; the others intact; backup created. | RF-60 |
| CA-11 | With an uncommitted change and a new file, launch a test that depends on them on another machine. | The test sees them there. `git status`, `git stash list`, `git log` and `.git` are identical before and after. No push to remotes of the user's. | RF-35 to RF-37, RF-41, RNF-13 |
| CA-12 | Change `uv.lock` and launch a test on another machine; launch another without changes. | The first one installs dependencies first; the second one reuses them (phase "dependencies: 0 s"). | RF-38, RF-39 |
| CA-13 | Cause a test failure on another machine. | The failure and the summary show the path of the machine where it was launched, not `~/.trun/work/…`. | RF-42, RF-64 |
| CA-14 | (a) Disconnect the other machines and launch a job. (b) The same, with the `forbid` policy. (c) Cut the network halfway through a remote job. | (a) It runs where it is launched, and says so. (b) It waits. (c) It is relaunched once on another machine, or where it was launched if there is none, with a notice. | RF-50 to RF-54 |
| CA-15 | Two worktrees of the same repo, and the same repo from another machine, launch tests on a third one. | Different directories, no interference. | RF-37, RF-40 |
| CA-16 | With the local network down and Tailscale active. | It uses Tailscale without intervention, and goes back to the local one when it is there. | RF-48 |
| CA-17 | `trun pytest -k nothing_that_matches` | Summary with "0 tests run" and the notice `NO_TESTS_COLLECTED`. | RF-65 |
| CA-18 | `trun --json pytest` locally and remotely. | Each stderr line of trun's is valid JSON with its phase; the command's output does not change. | RF-66 |
| CA-19 | Launch outside trun a process that uses 4 cores for 90 s. | It appears in "Processes outside trun" before 70 s and with its priority lowered; "Restore" gives it back. | RF-69, RF-70 |
| CA-20 | Go through P-01 to P-08 with real jobs and carry out each action. | Each block and each action of section 8 work; an event is seen in the panel in less than 1 s. | Section 8, RNF-19 |
| CA-21 | Try the API from another machine and a request without a token. | From outside, no connection; without a token, 401. | RNF-11, RNF-12 |
| CA-22 | Install and link two clean machines following only what trun says. | It works in less than 15 min. | RNF-17 |
| CA-23 | 100 runs of `trun true` without a queue. | Median overhead below 150 ms. | RNF-02 |
| CA-24 | Change 20 files and launch a remote test over LAN. | Synchronisation phase below 3 s. | RNF-03 |

### 9.3 How it is validated

- Each pull request says which RF, RNF and CA it touches.
- On closing each milestone, a table with the results of its CA is saved (passes or does not pass, with date and evidence).
- A requirement without a CA that validates it is considered incomplete and is not implemented until it has one.

## 10. Assumptions, risks, decisions and change control

### 10.1 Assumptions

- All the machines have Tailscale with the same account.
- The tools of each stack (uv, Node and pnpm, Flutter) are installed on each machine. trun detects them and, if they are missing, goes on to the next one; in v1 it does not install them.
- Tests can be repeated without side effects, so the relaunch of RF-53 and the repetition of RF-93 are safe. Scripts are not repeated.
- Agents respect the hook's block and try again with the suggested command.

### 10.2 Out of scope of v1

- Moving a process that is already running to another machine (it is not possible).
- Running development servers, watch modes or simulators remotely (interactive profile).
- A cache of test results between runs.
- Cloud machines created on demand.
- Multi-user: each installation belongs to one person.

### 10.3 Risks

| Risk | Effect | Mitigation |
| --- | --- | --- |
| Differences between macOS and Linux (paths, capitals in file names, native binaries) | A test passes on one and fails on the other. | Repetition the first time (RF-93); the result says where it ran; `macos` capability to pin tests; local fallback policy `warn`. |
| Tests that need services (database, Docker), or that clash when they coincide | They fail on another machine if the service does not exist. | Repetition the first time (RF-93); `docker` capability, `requires` per task and `stay_here` (RF-94); alone if they clash (RF-101). |
| Agents' Bash timeouts | The agent cuts off a job that was only queued. | `trun setup --timeouts`; a periodic queue message; `--max-wait` with exit 75. |
| Tests that modify files (`jest -u`, generators) | The changes stay on the other machine. | Those commands stay where they are launched (RF-94); `outputs` (RF-45). |
| The service does not find the tools of your terminal | `command not found` on the other machine. | The PATH of its interactive shell is read (RF-49); `trun doctor` detects it. |
| A malicious program on a machine of your account | It could link itself with another that has trun. | Only over Tailscale and from your account; outside the one that installed it, it has to be accepted there; a notice with "It wasn't me" (RF-87). |
| The E-cores make jobs six times slower | More waiting for the agents. | Only while the CPU is above 60 % (RF-24). |
| The CPU measurement arrives late | Too many jobs are admitted in a peak. | Spacing between admissions (RF-16) and a fixed core budget as a ceiling. |
| Slow first synchronisation and installation in large repos | The first remote job takes minutes. | It is prepared beforehand (RF-102) and the progress is shown. |

### 10.4 Decisions taken

| Decision | Alternative discarded | Reason |
| --- | --- | --- |
| Implementation in Go: a single binary (`trun`, `trund` and `trun hook`) with the panel embedded | Python with the standard library | It is installed by copying one file, starts fast (RNF-02) and compiles for every system. |
| Sharing out by core budget with CPU hysteresis | One run per machine (rr's model) | A machine with 16 cores must be able to carry several jobs at once. |
| Synchronisation by git snapshot, in a store of its own | Commit and push; rsync | It does not touch the repository or GitHub, includes what is not committed and transfers only differences. |
| One `trund` on each machine, symmetric | Workers without a daemon as the only option | Each one protects its CPU and can send jobs. |
| A channel of trun's own between machines, with the Tailscale account as proof | SSH, which was the plan until 1.3 | The same on every system, with no passwords and no keys to paste. |
| The person sets the order | Preference for one's own machine or for a system | All machines are equal; whoever uses them knows which one they prefer. |
| Lock by resource (1.5) | One per project, from 1.1 | Most of them share nothing, and it was nearly all the waiting. |
| A hook that blocks | Only instructions in `CLAUDE.md` | Instructions do not guarantee use; blocking does. |
| Web panel served by trund | Native desktop app | It works the same on every system and without compiling. |
| Take inspiration from rr (Road Runner) without using it | Adopt rr | It does not share out by CPU, does not protect the local machine, does not make agents use it and has no panel. |

### 10.5 Open questions

- Final values of budget and thresholds for your particular Mac.

### 10.6 Change control

Any change of scope, requirement or screen is added to this table before it is implemented, with its reason and the IDs affected.

| Date | Document version | Change | IDs affected |
| --- | --- | --- | --- |
| 29/12/2026 | 1.5.1 | A job that started with the CPU high stayed on the E-cores to the end: six times slower, in the median of 9 commands. | RF-24 |
| 28/12/2026 | 1.5 | Jobs wait as long as they run: measuring the wait, lock by resource, ready environments and configurable clean-up. Everything in English. | 3.3, 4, RF-01, RF-18, RF-39, RF-41, RF-43, RF-74, RF-93, RF-100 to RF-102, RNF-18, RNF-25, 6.1, 6.2, 6.4, 6.5, 7.1, 9.1, CA-03, 10.4 |
| 26/12/2026 | 1.4.8 | Django tests (`manage.py test`) did not leave, and one Playwright failure vetoed all of the project's. | RF-26, RF-27, RF-30, RF-64, RF-93 to RF-95, 6.2 |
| 26/12/2026 | 1.4.7 | Only 21 of 714 jobs left: `--local`, another version of npm and one-day vetoes for tests that did not start. | RF-08, RF-39, RF-58, RF-93, 7.1, 7.2, 7.5 |
| 25/12/2026 | 1.4.6 | Tests that ask git for the list of files failed there: the copy did not carry git. | RF-37 |
| 25/12/2026 | 1.4.5 | A temporary test with a path of its machine vetoed the project's tests for a day. | RF-93 |
| 25/12/2026 | 1.4.4 | The hook, the help and a notice tell agents that trun chooses the machine. When `trund` restarted, two jobs of one project could coincide. | RF-08, RF-58, RF-99, 7.2, 7.5 |
| 25/12/2026 | 1.4.3 | For the panel: API routes, live output and download with a single-use code. | 2, 3.1, RF-39, RF-44, RF-55, RF-78, RF-79, RF-88, RF-60, RF-72, RNF-07, RNF-11, RNF-12, RNF-21, 6.1, 6.2, 6.3, 6.5, 7.1 to 7.5, 8.1, 8.2 |
| 25/12/2026 | 1.4.2 | What comes back from another machine neither deletes nor overwrites the person's files, and its secrets are covered up. | RF-45, RF-94, RNF-14, 7.5 |
| 25/12/2026 | 1.4.1 | The room another machine gives lasts as long as its connection, and the minimum disk can be changed. | RF-51, RF-56, 6.2 |
| 25/12/2026 | 1.4 | Several equal machines, in the order the person chooses; a channel of trun's own instead of SSH; Windows, as H2b; new design of the panel. Approved by Joaquín on 25/12/2026. | 1.1 to 1.4, 2, 3, RF-18, RF-19, RF-34 to RF-37, RF-40 to RF-42, RF-44 to RF-49, RF-52 to RF-55, RF-57, RF-78 to RF-80, RF-82, RF-86, RF-87, RF-89, RF-90, RF-92 to RF-98, RNF-01, RNF-05, RNF-10, RNF-11, RNF-13, RNF-15 to RNF-17, RNF-21, 6, 7, 8, 9, 10 |
| 25/12/2026 | 1.3 | Link with the Tailscale account, local network before Tailscale, menu in the console, and the panel in H2. | RF-48, RF-49, RF-78, RF-79, RF-86 to RF-92, RNF-10, RNF-13, RNF-16, RNF-17, CA-22, P-06, 7.3, 9.1 |
| 15/11/2026 | 1.2 | trun is written in Go, as a single binary with the panel embedded. | 10.4, 10.5, RNF-16 |
| 15/11/2026 | 1.1 | One job per repo on each machine, not per worktree: worktrees share the database and ports. | RF-18, 3.3, 6.2, 6.4, P-01, P-04, CA-03, CA-15 |
| 15/11/2026 | 1.0 | Initial version. | All |
