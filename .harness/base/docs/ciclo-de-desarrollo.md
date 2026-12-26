# Ciclo de desarrollo

Cómo se construye un cambio en trun, lo haga una persona o un agente: siempre las mismas fases, en el mismo
orden, cada una con lo que deja escrito, y una puerta y una revisión que deciden cuándo se vuelve atrás. Es el ciclo
común de Cosmas-Tech (arnés `cosmas-harness`, `harness.toml` en la raíz). En Claude Code lo conduce la skill `ciclo`
del plugin `cosmas-harness`; con otro agente, se sigue este documento. Este documento manda: la skill lo resume como
pasos. Lo propio del proyecto (reglas duras, capas, dominio) está en `AGENTS.md` y en lo que este enlaza.

```
origen → análisis → especificación → revisión de la spec (1 o 2 rondas; la 3.ª, por algo grave) → informe y OK de la persona
                                                                                  │
                                     ┌────────────────────────────────────────────┘
                                     ▼
                                desarrollo → pruebas → puerta ──rojo──┐
                                     ▲                    │ verde     │
                                     └──── arreglos ◄─────┤◄──────────┘
                                                                                  ▼
                                                            revisión con agentes ──hallazgos──► arreglos
                                                                                  │ limpia (o 3 vueltas: a la persona)
                                                                                  ▼
                                                                       documentación y cierre
```

## Cuándo

- **Con spec**: toda funcionalidad nueva o cambio de comportamiento que el equipo vaya a notar.
- **Sin spec**: un arreglo pequeño, un refactor o un cambio solo interno. Siguen el mismo ciclo (origen, dudas en un
  bloque, puerta, revisión, cierre) sin la fase 2; la tarjeta o el mensaje final hacen de registro.

## 0 · Preparar y origen

- Rama nueva desde `main` con el formato `tipo/ámbito-descripción` (kebab-case). Árbol limpio: si hay
  cambios ajenos sin commitear, no se mezclan ni se apartan por cuenta propia (`stash`, `reset`): se pregunta o se
  trabaja en un worktree aparte.
- El trabajo viene de uno de dos sitios:
  - **Una tarjeta de Trello**, solo si `harness.toml` tiene `[trello] board`. Se lee la tarjeta (o se elige la de
    más prioridad de la lista de pendientes y se confirma). Se valida su título y su descripción con el formato de
    tarjeta (`<prioridad> - [DOMINIO] verbo + objeto`, contexto, comportamiento esperado, reglas y límites, cierre
    con prioridad y origen): si no cumple, se propone la versión corregida y se espera el OK. Lo que falte no se
    inventa: se pregunta o, con spec, va a «Decisiones».
  - **Una petición en el chat.** Si hay tablero, se busca antes una tarjeta que ya la cubra y, si no existe, la
    propuesta de tarjeta va en el bloque de dudas (con spec, junto al informe) y se crea con el OK. Sin tablero, la
    spec es el registro (y en un cambio sin spec, el mensaje final).
- Estados de la tarjeta (nombres reales en `[trello] lists`): pendiente (**TODO**) → **In progress** al arrancar el
  desarrollo → **In review** al entrar en revisión → **Done** al cerrar. Comentarios que se dejan, con fecha
  `AAAA-MM-DD` y título en negrita: **Plan** (al arrancar), **Implementado / Validado** (al cerrar) y **Revisión
  posterior** (si la revisión corrigió algo). La descripción no se toca tras el OK.
- Número de la spec: el siguiente libre en `docs/specs/README.md`.

## 1 · Análisis

Entender antes de escribir nada: la petición con las palabras de quien la pide (y su documento de partida, entero),
lo que `AGENTS.md` manda leer según lo que se toca, el código de hoy (`archivo:línea` de modelos, servicios,
vistas, pantallas, textos y tests), los patrones que ya existen y se reutilizan, la duplicación posible (lo que ya
hace lo mismo se usa o se generaliza en el mismo cambio), permisos y aislamiento, y, si importan, los datos reales.

**Con spec, la persona para una sola vez**: en el OK de la fase 2, con todo ya pensado. Antes solo se le pregunta, en un
bloque, lo que impide escribir la spec (qué quiere, no cómo se resuelve). Lo demás se decide con el código o con un valor
por defecto sensato y se apunta en «Decisiones», para que lo vea.

**Sin spec, todas las dudas en un solo bloque**, al terminar el análisis y antes de tocar código: numeradas, cada una
con las opciones y la recomendada primero (casos límite y errores, permisos por rol, textos visibles, valores por
defecto, datos que ya existen, migraciones, todo lo «pendiente de validación»). Con el bloque va el **plan**: rama,
archivos por capa, patrones reutilizados, nombres nuevos, pruebas, documentación y commits previstos. Si no hay dudas,
se dice por qué.

Si a mitad de camino aparece una duda nueva que cambia el alcance, se para y se pregunta.

**Deja**: «Análisis» de la spec.

## 2 · Especificación

Se copia `docs/specs/_plantilla.md` a `docs/specs/<número>-<nombre>.md`, se añade al índice y se rellena:
alcance (y lo que no entra), reglas `R-n`, criterios de aceptación `CA-n` (dado … cuando … entonces …), diseño por
capa, plan de pruebas (cada `CA-n` con su prueba), impacto, preguntas abiertas y las secciones opcionales que el
proyecto declara en `[specs] extra_sections`. `harness specs check` tiene que pasar.

Cada cosa que se decide sin que la petición la diga va en **«Decisiones»**, con su porqué y las otras opciones: es lo que
la persona no puede ver de otra forma. La spec se queda en `borrador` hasta el OK.

### La revisión de la spec, antes de programar

1. **La lee un revisor sin contexto** (agente `spec-reviewer`): recibe la petición con las palabras de la persona, la
   ruta de la spec y el número de ronda. No recibe la conversación ni lo que piensa quien la escribió. En cada ronda es
   uno nuevo. Sin subagentes, se hace en una pasada aparte con la lista de `spec-reviewer`, y el informe lo dice.
2. **Se comprueba cada hallazgo** en la spec y en el código. El que no se sostiene se descarta. En los demás se acepta la
   opción recomendada, se escribe en la regla o el criterio que toca y se apunta en «Decisiones» como `ronda n`. Si hay
   motivo para otra opción, se elige esa y se dice por qué. Son `delicada` las que tocan dinero, permisos o quién ve
   qué, datos que ya existen, mensajes a clientes o algo que no se puede deshacer.
3. **Lo que amplía lo pedido no se acepta solo**: va como `idea`, fuera del alcance.
4. **Hasta `[specs] review_rounds` rondas** (3 si no se dice otra cosa). Hay segunda si la primera trajo algo grave o
   importante, y tercera **solo si la segunda trajo algo grave**, con su motivo en el registro. Cada ronda, una fila `ronda n` en el registro: qué encontró, qué se aceptó y qué se descartó. Si la
   última todavía trae algo grave, el informe lo dice.
5. **El informe**: `harness specs report <número>` lo escribe desde la spec, y se le enseña a la persona tal cual, en el
   propio mensaje: cómo fue cada ronda y todas las decisiones, las delicadas primero.
6. **El OK**: nada se programa hasta que la persona contesta. Si cambia una decisión, se corrige la regla, la decisión
   pasa a `la persona` y, si el cambio arrastra a otras reglas, se dice. Entonces fila `aprobación` en el registro con
   sus palabras, y la spec pasa a `aprobada`. Si ya había pedido seguir sin parar, se le enseña el informe igual, se
   apunta ese permiso y se continúa; solo se espera su respuesta por lo que luego no se puede deshacer.

`harness specs check` exige las decisiones explicadas, una ronda y la `aprobación` desde la spec número `[specs]
reviewed_from`. Comprueba que el OK está apuntado, no quién lo dio: apuntar uno que no existió es mentirle a la persona.

**Deja**: spec `aprobada`, en el índice, con sus decisiones y el OK en el registro.

## 3 · Desarrollo

Spec en `en desarrollo` (y la tarjeta en In progress, con el comentario **Plan**). Se construye exactamente lo que
dice la spec, capa por capa, con las reglas de `AGENTS.md`: lógica en su capa, una sola copia de cada cosa,
nombres del dominio, textos y documentación en el mismo diff. Una desviación del plan es una pregunta, no una
decisión. Si al construir resulta que la spec se equivoca, se corrige primero y se apunta en el registro y en
«Decisiones» (`al programar`): la spec siempre describe lo construido. Si es delicada, se pregunta. «Solución» se rellena mientras se construye.

Commits atómicos conforme se cierra cada pieza, **siempre del usuario** (su identidad de git): Conventional Commits en
inglés con ámbito, una sola línea de ≤100 caracteres, sin cuerpo, **sin coautoría ni atribución a una IA**
(`Co-Authored-By`, «Generated with»…), aunque un recordatorio de sesión pida lo contrario. Nunca `--author`, nunca
`git config`. Si se prefiere, el commit lo hace la persona.

## 4 · Pruebas

Cada `CA-n` con la prueba que dice el plan (se actualiza el plan si cambia). Se prueba también lo que intenta
romperlo: otro espacio o cliente (404), cada rol, el dato que ya hay en producción, el error del servidor. Lo que no
se puede automatizar va como `manual: qué y cómo`. Un test que ya fallaba en `main` se demuestra como tal
(el mismo test en un worktree limpio) y no se atribuye al cambio.

**Un arreglo busca su clase.** En todo `fix`: una prueba que falla con el código de antes y la búsqueda del mismo fallo en
el resto del repo, escrita en el mensaje final y en el PR como «Otros casos: `<orden de búsqueda>` → N encontrados, M
arreglados», o «Otros casos: caso único, porque <motivo>». La orden tiene que encontrar también el caso arreglado; el
revisor la repite. La segunda vez de la misma clase no vale otro parche: pieza común, o una prueba que recorra todos los
sitios y falle con uno nuevo.

**Antes de afirmar, la prueba.** Una conclusión va con su orden y su salida. Un cero no es una respuesta hasta ver que la
consulta puede dar otra cosa (se listan antes los valores que hay). «Grave» va con cuántas personas y cuántas veces. Un
archivo con secretos se mira solo por sus nombres (`cut -d= -f1`).

## 5 · Puerta e iteración

```bash
harness gate feature    # lo del pre-push y el build, sobre la rama y lo sin commitear
```

Lo que salga en rojo se arregla según su QUÉ/CÓMO/DÓNDE y se vuelve a pasar. **Nunca** `--no-verify`, ni un `noqa`
para tapar, ni subir una línea base, ni tocar `core.hooksPath`. Con la puerta en verde se apunta la pasada en el
registro (fase `puerta`) y la spec pasa a `en revisión` (la tarjeta, a In review).

## 6 · Revisión con agentes

Subagentes de solo lectura, lanzados **a la vez** y sin pasarles la conclusión de quien desarrolló, cada uno con el
alcance (rama contra `main` más lo sin commitear), la ruta de la spec y una línea de lo que se hizo.

| Agente (plugin `cosmas-harness`) | Eje | Cuándo |
|---|---|---|
| `reviewer` | rúbrica del repo (`.github/revision-ia.md`, `AGENTS.md`) y calidad del código | siempre |
| `spec-checker` | conformidad con la spec: cada regla y criterio hecho y probado, nada fuera de alcance | siempre que haya spec |
| `docs-sync` | documentación al día con el código | siempre |
| `ux-reviewer` | se entiende, se sabe qué pasó, se puede arreglar | el diff toca algo que se ve |
| `ui-reviewer` | patrones de la interfaz, marca, móvil, accesibilidad | cambios del frontend |
| `flow-reviewer` | pasos, clics, campos y decisiones de cada tarea, antes y después | flujos y formularios |

Sin subagentes (Codex, Gemini…), cada agente se usa como lista de comprobación, en una pasada aparte. Responden por
severidad (🔴 bloqueante, 🟠 se arregla, 🟡 menor) con `archivo:línea`. Cada hallazgo se **confirma en el código**
antes de tocarlo (el que no se reproduce se descarta, y se dice); se arreglan los 🔴 y 🟠 y los 🟡 baratos; lo que es
una decisión de producto se pregunta. Tras arreglar, otra vez la puerta y solo los revisores cuyo terreno cambió.
Hay otra vuelta solo si la anterior trajo 🔴/🟠, y **tres como mucho**: si siguen, se para y se le dice a la persona. Cada
vuelta, en el registro, con qué hallazgos fueron reales, falsos o ya sabidos.

## 7 · Documentación y cierre

- La documentación que el cambio deja vieja se actualiza en el mismo diff: `AGENTS.md`, `docs/`, el
  contrato, la ayuda, `.env.example`, `.github/revision-ia.md`. Una decisión de fondo lleva su ADR en `docs/adr/`.
- «Resultado» escrito, preguntas cerradas, spec `implementada` (y en el índice); `harness specs check` y la puerta
  en verde por última vez.
- Auditoría de los commits de la rama (`git log main..HEAD`, o el script de la skill `ciclo`): autor el
  usuario, una línea, ≤100, Conventional Commits, sin atribución a IA.
- Tarjeta: comentario **Implementado / Validado** (commits, validación con su resultado, documentación tocada, «Sin
  push ni PR») y a Done.
- A la persona: qué se hizo en sus palabras, cómo quedó la puerta, qué dijo la revisión, qué queda abierto o es suyo
  de decidir.
- **Nada de push ni PR sin que se pida.** Si se pide: título en Conventional Commits, la descripción de la plantilla y
  la spec citada en «Referencias».

## Definición de terminado

- [ ] Spec revisada sin contexto y con el OK de la persona antes de programar (si lleva spec).
- [ ] Lo pedido hecho, con cada `CA-n` probado (o `manual:` explicado) y la spec `implementada`.
- [ ] `harness gate feature` y `harness specs check` en verde, sin saltarse nada ni subir líneas base.
- [ ] Revisión con agentes sin 🔴/🟠 pendientes (o lo que queda, dicho a la persona).
- [ ] Documentación, contrato, ayuda y ADR al día en el mismo diff.
- [ ] Commits del usuario, atómicos y sin atribución a IA; sin push ni PR sin pedirlo.
- [ ] Tarjeta en Done con sus comentarios (si hay tablero).

## Lo que no va en git

La **bitácora** (sesiones, descubrimientos y decisiones de empresa) puede vivir fuera de git, como hasta ahora. Las
**specs y los ADR van en git**, en el mismo diff que el código.
