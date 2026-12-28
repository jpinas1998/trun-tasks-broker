# AGENTS.md — trun

Guía para agentes de IA y para quien entre nuevo. Es un índice: reglas de una línea y punteros; el detalle vive en
`docs/` (presupuesto: `harness check agent-context`).

## Cómo se trabaja

- Ciclo de desarrollo (análisis → spec → desarrollo → pruebas → puerta → revisión → documentación → cierre):
  `docs/ciclo-de-desarrollo.md`. Specs en `docs/specs/`; decisiones de fondo en `docs/adr/`.
- Qué va a otro equipo, qué viaja y qué falta por resolver, por tipo de comando: `docs/casos.md`. Un caso nuevo se apunta
  allí.
- Puerta de calidad: `harness gate pre-commit` (hook de git), `harness gate feature` (el ciclo), `harness gate
  static`. Un chequeo en rojo se arregla: nunca `--no-verify` ni subir una línea base.
- Commits del usuario en inglés, Conventional Commits con ámbito, una línea, sin atribución a IA; sin push ni PR
  sin que se pida.

## Probar

- `make probar`: todo, con las e2e en cuatro grupos a la vez (un minuto). Con `go test`, siempre `-count=1`: las e2e
  compilan el binario por su cuenta y Go daría por buena la última vez.
- `go test -count=1 ./internal/...`: planificador, perfiles, hook, analizadores y configuración (segundos).
- `go test -count=1 ./e2e -run 'TestRemoto'`: criterios de aceptación con el binario real; cada prueba usa su propio
  `TRUN_HOME`, y `e2e/remoto_test.go` hace de varios equipos con distintos programas.
- `TRUN_CAPTURAS=carpeta go test -count=1 ./e2e -run TestNavegador`: el panel en un Chrome de verdad (`TRUN_CHROME`, o se
  salta), con una imagen de cada pantalla.
- `python3 e2e/ca02.py …`: CPU con 4 suites a la vez (RNF-01); el criterio formal son 30 minutos.
- `scripts/probar-en.sh usuario@equipo [patrón] [paquete…]`: las mismas pruebas en un Linux de verdad, sin instalar nada.
- Nunca pruebes contra `~/.trun` ni contra `~/.claude/settings.json`: usa `TRUN_HOME`, `CLAUDE_CONFIG_DIR` y
  `TRUN_SIN_SERVICIO=1`.

## Reglas que no se rompen

- `docs/SPEC.md` es la fuente de verdad: un cambio de alcance se escribe allí (10.6) antes que en el código.
- La salida y el exit code del comando no se alteran nunca; lo de trun va por stderr (`internal/cliente/salida.go`).
- Un fallo de trun no puede impedir trabajar: sin daemon se ejecuta en local, y el hook deja pasar si falla.
- Vincular, desvincular y borrar son de una persona: ningún camino nuevo los deja a un agente (0002, R-6).
- `internal/plan` y `internal/grupo` no tienen E/S ni reloj propio: lo que deciden se prueba allí.
- Nada se guarda en disco sin pasar por `texto.Censor` (RNF-14).
- Un proceso se termina con `proc.Terminate`, que alcanza a los nietos; nunca con un `kill` suelto.
