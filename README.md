# trun

trun runs the heavy jobs of your coding agents (tests, builds, scripts) without swamping the machine you work on, and
shares them out among all of yours.

```
trun pytest -n auto
```

It waits its turn if there is no room, chooses the machine, and returns the same output and the same exit code as the
command.

## Install

On the first machine (Go is needed):

```
make install
```

It leaves `trun` in `~/.local/bin`, its service running and the notice for Claude Code. `trun doctor` checks that
everything is fine.

On the others nothing is needed but [Tailscale](https://tailscale.com/download) with your account. `trun link` gives the
line to paste in their terminal and then links them:

```
(curl -fsSL http://<your machine>:7879/install || wget -qO- http://<your machine>:7879/install) | sh
```

On the same network they go straight over it; away from it, over Tailscale.

## Use

- `trun panel` opens the panel in the browser: all your machines, their jobs and the settings.
- `trun` opens a menu; `trun top` shows what is going on, live.
- `trun --help` lists everything else.
- The settings are in `~/.trun/config.toml` and the tasks of each project, in its `.trun.toml`.

## Develop

`AGENTS.md` says how we work, and `docs/SPEC.md`, what trun does and why.
