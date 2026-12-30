## Heavy jobs: use trun

On this machine heavy tests, builds and scripts are launched with `trun` in front:
`trun pytest -n auto`, `trun npm test`, `trun next build`. It waits its turn, adjusts the workers and
returns the same output and the same exit code.

- It may take a while to start if there is a queue: use a generous timeout (15 minutes or more).
- Do not add `--local` or `--host`: trun chooses the machine with room. `--local` is only for what needs something on
  this machine, such as a running server, and it has to be said: `trun --local --reason "uses localhost:3000" …`.
- In your scripts, put `trun` before each heavy command, not before the whole script.
- Exit 75: it never ran (queue timed out or no machine available); read the reason before retrying.
- Exit 76: it was cut off halfway on another machine and it is not known whether it finished; check before repeating it.
- The `[trun] ■` line at the end sums up the result and the failures with their file and line.
- Do not use it for development servers or watch modes.
