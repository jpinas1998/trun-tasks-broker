# trun

**Your coding agents want every core you own. trun makes them queue, like everybody else, until the end.**

Three agents, three test suites, `-n auto` in each one, and your laptop is a hot plate that used to open emails. Put
`trun` in front and the heavy jobs (tests, builds, scripts) wait their turn and go to whichever of your machines has
room.

```
trun pytest -n auto
```

Same output, same exit code. The only thing that dies is the noise of the fan.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/now-dark.png">
  <img alt="The panel of trun: three jobs running on three machines and one waiting, with its reason" src="docs/images/now-light.png">
</picture>

## How it works

```mermaid
flowchart LR
  A["Your agent<br/>trun pytest"] --> Q["Queue<br/>is there room?"]
  Q --> H["This machine"]
  Q --> O["Another one of yours"]
  H --> R["Same output,<br/>same exit code"]
  O --> R
```

1. **It waits.** Each machine lends trun three quarters of its cores. A job goes in when what it is expected to use fits
   and the CPU is below 85 %. trun knows what your tests used last time. It does not forget.
2. **It chooses the machine:** the first one of your list with room. On yours, jobs run with low priority, so the cursor
   still moves while the build agonises.
3. **It copies the code**, uncommitted changes included. Your branch and your `.git` are not touched and nothing goes
   through GitHub: what happens in the attic stays in the attic.
4. **It installs the dependencies there once**, and every worktree reuses them. Ten copies of `node_modules` is how
   disks take their own life.
5. **It brings back the result.** The first time something fails only over there, trun repeats it here before blaming
   you. Then it blames you.
6. **It leaves no orphans.** Cancel a job or close the terminal and the whole family goes, grandchildren included.

If trun itself dies, your command runs anyway, on your machine. It does not take anybody with it.

## Install

On the first machine (Go is needed):

```
make install
```

It leaves `trun` in `~/.local/bin` and its service running. Then it asks whether to tell Claude Code and Codex to use
it: it shows the lines it would add to their `CLAUDE.md` and `AGENTS.md`, and it takes no for an answer.

The others only need [Tailscale](https://tailscale.com/download) with your account. `trun link` gives the line to paste
in their terminal, and then links them:

```
(curl -fsSL http://<your machine>:7879/install || wget -qO- http://<your machine>:7879/install) | sh
```

It works on a Mac with Apple Silicon and on Linux. Windows is on the list; so are we all.

## Your machines

That old computer in the attic is not dead, it is `linux-amd64`. Machines talk to each other directly and encrypted,
over the Wi-Fi or, away from it, over Tailscale. You choose the order.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/machines-dark.png">
  <img alt="The machines of the group, in the order jobs go to them" src="docs/images/machines-light.png">
</picture>

Only a person can link, unlink or delete. We have all seen that film.

## The autopsy

Each job says what failed, where it ran, how long it waited and why.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/job-dark.png">
  <img alt="A job that failed: the test, its line, its output and its journey through two machines" src="docs/images/job-light.png">
</picture>

## Use

| Command | What for |
|---|---|
| `trun panel` | The panel, in the browser. `trun top` is the same in the terminal. |
| `trun status --here` | What this project has running and queued, and why it waits. |
| `trun logs 12 -f` | The last words of job 12, as it says them. |
| `trun cancel 12` | Its last words, sooner. |
| `trun pause` | Nothing new starts. What is running may finish; we are not monsters. |
| `trun stats` | Where your time went. It is not coming back. |
| `trun doctor` | What is wrong with the installation. Only with the installation. |

`trun --help` lists the rest and `trun help <command>` explains each one. The settings are in `~/.trun/config.toml`, and
those of a project, in its `.trun.toml`.

## Causes of death

Any other exit code is your command's own.

| Code | What happened | What to do |
|---|---|---|
| 2 | trun did not understand you, or its hook stopped the command. Nothing was run. | Read what it prints. |
| 75 | It died in the queue: it never ran. | Read why before trying again. |
| 76 | Lost at sea: the other machine went away halfway through. | Check whether it finished before repeating it. |
| 124 | `--timeout` ran out. It did not suffer. | Raise it, or find out what hangs. |
| 127 | That command does not exist, and never did. | Check its name and the PATH. |

## If you are an agent

Put `trun` in front of anything heavy and give it a long timeout, because there may be a queue. Do not add `--local` or
`--host`. `trun help agents` is your guide. In Claude Code, a hook stops what you launch without trun: you may resist,
but it has more time than you.

## Develop

`AGENTS.md` says how we work, and `docs/SPEC.md`, what trun does and why. The tests kill a lot of processes. None of
them felt a thing.
