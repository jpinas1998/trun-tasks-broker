# trun

**Your coding agents want every core you own. trun makes them queue, like everybody else, until the end.**

Three agents, three test suites, `-n auto` in each one, and your laptop is a hot plate that used to open emails. Put
`trun` in front and the heavy jobs (tests, builds, scripts) wait their turn and go to whichever of your machines has
room.

```
$ trun pytest -n auto
[trun] ▶ #3 test · mini · 4 cores · waited 0 ms
…
1 failed, 41 passed in 1.31s
[trun] ■ #3 exit 1 · 1.5 s · mini · 41 passed · 1 failed · 0 skipped
[trun]   ✖ tests/test_heirs.py:13 · test_heirs_get_nothing · assert 3 == 0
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

1. **It waits.** Each machine lends trun three quarters of its cores. A job goes in when there is room for what it is
   expected to use; with the CPU above 85 %, only one, and with a single core. trun knows what your tests used last time.
   It does not forget. Worktrees of one project run at once: besides cores, they only queue for what they
   share, such as a database, a browser or a port.
2. **It chooses the machine:** the first one of your list with room. On the one you are typing on, jobs run with low
   priority, so the cursor still moves while the build agonises.
3. **It copies the code**, uncommitted changes included. Your branch and your `.git` are not touched and nothing goes
   through GitHub: what happens in the attic stays in the attic.
4. **It installs the dependencies there.** On a Mac, once for all the worktrees; on Linux, for now, each copy has its
   own. Ten copies of `node_modules` is how disks take their own life.
5. **It brings back the result.** The first time a test or a build fails over there, trun repeats it here before
   blaming you. Then it blames you.
6. **A long suite gets help.** If a pytest with workers has more than a minute left and another machine has room that
   nobody wants, that one joins in: each file goes to the first of the two that asks for it, and what fails over there is
   run again next to the rest. Many hands make light work of the body. `--whole` leaves it alone.
7. **It leaves no orphans.** Cancel a job or close the terminal and the whole family goes, grandchildren included.

If trun itself dies, your command runs anyway, on your machine, unless you had forbidden it. It does not take anybody
with it.

## Install

On the first machine, with Go, in a clone of this repository (and the same again, after `git pull`, to update it):

```
make install
```

It leaves `trun` in `~/.local/bin`, its service running and a hook in Claude Code that stops the heavy commands launched
without trun; the panel takes it off, in Settings ("Notice in Claude Code"). Then it asks whether to add a few lines
about trun to Claude Code's `CLAUDE.md` and Codex's `AGENTS.md`. It shows them first, and it takes no for an answer.

For more machines:

1. Put [Tailscale](https://tailscale.com/download) on all of them, the first one included, with the same account.
2. `trun link` gives a line to paste in the terminal of the new one:

   ```
   (curl -fsSL http://<your machine>:7879/install || wget -qO- http://<your machine>:7879/install) | sh
   ```

3. `trun link` again, and now it is on the list. Till death do you part, or `trun unlink`.

It works on a Mac with Apple Silicon and on Linux. Windows is on the list; so are we all.

## Your machines

That old computer in the attic is not dead, it is `linux-amd64`. Machines talk to each other directly and encrypted,
over the Wi-Fi or, away from it, over Tailscale. You choose the order.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/machines-dark.png">
  <img alt="The machines of the group, in the order jobs go to them" src="docs/images/machines-light.png">
</picture>

Only a person can link, unlink or delete. We have all seen that film.

## The autopsy: a job that failed

Open any job in the panel: what failed, where it ran, how long it waited and why.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/job-dark.png">
  <img alt="A job that failed: the test, its line, its output and its journey through two machines" src="docs/images/job-light.png">
</picture>

## Use

| Command | What for |
|---|---|
| `trun panel` | The panel, in the browser. `trun top` shows what is alive, in the terminal. |
| `trun status --here` | What this project has running and queued, and why it waits. |
| `trun logs 12 -f` | Everything job 12 says, until its last words. |
| `trun cancel 12` | Kills job 12 and its children, on whatever machine they hide. |
| `trun pause` | Nothing new starts. What is running may finish; we are not monsters. |
| `trun stats` | Where your time went. It is not coming back. |
| `trun doctor` | What is wrong with the installation. Only with the installation. |

`trun --help` lists the rest and `trun help <command>` explains each one. The settings are in `~/.trun/config.toml`, and
those of a project, in its `.trun.toml`.

## Causes of death: exit codes

The exit code is your command's, or 128+N if signal N killed it: 143 is usually somebody who cancelled it. trun has these
of its own:

| Code | What happened | What to do |
|---|---|---|
| 2 | trun refused: a wrong option, something only a person can do, or a command its hook stopped. | Read what it says. Insisting does not help, as in life. If there is a line `[trun] ■`, the 2 is your command's: `make` dies of it too. |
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

To send a change, [CONTRIBUTING](.github/CONTRIBUTING.md). If you find a hole, [SECURITY](.github/SECURITY.md) before
anybody falls in.
