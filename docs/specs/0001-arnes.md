# 0001 · Arranque del arnés común 1.5.0

**Estado:** borrador
**Pedido por:** Joaquín, en la conversación · **Fecha:** 2026-12-25 · **Rama:** `main`

## Análisis

«Utiliza la skill nueva, el arnés nuevo que tenemos ahora mismo en Voltia, que es el 1.5, para construir esta
aplicación». Es `harness-v1.5.0` de `Cosmas-Tech/.github` (Voltia fija hoy la 1.3.0 en su `develop`). El arnés trae
perfiles para Django, Vue y Flutter, pero no para Go.

## Alcance

**Entra:** `harness.toml`, los hooks, el ciclo, las specs y los chequeos de Go en `scripts/harness_local.py`.
**No entra:** un perfil de Go en el arnés común, el CI y la revisión IA de los PR.

## Reglas

- **R-1** La puerta pasa formato, `go vet` para Mac y Linux, `staticcheck` si está, y los tests con el detector de
  carreras.
- **R-2** `docs/SPEC.md` sigue siendo la fuente de verdad del producto; cada spec de `docs/specs/` detalla un cambio.

## Criterios de aceptación

- **CA-1** Dado el repo recién arrancado, cuando corre `harness gate static`, entonces termina en verde.

## Diseño

Chequeos propios `go-format`, `go-vet`, `go-staticcheck`, `go-test` y `go-e2e` en `scripts/harness_local.py`.

## Plan de pruebas

| CA | Prueba |
|---|---|
| CA-1 | manual: `sh .github/hooks/harness gate static` |

## Impacto

El lanzador usa la versión que fija `harness.toml`. Si la instalada es otra, la baja con `uvx`.

## Preguntas abiertas

Ninguna.

## Decisiones

- **D-1** (al escribirla) ¿Cómo se comprueba Go sin perfil? → Con chequeos propios del repo (R-1).
  - Por qué: no obliga a publicar otra versión del arnés para empezar.
  - Otras opciones: B) añadir un perfil `go` a `Cosmas-Tech/.github`.

## Solución

_Pendiente: se escribe al desarrollar._

## Resultado

_Pendiente: se escribe al cerrar._

## Registro del ciclo

| Fecha | Fase | Resultado |
|---|---|---|
| 2026-12-25 | análisis | No hay perfil de Go: chequeos propios |
