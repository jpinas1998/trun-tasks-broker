# 0010 · A free port for each job, and what is only of its folder

**Estado:** descartada
**Asked by:** the user, in the conversation · **Date:** 2026-12-29 · **Branch:** `feat/more-capacity`

## Análisis

**What is asked for**, in the user's words: "I want to do every optimisation possible to get the most computing capacity
possible", and, being shown the list with "own database and port per job" in fourth place: "go ahead, start with all of
them".

**How it works today.** Two jobs of a project that use the same thing go one after the other (0006, R-1). Playwright and
Django always count as using it, because a server with a fixed port or a shared database clash. 0006 left this out (D-7).

**What the data says:**

- The jobs of five days, run again with the real planner, with 0008 and the lock by resource. Hours of wait:

  | Day | 0008 | Playwright only waits for its folder | Playwright and Django share nothing at all |
  |---|---|---|---|
  | 25 | 4.6 | 5.2 | 4.6 |
  | 26 | 10.1 | 9.4 | 7.4 |
  | 27 | 6.6 | 6.6 | 6.6 |
  | 28 | 30.3 | 30.5 | 19.2 |
  | 29 | 4.2 | 4.2 | 3.8 |

  A port of its own gives next to nothing: those who wait for each other are in the same folder, where the server also
  deletes and makes again its database and its results. What would give something is the last column, and for that each
  job needs a copy of the folder, not a port.
- In Atlantic, its Playwright reads its port from `E2E_PORT`, and nobody sets it. To run it in three parts at once, the
  agents copy the folder to another place, where trun takes it for another project: 8 jobs in one day.
- In voltia, its Playwright already takes a different port for each folder, but trun does not know, and there is no way
  to tell it: `playwright = []` would let two of the same folder run at once, with the same port.
- In multitienda, the port is written in its code. In caefy too, and besides it uses a real database.
- Everything else each of them uses (its SQLite, its results) is inside its folder.

## Alcance

**In:** a free port in the variable the project says; the number of a job, for the name of a database; and a way to say
that something is only shared within a folder.

**Out:** changing the projects so that they read that variable, which is done in each one; creating databases; and
running several parts of the same folder at once in copies (D-4).

## Reglas

- **R-1** A project can say in `.trun.toml`, or in its part of `config.toml`, which variables carry a port and how many in
  a row it needs from it, from 1 to 10: `[ports]` with `E2E_PORT = 2`. When one of its jobs starts, trun sets that
  variable to a port of the machine it runs on such that it and the ones that follow are free. A value that is not a
  number from 1 to 10, or a name that is not one of a variable, is an error of the file, as the others.
- **R-2** The ports go from 24000 to 27999, in blocks of 40, one block for each number of R-3. A block in which someone is
  already listening is skipped. Several variables of the same project go one after the other in its block; if they do not
  fit, it is an error of the file.
- **R-3** Each job that is running on a machine has a number there, from 1 to 100: the lowest one that is free. It goes in
  `TRUN_SLOT`, always, and it is let go when the job ends. The lowest one, so that what a project keeps by port or by
  number is used again.
- **R-4** If the variable is already set in the command or in the terminal it is launched from, trun does not touch it,
  and the job uses `common`: the port is the same for all of them again.
- **R-5** In `[uses]`, `folder` means "only with the jobs of its own folder": `playwright = ["folder"]`. It does not wait
  for the jobs of other folders, whatever they use. In its own, it waits for those that say `folder` or use `common`, and
  they wait for it.
- **R-6** A trun inside a job keeps the variables of that job (RF-12). Without `trund`, or with the 100 numbers taken, no
  variable of these is set and the job uses `common`.
- **R-7** `trun --dry-run` says the variables that will be set, and `trun logs` the values each job had.

## Criterios de aceptación

- **CA-1** Given a project with `E2E_PORT = 2` and `playwright = ["folder"]`, and two Playwright jobs of two of its
  worktrees, then they run at once, each with a different `E2E_PORT`, and both ports of each one are free. If both are of
  the same folder, they go one after the other, the second one with the same port as the first.
- **CA-2** Given someone listening on the second port of the first block, then the job gets one of the next block.
- **CA-3** Given `E2E_PORT=8200` in the command, then the job sees 8200 and waits for whatever uses `common` in its
  project.
- **CA-4** Given a job that goes to another machine, then the port and the number are the ones of that machine.
- **CA-5** Given three jobs running, with the numbers 1, 2 and 3, when the second one ends and another one starts, then it
  gets the 2. Given `trund` restarted meanwhile, then no number is given twice.
- **CA-6** Given `playwright = ["folder"]`, then a Playwright of a folder does not wait for a script of another worktree,
  and it does wait for one of its own.
- **CA-7** Given `E2E_PORT = 0`, `E2E_PORT = 11` or `"E2E PORT" = 1`, then trun says which line of the file is wrong and
  runs nothing, as with the other errors of that file.
- **CA-8** Given the jobs of 29/12/2026, with Playwright only waiting for its folder, then the wait goes down at least
  30 % compared with 0009.

## Diseño

- `internal/config`: `[ports]` in `Project`, with its check.
- `internal/daemon`: it gives the number when it admits a job, its own or a guest, keeps it next to the job in the
  database and sends it back with the room; it looks at whether the ports are free by listening on them for a moment on
  `127.0.0.1`, `::1` and all the addresses.
- `internal/client` and `internal/remote`: `environ` sets the variables, next to `TRUN_CORES`.
- `internal/plan`: `folder` as one more resource, joined to the folder of the job.

## Plan de pruebas

| CA | Test |
|---|---|
| CA-1 | `e2e/share_test.go` |
| CA-2 | `internal/daemon/ports_test.go` |
| CA-3 | `e2e/share_test.go` |
| CA-4 | `e2e/remote_test.go` |
| CA-5 | `internal/daemon/ports_test.go` and `e2e/e2e_test.go` |
| CA-6 | `internal/plan/plan_test.go` |
| CA-7 | `internal/config/config_test.go` |
| CA-8 | manual: those jobs through `internal/simulate`, with the figures written in "Resultado" |

## Impacto

- `docs/SPEC.md`: RF-18, RF-27, the example of `.trun.toml` in 6.2 and the change table. 0006 R-5 and D-7 point here.
  `docs/cases.md`: the row of Playwright.
- The projects, each one in its own change: Atlantic, `E2E_PORT = 2` and `folder`; voltia, `folder`; multitienda, first
  it has to read its port from a variable. caefy stays as it is.
- `folder` stops being a free name in `[uses]`. Nobody uses it: there is no `[uses]` in any project of this machine.
- If a project says `folder` and it is not true, 0006 R-7 still finds the clash by its signs and repeats the job alone.

## Preguntas abiertas

- [ ] Which projects are changed first, and who does it: each one has agents working in it.

## Decisiones

- **D-1** (al escribirla) Does trun guess that a project no longer clashes? → No, the project says so (R-1 and R-5).
  - Por qué: from outside it cannot be known whether two servers share a database.
  - Otras opciones: B) let them coincide and separate them when they clash: some clashes give a wrong green.
- **D-2** (al escribirla) Does trun create a database for each job? → No, only the number for its name (R-3).
  - Por qué: Django and the like already create theirs from a name. On the 29th it would have saved nothing.
  - Otras opciones: B) create it and delete it.
- **D-3** (al escribirla) Are the ports always the same few? → Yes, the lowest free block (R-2).
  - Por qué: voltia keeps a cache for each port; with a new one each time, each run would start from nothing.
  - Otras opciones: B) any free one the system gives.
- **D-4** (idea) Run several parts of the same folder at once, each in a copy of its own on this machine? → Out.
  - Por qué: it is what the agents of Atlantic do by hand. First it has to be seen what giving more cores to long suites achieves.
  - Otras opciones: B) do it here.

## Solución

Not built: the figures of "Análisis" say that it is not worth it.

## Resultado

Not built: the figures of "Análisis" say that it is not worth it.

## Registro del ciclo

| Fecha | Fase | Resultado |
|---|---|---|
| 2026-12-29 | análisis | What is left to gain is in Playwright; Django gives nothing on that day |
| 2026-12-29 | especificación | 7 rules and 8 criteria |
| 2026-12-29 | ronda 1 | 2 serious, 4 important and 4 minor. The first one was right: the gain had been worked out with the folder each job was launched from, and not with the root of its worktree. Worked out well, there is hardly any |
| 2026-12-29 | descartada | It is not built. What is left to look at is a copy of its own on this same machine for whoever waits only because of its folder |
