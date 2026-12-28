# 0001 · Starting with the common harness 1.5.0

**Estado:** borrador
**Asked by:** Joaquín, in the conversation · **Date:** 2026-12-25 · **Branch:** `main`

## Análisis

"Use the new skill, the new harness we have right now in Voltia, which is 1.5, to build this application". It is
`harness-v1.5.0` of `Cosmas-Tech/.github` (Voltia pins 1.3.0 today in its `develop`). The harness has profiles for Django,
Vue and Flutter, but not for Go.

## Alcance

**In:** `harness.toml`, the hooks, the cycle, the specs and the Go checks in `scripts/harness_local.py`.
**Out:** a Go profile in the common harness, CI and the AI review of PRs.

## Reglas

- **R-1** The gate goes through format, `go vet` for Mac and Linux, `staticcheck` if it is there, and the tests with the
  race detector.
- **R-2** `docs/SPEC.md` is still the source of truth of the product; each spec in `docs/specs/` details one change.

## Criterios de aceptación

- **CA-1** Given the repo just started, when `harness gate static` runs, then it ends in green.

## Diseño

Checks of its own `go-format`, `go-vet`, `go-staticcheck`, `go-test` and `go-e2e` in `scripts/harness_local.py`.

## Plan de pruebas

| CA | Test |
|---|---|
| CA-1 | manual: `sh .github/hooks/harness gate static` |

## Impacto

The launcher uses the version pinned by `harness.toml`. If the installed one is another, it downloads it with `uvx`.

## Preguntas abiertas

None.

## Decisiones

- **D-1** (al escribirla) How is Go checked without a profile? → With checks of the repo's own (R-1).
  - Por qué: it does not force another version of the harness to be published before starting.
  - Otras opciones: B) add a `go` profile to `Cosmas-Tech/.github`.

## Solución

_Pendiente: written while developing._

## Resultado

_Pendiente: written on closing._

## Registro del ciclo

| Fecha | Fase | Resultado |
|---|---|---|
| 2026-12-25 | análisis | There is no Go profile: checks of its own |
