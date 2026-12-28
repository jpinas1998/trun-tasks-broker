# NNNN · Short title of the feature

**Estado:** borrador
**Asked by:** who asks and where (conversation, Trello card, report) · **Date:** YYYY-MM-DD · **Branch:** `type/scope-description`

<!-- Copy this file as `docs/specs/<number>-<name>.md` (the next free number, with four digits) and add it to the index
`docs/specs/README.md`. `harness specs check` checks it: the twelve sections below are compulsory ("Decisiones", from the
spec `[specs] reviewed_from` of `harness.toml` on), and each state asks for its own to be written. The guide of each
section is in comments like this one: it does not count as written text. The full cycle, in `docs/development-cycle.md`.

It is written in English. What the check reads stays in Spanish, exactly as it is here: the section titles, `**Estado:**`
and its states, the origin of each decision with `Por qué:` and `Otras opciones:`, the header of the record and its
phases, and the `_Pendiente` of a section not written yet.

States: borrador (draft) → aprobada (approved) → en desarrollo (being built) → en revisión (in review) → implementada
(done), or descartada (discarded).

Optional sections of the project: if `harness.toml` declares `[specs] extra_sections`, each one goes as `## <name>` just
before "Preguntas abiertas", and the check demands it written from "aprobada" on. The usual ones:
  ## Sin conexión            what happens with no network: what is stored locally, what goes out later through the outbox,
                             idempotence (the id that what the client creates carries) and how the pending state looks.
  ## Contrato de la API      endpoints added or changed (method, whole path, body, answer, errors) and the contract file
                             that is updated; only additive changes.
  ## Despliegue por componentes  if backend and clients are deployed separately: what works with the earlier backend and
                             with the new one, and whether the level of the API has to go up.
  ## Base local              tables or columns of the device's database, their migration (version, dump and test) and what
                             happens to the data already on the phones.
  ## Ayuda y textos          visible texts in each language, the help or the news that change. -->

## Análisis

<!-- Compulsory from "aprobada" on. What is asked for, in the words of whoever asks. How it works today (with
`file:line` of what is touched and, if needed, the real data). What has been understood, what has been discarded and why.
What was decided without the request saying so goes in "Decisiones". -->

## Alcance

<!-- Compulsory from "aprobada" on. **In:** what this delivery does. **Out:** what is left out on purpose (and, if it
will be done later, where it is noted down). -->

## Reglas

<!-- From "aprobada" on, each rule with its text (not the `…`). One business rule per line, one that can be checked: who
may, what is allowed, what is rejected and with which message. -->

- **R-1** …

## Criterios de aceptación

<!-- Given … when … then …: something a test or a review can say whether it holds. Each as `- **CA-n** …`; another
format is not recognised. -->

- **CA-1** …

## Diseño

<!-- Compulsory from "aprobada" on. Model and migrations, services, API, interface (screens, components and patterns that
are reused) and texts: what changes in each layer, without repeating what `AGENTS.md` and the documentation of the domain
already say. -->

## Plan de pruebas

<!-- From "en revisión" on, each criterion with at least one test file that exists (a whole test id will do) or
`manual: what is checked by hand and how`. -->

| CA | Test |
|---|---|
| CA-1 | `<folder>/test_<subject>.py` |

## Impacto

<!-- Compulsory from "aprobada" on. Documentation (`AGENTS.md`, `docs/`, contract, help, ADR in `docs/adr/`), production
data and migrations, performance, permissions, deployment, the agents' context budget. -->

## Preguntas abiertas

<!-- What is left to decide. It is ticked `- [x]` with the answer when closed, or `- [x] … — passed to the user: …` if
they decide it; an implemented spec leaves no `- [ ]`. -->

- [ ] …

## Decisiones

<!-- Compulsory from "aprobada" on. What was decided without the request saying so, for the person to see it before
programming (`harness specs report <number>`) and change it if they want. In brackets, where it comes from: `al
escribirla` (while writing it), `ronda n` (the review without context), `la persona` (the person), `al programar` (while
programming) or `idea` (it widens the request: left out). `, delicada` is added if it touches money, permissions or who
sees what, data that already exists, messages to clients or something that cannot be undone. What follows each one is
indented two spaces: that is how it comes out in the report. If there were none, say so and why.

- **D-1** (ronda 1, delicada) Who opens the report? → Only whoever generates it (R-4).
  - Por qué: who sees what is not widened without asking.
  - Otras opciones: B) the whole group; C) whoever sees all the boards.
-->

- **D-1** (al escribirla) … → …

## Solución

<!-- Compulsory from "en revisión" on. What was really built: the files and symbols of each layer (`file::symbol`), the
decisions made along the way and why, and which documentation was updated. -->

_Pendiente: written while developing._

## Resultado

<!-- Compulsory in "implementada". How it ended up: the tests (how many and where, and the suites in green), the gate
(`harness gate feature`), what each reviewer said and what was fixed or discarded, and what is left for later. -->

_Pendiente: written on closing._

## Registro del ciclo

<!-- One row per step, with the phase in lower case: `análisis`, `especificación`, `ronda 1`, `ronda 2`… (the review of
the spec without context), `aprobación` (the person's OK, in their words), `desarrollo`, `pruebas`, `puerta` (compulsory
after the last `desarrollo` and before "en revisión"), `revisión 1`, `revisión 2`… (at least one before "implementada")
and `cierre`. -->

| Fecha | Fase | Resultado |
|---|---|---|
| YYYY-MM-DD | análisis | what was concluded |
