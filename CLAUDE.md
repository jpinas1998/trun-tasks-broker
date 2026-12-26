# trun-tasks-broker

trun es un broker local de trabajos pesados (tests, builds, scripts) para agentes de código.
Reparte el trabajo entre los equipos de una persona (Mac y Linux; Windows, después) y tiene un panel web.

## La especificación manda

- La especificación completa está en `docs/SPEC.md`. Es la única fuente de verdad del proyecto.
- Antes de implementar algo, lee los requisitos (RF-xx, RNF-xx), las pantallas (P-xx) y los criterios de aceptación (CA-xx) que le afectan.
- No implementes nada que no esté en la especificación. Si algo falta o es ambiguo, pregunta antes de escribir código.
- Si un cambio altera el alcance, un requisito o una pantalla, actualiza primero `docs/SPEC.md` (incluida su tabla de control de cambios, sección 10.6) y después el código.
- Cada commit y cada pull request indica los RF, RNF y CA que toca.
- Un hito (H1, H2, H3, sección 9.1) solo se da por cerrado cuando pasan todos sus criterios de aceptación.

## Decisiones ya tomadas

- Lenguaje: Go. Un solo binario `trun` que también actúa como `trund` y `trun hook`, con el panel web embebido.
- Entre equipos: conexión propia cifrada, por la red local antes que por Tailscale (`docs/adr/0001-canal-propio-entre-equipos.md`).
- Concurrencia por defecto: un trabajo por repo en cada máquina.
- Copia del código a otro equipo: un almacén git propio por carpeta en `~/.trun/objetos`; nunca se toca el repositorio de la persona (ni su `.git`) ni se empuja a GitHub (`docs/adr/0002-copia-con-un-almacen-git-propio.md`).

## Orden de trabajo

Los hitos de la sección 9.1: H1 (núcleo local), H2 (varios equipos y panel), H2b (Windows) y H3 (vigilante).

## Reglas para agentes

@AGENTS.md
