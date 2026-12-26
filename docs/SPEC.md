# trun — Especificación funcional y técnica v1

Versión 1.4.8 · 26/12/2026 · Joaquín

> Este fichero es el original desde la 1.3. La 1.2 está en https://claude.ai/artifact/FcmqK1GLuEUazTgT43Q2vr

## 1. Propósito, alcance y principios

trun es un broker local de trabajos pesados: todo test, build o script que consuma mucha CPU pasa por un único punto que decide cuándo y en cuál de tus equipos se ejecuta, para que la CPU de cada uno se mantenga por debajo del 90 % y los agentes no se pisen entre sí.

Este documento es la referencia única para desarrollar y validar la versión 1. Todo requisito tiene un identificador (RF-xx, RNF-xx, P-xx) y un criterio de aceptación; un cambio de alcance solo es válido si se registra en el control de cambios (sección 10).

### 1.1 Problema

- Varios agentes de código (Claude Code, Codex) trabajan en paralelo en un equipo y lanzan baterías de tests a la vez.
- Cada runner usa por defecto todos los núcleos (pytest -n auto, Jest, Vitest, flutter test, next build), así que N agentes × N núcleos saturan la CPU.
- La RAM dejó de ser el cuello de botella; ahora lo es la CPU, y el equipo se vuelve inutilizable para otras tareas.
- Hay otros equipos encendidos, con cualquier sistema, cuya capacidad no se aprovecha.

### 1.2 Objetivos

1. Mantener la CPU total de la máquina de trabajo por debajo del 90 % mientras se ejecutan trabajos pesados.
2. Centralizar la ejecución de tests, builds y scripts pesados de Python, TypeScript/Next.js y Flutter en un único punto de control.
3. Repartir el trabajo entre todos los equipos vinculados, en el orden que elija la persona, y seguir en local cuando no haya otro.
4. Obligar a los agentes a usar trun sin depender de que lo recuerden.
5. Ofrecer una interfaz gráfica para ver y controlar en tiempo real qué se ejecuta, dónde y por qué.
6. Ser genérico: añadir otro equipo, con el sistema que sea, no debe requerir cambios de código ni que la persona piense en su sistema.

### 1.3 Plataformas

De cara a la persona, todos los equipos son iguales. Por dentro:

- macOS 14 o posterior en Apple Silicon, y Ubuntu 22.04 o posterior: en la v1, los dos mandan y reciben trabajos.
- Windows: en la v1, justo después de los anteriores (hito H2b), cuando haya un equipo donde probarlo. La conexión, el panel y la configuración ya lo contemplan.

### 1.4 Principios innegociables

1. **Transparente para el agente:** `trun <comando>` se comporta como `<comando>`: misma salida y mismo exit code, solo que espera turno.
2. **Nunca bloquear para siempre:** si trun falla o el daemon no responde, el trabajo se ejecuta en local con prioridad baja y se avisa.
3. **Reparto por núcleos y CPU, no por "máquina libre":** varios trabajos comparten máquina según los núcleos concedidos.
4. **Proteger siempre la máquina del usuario:** todo trabajo local se lanza con prioridad baja del sistema operativo.
5. **No tocar el repositorio del usuario:** ni ramas, ni índice, ni stash, ni commits visibles, ni GitHub.
6. **Equipos iguales:** el mismo paquete en todos; cualquiera puede mandar y recibir trabajos, y el orden lo pone la persona.
7. **Una sola fuente de verdad:** la CLI, el panel y el icono de la barra muestran el mismo estado, que sale de la API del daemon.

## 2. Glosario

| Término | Definición |
| --- | --- |
| Trabajo | Una ejecución de un comando pesado que pasa por trun (un test, un build, un script). Tiene id, perfil, núcleos pedidos y concedidos, máquina, estado y resultado. |
| Trabajo compuesto | Un trabajo partido en trozos (shards) que se ejecutan en paralelo, en una o varias máquinas, y devuelven un resultado agregado (v2). |
| Perfil | Regla que reconoce un tipo de comando y fija sus núcleos por defecto, si puede ir a remoto, sus salidas y su política de vuelta a local. Perfiles base: test, build, script, docker, interactivo. |
| Runner | La herramienta que ejecuta el trabajo: pytest, Vitest, Jest, Playwright, flutter test, dart test, next build, tsc. |
| Equipo (máquina, nodo) | Un ordenador con trun instalado, con cualquier sistema. |
| Grupo | Los equipos vinculados entre sí. Comparten el orden, los nombres y los ajustes. |
| Orden | La lista que ordena la persona: con «En mi orden», cada trabajo va al primero que puede con él; con «Al más libre», al que más núcleos libres tiene. |
| Canal | La conexión propia y cifrada entre dos equipos vinculados, por la wifi o por Tailscale. |
| Coordinador | El `trund` de la máquina donde nace un trabajo. Decide dónde se ejecuta. Cualquier nodo puede serlo. |
| Worker | Nodo que ejecuta trabajos de otros. Todos tienen `trund`. |
| trun | El comando (cliente). Pide turno, lanza el trabajo y devuelve salida y exit code. |
| trund | El servicio (daemon). Uno por máquina: admisión, cola, medición de CPU, API, panel y comunicación con otros nodos. |
| Admisión | La decisión de dejar arrancar un trabajo de la cola. |
| Presupuesto de núcleos | Núcleos que cada máquina reserva para trabajos de trun (por defecto el 75 %). |
| Histéresis | Regla de dos umbrales: por encima de 85 % de CPU se dejan de admitir trabajos; se vuelve a admitir por debajo de 70 %. |
| Concesión (lease) | Reserva de núcleos para un trabajo. Dura lo que la conexión de quien lo lanza, también entre máquinas: si se pierde, se libera. |
| Instantánea | Copia del árbol de trabajo (incluidos cambios sin commitear) como objeto git en un almacén propio de trun, sin escribir en el repo del usuario. |
| Directorio de trabajo remoto | Copia persistente de un repo en el worker, una por equipo de origen y carpeta: `~/.trun/work/<equipo>-<huella>/<repo>@<worktree>-<huella>`. La del equipo sale de su clave, y la otra, de la ruta. |
| Vuelta a local (fallback) | Ejecutar un trabajo donde se lanzó, porque ningún otro equipo puede con él o se cortó dos veces. |
| Hook | Script `PreToolUse` de Claude Code que bloquea comandos pesados lanzados sin trun. |
| Vigilante | Función de `trund` que detecta procesos pesados que no pasaron por trun, les baja la prioridad y propone una regla. |
| Capacidades | Lo que una máquina anuncia que tiene: SO, arquitectura y herramientas (python, node, flutter, docker, ios…). |

## 3. Arquitectura

Cada máquina ejecuta el mismo paquete: el comando `trun` y el servicio `trund`. El `trund` de la máquina donde nace un trabajo lo coordina, y cualquier otro equipo vinculado puede ejecutarlo.

### 3.1 Componentes y despliegue

```mermaid
flowchart LR
  subgraph MAC["Equipo donde se lanza (coordinador)"]
    A1["Agentes + hook"] --> T1["trun (comando)"] --> D1["trund (servicio)<br/>admisión, cola, CPU, concesiones<br/>vigilante, historial, API 127.0.0.1:7878"]
    P1["Panel web + barra de menús"] --> D1
  end
  subgraph LNX["Otro equipo del grupo (worker)"]
    A2["Agentes + hook (opcional)"]
    D2["trund (servicio)<br/>admisión y límites propios"] --> W2["Espejos y directorios<br/>~/.trun/work/equipo/repo@worktree"]
  end
  D1 -. "canal cifrado :7879" .- D2
```

La línea discontinua es la única conexión entre equipos: el canal propio de trun (7.4), por el que viajan los latidos, las reservas de núcleos, la instantánea del código y la salida del trabajo. Cualquiera de los dos puede abrirlo.

| Componente | Responsabilidad | Requisitos |
| --- | --- | --- |
| Hook de agentes | Bloquea comandos pesados sin trun y propone el comando corregido. | RF-58 a RF-62 |
| `trun` (comando) | Clasifica el comando, pide turno, ajusta workers, aplica el límite del SO, lee el proyecto para copiarlo, escribe sus salidas, lanza y devuelve salida, exit code y resumen. | RF-01 a RF-33, RF-63 a RF-68 |
| `trund` (servicio) | Admisión y cola, medición de CPU, concesiones, selección de máquina, transporte de la copia, vigilante, historial, API y panel. | RF-13 a RF-23, RF-35 a RF-57, RF-69 a RF-76 |
| Canal entre equipos | Dentro de `trund`: comprueba la clave del otro, recibe trabajos y devuelve la salida. | RF-36, RF-41, 7.4 |
| Panel web | Interfaz gráfica servida por `trund` en `127.0.0.1:7878`. | Sección 8 |
| Icono de la barra | Resumen en la barra de menús de macOS (SwiftBar o xbar en la v1). | P-03 |
| Almacén | `~/.trun/`: configuración, historial SQLite, registros, espejos y directorios de trabajo. | 6.1 |

### 3.2 Flujo de un trabajo

```mermaid
flowchart TD
  C["Comando pesado (test, build, script)"] --> P["Clasificar perfil"] --> AD["Admitir y elegir máquina<br/>núcleos libres, CPU, latido, capacidades"]
  AD -- "ningún otro puede, o trabajo corto" --> L["Local: nice / taskpolicy -b, workers ajustados"]
  AD -- "el primero de tu orden con sitio" --> R["Remoto: instantánea git + dependencias"] --> S["Ejecutar allí (límites, rutas locales)"]
  S -. "si se corta: otro equipo, y después local" .-> AD
  L --> RES["Resultado al agente: misma salida, exit code y resumen"]
  S --> RES
```

La admisión es el corazón del sistema. Si un equipo se corta a mitad de un trabajo, este se relanza una vez en el siguiente y, si vuelve a cortarse, donde se lanzó (RF-53).

### 3.3 Regla de admisión

El coordinador la evalúa cada 0,5 s y cada vez que llega o termina un trabajo, para el primer trabajo de la cola que se pueda mover:

1. Descarta los equipos sin conexión, con «Usar» apagado, con otra versión de trun, sin las capacidades que exige el trabajo o marcados para ese proyecto (RF-93).
2. Descarta las que ya ejecutan un trabajo del mismo repo (o del mismo worktree, si el proyecto lo configura así). Dos trabajos del mismo repo sí pueden correr a la vez en máquinas distintas.
3. Descarta las que tienen la CPU frenada (por encima de `cpu_high` y aún sin bajar de `cpu_low`), salvo que no ejecuten nada: entonces admiten uno con 1 núcleo.
4. Descarta las que no tienen al menos 1 núcleo libre en su presupuesto. Si la elegida ha admitido algo hace menos de `admit_spacing_s`, se la espera; no se salta a otra.
5. Elige según RF-47 y pide al elegido `min(pedidos, libres)` núcleos. Cada equipo decide sobre sí mismo: si dice que no, se pasa al siguiente.
6. Si no queda ninguno, el trabajo sigue en cola con su motivo visible, sin retener a los de detrás que caben en equipos que a él no le sirven.

## 4. Requisitos funcionales

Hay 98 requisitos: 87 son de la v1 (RF-76 solo en parte), 9 de la v2 y 2 están retirados. Cada uno es verificable con los criterios de la sección 9. "Debe" significa obligatorio en la versión indicada.

### 4.1 Cliente y ejecución

| ID | Requisito | Versión |
| --- | --- | --- |
| RF-01 | `trun [opciones] [VAR=valor…] <comando>` debe ejecutar el comando en el directorio actual y devolver su salida estándar y de error en directo, sin alterarla. | v1 |
| RF-02 | El exit code de trun debe ser el del comando. Si el comando muere por una señal N, debe devolver 128+N. | v1 |
| RF-03 | Mientras espera turno, trun debe imprimir en stderr su posición en la cola, los trabajos en ejecución, la CPU y el motivo de la espera, como máximo una vez cada 15 s o al cambiar la posición. | v1 |
| RF-04 | Al empezar, trun debe imprimir una línea `[trun] ▶` con perfil, máquina, núcleos, límite del SO, tiempo de espera y comando final si difiere del original. | v1 |
| RF-05 | `--timeout S` debe terminar el árbol completo de procesos al superar S segundos (SIGTERM, y SIGKILL tras 10 s) y devolver 124. | v1 |
| RF-06 | `--max-wait S` debe abandonar la cola tras S segundos y devolver 75 con un mensaje que indique reintentar. | v1 |
| RF-07 | `--cores N` debe pedir N núcleos en lugar de los del perfil, limitado al presupuesto de la máquina. | v1 |
| RF-08 | `--local` debe forzar la ejecución en local, `--host <nombre>` en una máquina concreta y `--no-rewrite` desactivar el ajuste de flags. Un agente da el motivo con `--reason`, que queda en el historial. Sin él, el hook lo bloquea (RF-58); sin hook, como en un script, si podría ir a otro equipo se avisa (`LOCAL_FORCED`) y se ejecuta igual. | v1 |
| RF-09 | `--dry-run` debe mostrar máquina, núcleos, comando final, límite del SO y el motivo de la decisión, sin ejecutar nada. | v1 |
| RF-10 | Ctrl-C, SIGTERM y SIGHUP sobre trun deben llegar al comando y a todos sus descendientes, en local y en remoto. | v1 |
| RF-11 | Si el daemon local no responde en 3 s, trun debe arrancarlo. Si sigue sin responder, debe ejecutar en local con prioridad baja y avisar. | v1 |
| RF-12 | Un trun lanzado dentro de un trabajo ya admitido (por ejemplo, `npm test` que llama a `trun pytest`) no debe volver a encolarse. | v1 |

### 4.2 Admisión y cola

| ID | Requisito | Versión |
| --- | --- | --- |
| RF-13 | Cada máquina debe tener un presupuesto de núcleos para trun, por defecto `floor(núcleos lógicos × 0,75)` y configurable como fracción o número. | v1 |
| RF-14 | Un trabajo solo debe admitirse si quedan núcleos libres en el presupuesto. Recibe lo que pidió o lo que quede libre, lo que sea menor. | v1 |
| RF-15 | La admisión debe usar histéresis sobre la CPU total: no admitir por encima de `cpu_high` (85 %) y volver a admitir por debajo de `cpu_low` (70 %). | v1 |
| RF-16 | Entre dos admisiones en la misma máquina deben pasar al menos `admit_spacing_s` segundos (1,5 s), para que la medida de CPU refleje el trabajo anterior. | v1 |
| RF-17 | Si la CPU está por encima del umbral pero no hay ningún trabajo en ejecución, debe admitirse uno con 1 núcleo, para que la cola no se detenga del todo. | v1 |
| RF-18 | Por defecto debe ejecutarse un solo trabajo a la vez por proyecto en cada equipo, aunque venga de worktrees o equipos distintos, para evitar choques de base de datos y puertos. Son el mismo proyecto si comparten `[proyecto] nombre` o, sin él, `origin`. Debe poder configurarse por proyecto a "por worktree" o a N. | v1 |
| RF-19 | La cola de cada equipo debe ser FIFO. Un trabajo que espera no debe impedir que avancen otros que caben en equipos que a él no le sirven, ni los de otros proyectos. | v1 |
| RF-20 | Si un cliente desaparece (proceso muerto, conexión cerrada), su concesión debe liberarse en menos de 2 s en local. | v1 |
| RF-99 | Al reiniciarse `trund`, los trabajos en marcha siguen y se vuelven a contar. Hasta que vuelven todos, o pasan 5 s, no se admite ninguno nuevo, tampoco de otro equipo. | v1 |
| RF-21 | La cola debe poder pausarse y reanudarse. En pausa, los trabajos en curso terminan y no se admiten nuevos. | v1 |
| RF-22 | Debe poder cancelarse un trabajo en cola o en ejecución y subirse un trabajo en la cola. | v1 |
| RF-23 | El presupuesto y los umbrales deben poder cambiarse en caliente, sin reiniciar el daemon. | v1 |

### 4.3 Límites del sistema operativo y ajuste de runners

| ID | Requisito | Versión |
| --- | --- | --- |
| RF-24 | En macOS, todo trabajo local debe lanzarse con `nice -n 10`, o con `taskpolicy -b` (solo E-cores) cuando la CPU supere `mac_background_above` (60 %). La política debe ser configurable: auto, background, nice o none. | v1 |
| RF-25 | En Linux, todo trabajo debe lanzarse dentro de `systemd-run --user --scope` con `CPUQuota = núcleos × 100 %` y `CPUWeight = 20`. Si systemd no está disponible, con nice. | v1 |
| RF-26 | trun debe ajustar los workers al número de núcleos concedidos: pytest `-n N` y Django `--parallel N` (si ya los usan), Jest `--maxWorkers=N`, Vitest `--maxWorkers=N`, Playwright `--workers=N`, Flutter y Dart `--concurrency=N`. | v1 |
| RF-27 | trun debe exportar `TRUN_CORES=N`, `PYTEST_XDIST_AUTO_NUM_WORKERS=N`, `DJANGO_TEST_PROCESSES=N` y, salvo que se desactive, `OMP_NUM_THREADS`, `MKL_NUM_THREADS`, `OPENBLAS_NUM_THREADS`, `NUMEXPR_NUM_THREADS` y `VECLIB_MAXIMUM_THREADS` a 1. | v1 |
| RF-28 | Lo que va detrás de `--` en el comando no debe modificarse. | v1 |

### 4.4 Perfiles y clasificación

| ID | Requisito | Versión |
| --- | --- | --- |
| RF-29 | trun debe reconocer el runner real aunque vaya detrás de `VAR=x`, `env`, `time`, `nice`, `timeout`, `npx`, `pnpm exec`, `uv run`, `poetry run` o `python -m`. | v1 |
| RF-30 | Debe incluir los perfiles base `test`, `build` y `script`, y el perfil `interactivo` (servidores de desarrollo, watch, simuladores), que nunca va a remoto. | v1 |
| RF-31 | Cada perfil debe definir patrones, núcleos por defecto, si puede ir a remoto, capacidades exigidas, política de vuelta a local y salidas. | v1 |
| RF-32 | Los perfiles deben poder ampliarse o sobrescribirse en la configuración global y en `.trun.toml` de cada repo. | v1 |
| RF-33 | Deben poder definirse tareas con nombre en `.trun.toml` (`trun test`, `trun e2e -- tests/auth`), con marcador `{args}` y descripción. `trun tasks` las lista. | v1 |
| RF-34 | Perfil `docker`: `docker build` en otro equipo, por el canal. | v2 |

### 4.5 Ejecución remota y sincronización

| ID | Requisito | Versión |
| --- | --- | --- |
| RF-35 | Para ejecutar en otro equipo, trun debe crear, al empezar el trabajo, una instantánea del árbol de trabajo (incluidos cambios sin commitear y ficheros nuevos no ignorados), sin modificar la rama, el índice, el stash ni la carpeta `.git` del usuario. | v1 |
| RF-36 | La instantánea debe enviarse por el canal a un repo espejo del otro equipo, solo con las diferencias y sin el historial de commits. Nunca debe enviarse a GitHub ni a ningún remoto del usuario. | v1 |
| RF-37 | El otro equipo debe mantener un directorio de trabajo persistente por equipo de origen y carpeta, y dejar en él la instantánea, sin restos del trabajo anterior. Si el proyecto usa git, allí debe ser un repositorio propio y desechable, con los mismos ficheros y sin ningún commit. | v1 |
| RF-38 | El worker debe conservar los directorios que solo existen en él (`.venv`, `node_modules`, `.dart_tool`, cachés). | v1 |
| RF-39 | Si cambia el hash de un lockfile (`uv.lock`, `poetry.lock`, `Pipfile.lock`, `requirements*.txt`, `package-lock.json`, `npm-shrinkwrap.json`, `pnpm-lock.yaml`, `yarn.lock`, `pubspec.lock`; sin ninguno, `package.json` o `pubspec.yaml`), el worker debe ejecutar antes el comando de instalación del proyecto (detectado o definido en `.trun.toml`). npm, en la versión exacta que fije `package.json`. | v1 |
| RF-40 | Los directorios de dos orígenes distintos (equipo, ruta o worktree) nunca deben coincidir ni mezclarse. | v1 |
| RF-41 | La salida del trabajo remoto debe llegar por el canal, con stdout y stderr separados y en directo, salvo mientras se comprueba un equipo por primera vez (RF-93), y el exit code debe ser el del comando. | v1 |
| RF-42 | En la salida, las rutas absolutas del directorio remoto deben reescribirse a las locales equivalentes; en el comando, las del proyecto, a las remotas. | v1 |
| RF-43 | `trun prune` y una limpieza automática deben borrar los directorios remotos de worktrees eliminados o sin uso en `work_ttl_days` (30). | v1 |
| RF-44 | Una carpeta que no es un repo git debe copiarse con el mismo mecanismo, con su índice fuera de ella y exclusiones por defecto (`node_modules`, `.venv`, cachés y los `.env*` menos `.env.example`). La carpeta personal y las de más de 500 MB no se copian. | v1 |
| RF-45 | Al terminar, pase o falle, deben volver los ficheros de `salidas` y los que el comando nombra (`--junitxml`, cobertura), sin sobrescribir lo que git sigue ni lo que cambie aquí mientras tanto; los demás que cambien se nombran. De lo declarado vuelve lo creado o cambiado, sin borrar nada; lo conocido sustituye la carpeta entera. Un build o un script sin salidas conocidas, o un build con un `.env` ignorado y sin declarar, no debe ir a otro equipo. | v1 |

### 4.6 Selección de máquina y vuelta a local

| ID | Requisito | Versión |
| --- | --- | --- |
| RF-46 | El coordinador debe descartar los equipos sin las capacidades exigidas: las de `requiere`, las del runner y el lockfile, y macOS para lo que solo existe allí (`xcodebuild`, builds de iOS). | v1 |
| RF-47 | Con «En mi orden» debe elegir el primero de la lista que pueda dar todos los núcleos pedidos y, si ninguno puede, el primero con alguno libre. Con «Al más libre», el que más tenga. Un trabajo que suele durar menos de `local_preference_s` (20 s) se queda donde se lanza, si hay sitio. | v1 |
| RF-48 | trun debe elegir solo la red entre dos equipos: la red local si responde, y Tailscale solo si no. Se prueban a la vez, con un margen de 500 ms para abrir el puerto y 2 s para validar la local, y se vuelve a la local en menos de 40 s. Las direcciones se descubren solas, y basta con que uno de los dos pueda abrir la conexión. | v1 |
| RF-49 | Los trabajos deben correr con el entorno del terminal de la persona en cada equipo, que `trund` lee al arrancar y cada hora, con las herramientas del proyecto (`.venv/bin`, `node_modules/.bin`) delante. | v1 |
| RF-50 | Las máquinas deben enviarse latidos cada 5 s. Una máquina sin latido durante 15 s debe marcarse como caída y quedar fuera de la selección. | v1 |
| RF-51 | El sitio que un equipo da a un trabajo de otro debe durar lo que dura la conexión que lo pidió, y soltarse a los 20 s como mucho de perderla. | v1 |
| RF-52 | Si ningún otro equipo puede con el trabajo y la política lo permite, debe ejecutarse donde se lanzó, y decirlo. | v1 |
| RF-53 | Si la conexión se corta a mitad de un trabajo remoto, trun debe relanzarlo una vez en el siguiente equipo con sitio y, si vuelve a cortarse, donde se lanzó, avisándolo en la salida y en el panel. Un script no se repite salvo que su perfil lo permita. | v1 |
| RF-54 | La política de vuelta a local debe configurarse por perfil o proyecto: `permitir` (por defecto), `prohibir` (nunca donde se lanzó; pasada la espera de RF-55, 75) o `avisar` (ejecutar y marcar como "no equivalente" lo que volvió porque ningún otro pudo). | v1 |
| RF-55 | Mientras un trabajo espera, debe decirse qué trabajos o qué equipo lo retienen. Al único equipo que puede, si ahora no recibe trabajos (sin conexión, «Usar» apagado, otra versión o poco disco), se le espera `espera_equipo_s` (600 s) como mucho. | v1 |
| RF-56 | `trun unlock <equipo>` debe soltar los sitios dados o pedidos entre los dos cuyo trabajo ya no exista. | v1 |
| RF-57 | Retirado en la 1.4: todos los equipos llevan `trund`. | — |

### 4.7 Integración con agentes

| ID | Requisito | Versión |
| --- | --- | --- |
| RF-58 | `trun hook` debe funcionar como hook `PreToolUse` de Claude Code. Si un comando Bash contiene un segmento de perfil pesado sin `trun`, debe bloquearlo (exit 2) y devolver por stderr el comando corregido con `trun` delante, y que el equipo lo elige trun: sin `--local` ni `--host`. También bloquea `trun --local` sin `--reason` (RF-08). | v1 |
| RF-59 | El hook debe analizar comandos compuestos (`&&`, `\|\|`, `;`, `\|`, saltos de línea, subshells) y no confundir `2>&1` con un separador. | v1 |
| RF-60 | `trun setup` debe instalar el hook en el `settings.json` de cada carpeta de Claude Code (`~/.claude` y la de `CLAUDE_CONFIG_DIR`) sin borrar otros hooks, con copia de seguridad, y opcionalmente ampliar los timeouts de Bash de Claude Code. | v1 |
| RF-61 | trun debe proporcionar un bloque de instrucciones para `CLAUDE.md` y `AGENTS.md` (Codex y otros agentes) que pida usar trun para tests, builds y scripts pesados. | v1 |
| RF-62 | Empaquetado como plugin de Claude Code: hook, skill de instrucciones y comando `/trun:setup`. | v2 |

### 4.8 Salida para agentes

| ID | Requisito | Versión |
| --- | --- | --- |
| RF-63 | Al terminar, trun debe imprimir una línea resumen `[trun] ■` con exit code, duración, máquina y, si el runner es conocido, aprobados, fallidos y omitidos. | v1 |
| RF-64 | Debe analizar la salida de pytest, Django, Vitest y Jest para obtener los recuentos y la lista de fallos con fichero, línea y mensaje (ya con rutas locales). | v1 |
| RF-65 | Si el runner no ejecutó ningún test, el resumen debe avisarlo de forma explícita ("0 tests ejecutados"), aunque el exit code sea 0. | v1 |
| RF-66 | Con `--json` o `TRUN_FORMAT=json`, trun debe emitir en stderr eventos JSON por fase (cola, admisión, sincronización, dependencias, ejecución, resultado) sin alterar la salida del comando. | v1 |
| RF-67 | Los errores propios de trun deben llevar un código estable y una sugerencia de arreglo (sección 7.5). | v1 |
| RF-68 | Analizadores para Playwright, flutter test y dart test. | v2 |

### 4.9 Vigilante de procesos pesados

| ID | Requisito | Versión |
| --- | --- | --- |
| RF-69 | `trund` debe detectar procesos que no pasaron por trun y superen `watch_cpu_pct` (200 %) durante `watch_seconds` (60 s), excluyendo los de una lista blanca (navegador, editor, Camtasia, el propio trund…). | v1 |
| RF-70 | Los procesos detectados deben bajarse de prioridad (taskpolicy -b en Mac; renice en Linux) y mostrarse en el panel. Debe poder deshacerse. | v1 |
| RF-71 | Desde el panel, un proceso detectado debe poder convertirse en regla de perfil en un clic, para que la próxima vez pase por trun. | v2 |

### 4.10 Observabilidad e historial

| ID | Requisito | Versión |
| --- | --- | --- |
| RF-72 | Cada trabajo terminado debe guardarse en un historial SQLite con: id, origen (agente, terminal, panel, vigilante), repo, worktree, perfil, runner, comando original y final, máquina, núcleos, tiempos de cola, sincronización y ejecución, exit code, resultados de tests y si hubo vuelta a local. | v1 |
| RF-73 | La salida completa de cada trabajo debe guardarse en `~/.trun/logs/` durante `log_ttl_days` (7) y poder consultarse desde la CLI y el panel. | v1 |
| RF-74 | `trun status [--json]`, `trun stats` y `trun logs <id>` deben mostrar el estado, las estadísticas y la salida de un trabajo. | v1 |
| RF-75 | `trun top` debe mostrar en la terminal una vista en vivo de máquinas, ejecución y cola. | v1 |
| RF-76 | Métricas de RAM, disco y red por máquina en la API y en el panel; GPU cuando exista. | v1 (RAM y disco), v2 (red y GPU) |

### 4.11 Instalación y gestión de máquinas

| ID | Requisito | Versión |
| --- | --- | --- |
| RF-77 | `trun setup` debe crear la configuración, registrar `trund` como servicio (launchd en macOS, `systemd --user` en Linux) y arrancarlo. | v1 |
| RF-78 | Retirado en la 1.4: lo sustituyen RF-86 y RF-87. | — |
| RF-79 | `trun doctor` debe comprobar la plataforma, P-cores y E-cores, taskpolicy o systemd, git, Tailscale, el puerto del canal, la conexión con cada equipo, el PATH, las capacidades y el hook. Debe devolver 1 solo si algo impide ejecutar. | v1 |
| RF-80 | `trun drain <equipo>` y el interruptor «Usar» deben dejar de enviarle trabajos nuevos sin cancelar los que tiene. Un equipo así puede seguir mandando los suyos. | v1 |
| RF-81 | `trun provision` debe comparar las capacidades exigidas con las de cada máquina y ofrecer instalar lo que falte, pidiendo confirmación. | v2 |
| RF-82 | Autoactualización desde internet (`trun update`) y autocompletado para zsh, bash y fish. | v2 |
| RF-86 | `trun link` debe listar los equipos de la misma cuenta de Tailscale y vincular los marcados con una sola confirmación. Se vincula una vez y todos los del grupo se conocen. Detalle en `docs/specs/0002-vincular-equipos.md`. | v1 |
| RF-87 | `trun unlink <equipo>` debe quitarlo de todos, y un equipo desvinculado no debe poder enviar trabajos por ninguna red a ninguno que ya lo sepa; la baja gana a cualquier otro cambio. El recién vinculado debe poder deshacerlo con «No he sido yo». | v1 |
| RF-88 | Vincular, aceptar, deshacer y desvincular solo puede hacerlo una persona, en un terminal o en el panel, nunca un agente. También actualizar otro equipo, borrar copias, confirmar la limpieza, cerrar avisos y poner el hook en otros. | v1 |
| RF-89 | Cada trabajo remoto, `status`, `top` y el panel deben decir por qué red se va: `wifi local` o `Tailscale`. | v1 |
| RF-90 | Un equipo con trun debe dar una línea para instalarlo en otro, solo por Tailscale y a equipos de la misma cuenta. | v1 |
| RF-91 | `trun` sin argumentos debe abrir un menú si lo ejecuta una persona en un terminal; con un agente o sin terminal, la ayuda y exit 2. | v1 |
| RF-92 | Con versiones distintas de trun no deben mandarse trabajos; una persona debe poder poner al día el más viejo desde el más nuevo. | v1 |
| RF-93 | La primera vez que un test o un build falla en un equipo donde ese comando nunca ha pasado, trun debe repetirlo donde se lanzó. Vale ese resultado y, si es mejor, el equipo no recibe ese runner de ese proyecto durante 24 horas o hasta «Volver a probar»; si es Playwright, o si allí no llegó a cargar ningún test o a dar su resumen, deja de recibir solo ese comando. Un verde sin tests, o con más omitidos que la última vez comprobada, se comprueba igual. Detalle en `docs/specs/0003-trabajos-en-otros-equipos.md`. | v1 |
| RF-94 | Lo que en otro equipo saldría mal debe quedarse donde se lanza: datos por la entrada estándar, rutas de fuera del proyecto, órdenes que reescriben ficheros o miran el historial de git, proyectos con submódulos, la carpeta personal y lo que use una variable de `se_quedan`. | v1 |
| RF-95 | Lo que git ignora y las variables de entorno no deben viajar, salvo lo declarado en `[copia]` (de `.trun.toml`; las variables, también en `config.toml`, para todos los proyectos) y una lista fija sin secretos (idioma, zona horaria, colores). | v1 |
| RF-96 | El orden, el modo, «Usar», la pausa y los ajustes deben valer para todo el grupo, se cambien donde se cambien. | v1 |
| RF-97 | El panel debe enseñar y manejar lo de todos los equipos conectados, se abra en el que se abra. Detalle en `docs/specs/0004-panel.md`. | v1 |
| RF-98 | El panel debe poder poner el hook en los equipos conectados, en cada carpeta de Claude Code que usen, y quitarlo, al pedirlo una persona. | v1 |

### 4.12 Trabajos compuestos

| ID | Requisito | Versión |
| --- | --- | --- |
| RF-83 | Una batería debe poder partirse en N trozos con el reparto nativo del runner: Jest, Vitest y Playwright `--shard=i/N`; Flutter `--total-shards N --shard-index i`; pytest por directorios o con un plugin de reparto. | v2 |
| RF-84 | Cada trozo debe pasar por la admisión normal. El resultado agregado debe ser un único exit code (fallo si falla un trozo) y un resumen conjunto. | v2 |
| RF-85 | Opciones por trabajo compuesto: parar al primer fallo, máximo de trozos simultáneos y fijar trozos a máquinas. | v2 |

## 5. Requisitos no funcionales

La métrica principal es RNF-01: con 4 agentes lanzando tests a la vez, la CPU de ningún equipo debe pasar del 90 % más de 5 s seguidos.

| ID | Área | Requisito | Medida |
| --- | --- | --- | --- |
| RNF-01 | Rendimiento | La CPU total de cada equipo debe mantenerse por debajo del 90 % con 4 trabajos concurrentes de los repos de prueba. | Picos de más del 90 % de 5 s como máximo; media por debajo del 80 % en una sesión de 30 min. |
| RNF-02 | Rendimiento | Sobrecoste de trun en un trabajo local sin cola. | Menos de 150 ms desde `trun` hasta el arranque del comando. |
| RNF-03 | Rendimiento | Sincronización incremental de una instantánea con menos de 50 ficheros cambiados por LAN. | Menos de 3 s. La primera sincronización de un repo no tiene límite, pero muestra el progreso. |
| RNF-04 | Rendimiento | Consumo del propio `trund` en reposo. | Menos del 1 % de un núcleo y menos de 80 MB de RAM. |
| RNF-05 | Rendimiento | Latencia de una orden por el canal ya abierto. | Menos de 50 ms a un equipo de la misma red. |
| RNF-06 | Fiabilidad | Ningún fallo de trun puede dejar a un agente bloqueado sin salida. | Siempre: o ejecuta (con aviso) o devuelve un código de error documentado. |
| RNF-07 | Fiabilidad | No pueden quedar núcleos reservados por trabajos muertos. | En local se liberan en menos de 2 s; entre máquinas, en menos de 20 s. |
| RNF-08 | Fiabilidad | No pueden quedar procesos huérfanos tras un timeout o una cancelación. | Se termina el árbol completo, en local y en remoto. |
| RNF-09 | Fiabilidad | El historial y la configuración sobreviven a reinicios y cortes de luz. | SQLite en modo WAL; la configuración se escribe de forma atómica. |
| RNF-10 | Seguridad | Toda comunicación entre equipos va por el canal propio: cifrada, y con la clave de cada uno comprobada por el otro. Un equipo de fuera del grupo solo entra por Tailscale, de la misma cuenta y desde el que lo instaló, o con un «sí» en el que recibe. | Un solo puerto nuevo (7879), que sin una clave vinculada solo da el instalador y la vinculación, y solo por Tailscale. |
| RNF-11 | Seguridad | La API y el panel solo escuchan en 127.0.0.1. Cada equipo abre el suyo. | Verificable con `lsof`/`ss`. |
| RNF-12 | Seguridad | El socket local tiene permisos 0600, y toda petición a la API lleva la llave del navegador o el token local (7.3). | Otro usuario de la máquina no puede usarlo. |
| RNF-13 | Seguridad | trun nunca empuja código a remotos del usuario ni a GitHub, ni lee carpetas protegidas, ni toca `~/.ssh`. | Revisión de código y test. |
| RNF-14 | Seguridad | Los registros guardados no incluyen variables de entorno con secretos. | Se filtran nombres como `*TOKEN*`, `*SECRET*`, `*KEY*` y `*PASSWORD*`, también los del equipo que ejecutó el trabajo. |
| RNF-15 | Compatibilidad | macOS 14 o posterior en Apple Silicon, y Ubuntu 22.04 o posterior; Windows 11 en H2b. Intel Mac sin taskpolicy -b efectivo: solo nice. | Pruebas en cada plataforma. |
| RNF-16 | Compatibilidad | Sin dependencias del sistema más allá de git y, para vincular, Tailscale. Se distribuye como un único binario de Go por plataforma (macOS arm64, Linux amd64 y arm64; Windows en H2b), con el panel web embebido. | Instalación en una máquina limpia. |
| RNF-17 | Usabilidad | Instalar y vincular dos equipos en menos de 15 minutos siguiendo el panel o `trun link`. | Prueba con cronómetro. |
| RNF-18 | Usabilidad | Todos los mensajes de la CLI y del panel en español, con códigos de error en inglés estables. | Revisión. |
| RNF-19 | Usabilidad | El panel se actualiza en tiempo real. | Menos de 1 s entre un evento y su reflejo en el panel. |
| RNF-20 | Accesibilidad | El panel cumple contraste 4.5:1, se puede usar con teclado y sus controles son elementos reales con etiqueta. | Revisión con herramienta de accesibilidad. |
| RNF-21 | Mantenibilidad | El planificador solo ve máquinas con su estado y su sitio; lanzar un proceso es común a las dos formas de ejecutar de la v1: en este equipo y por el canal. | Añadir otro tipo de máquina no toca el planificador. |
| RNF-22 | Mantenibilidad | Cobertura de tests del propio trun de al menos el 80 % en planificador, parser del hook, reescritura de flags y analizadores de salida. | Informe de cobertura en CI. |
| RNF-23 | Escalabilidad | Hasta 8 máquinas y 50 trabajos simultáneos sin cambios de diseño. | Prueba de carga con trabajos simulados. |
| RNF-24 | Observabilidad | `trund` escribe un registro rotado con cada decisión de admisión y su motivo. | Máximo 10 MB × 5 ficheros. |

## 6. Configuración, perfiles y modelo de datos

Hay dos niveles de configuración: la global de cada máquina en `~/.trun/config.toml` (no se versiona) y la de cada repo en `.trun.toml` (se versiona). La del repo sobrescribe a la global.

### 6.1 Ficheros en disco

| Ruta | Contenido |
| --- | --- |
| `~/.trun/config.toml` | Presupuesto, umbrales, políticas del SO, limpieza, puertos, perfiles globales y lista blanca del vigilante. |
| `~/.trun/config.valida.toml` | La última configuración válida, que se usa si la otra tiene un error. |
| `~/.trun/config.leida.json` | Los ajustes comunes que decía `config.toml` la última vez, para saber qué ha cambiado alguien. |
| `~/.trun/trun.sock` | Socket Unix del daemon (0600). |
| `~/.trun/trun.db` | Historial SQLite (modo WAL). |
| `~/.trun/logs/<id>.log` | Salida completa de cada trabajo, con caducidad. |
| `~/.trun/clave` | Clave propia del equipo (0600). No sale de él. |
| `~/.trun/grupo.json` | Equipos vinculados, con su clave pública, nombre, orden y ajustes comunes (0600). |
| `~/.trun/proyectos.json` | Qué proyectos puede hacer este equipo, y por qué no los demás. |
| `~/.trun/bin/` | El programa para cada sistema, para instalarlo en otros. |
| `~/.trun/objetos/` | Un almacén git propio por carpeta, fuera del repo del usuario. |
| `~/.trun/sesiones.json`, `~/.trun/token` | Huella de las sesiones del panel y token local para programas (0600). |
| `~/.trun/limpieza.json` | Los días con los que se limpia ahora, y los que esperan a que los confirme una persona. |
| `~/.trun/avisos.json`, `~/.trun/equipos.json` | Avisos ya cerrados y lo último que se supo de cada equipo. |
| `~/.trun/grupo.antes.json`, `~/.trun/grupo.roto.json` | Orden y ajustes de antes de entrar en el grupo, y el grupo que no se pudo leer. |
| `~/.trun/AGENTS.md` | El texto para otros agentes. |
| `~/.trun/mirrors/`, `~/.trun/work/` | Espejos y directorios de trabajo, por equipo de origen y carpeta. |
| `~/.trun/daemon.log` | Registro rotado del daemon. |
| `<repo>/.trun.toml` | Perfiles, tareas, instalación de dependencias y políticas del proyecto. |

### 6.2 Configuración global (valores por defecto)

```toml
[admision]
presupuesto = 0.75            # fracción de núcleos, o un entero
cpu_high = 85                 # % CPU total: deja de admitir
cpu_low = 70                  # % CPU total: vuelve a admitir
admit_spacing_s = 1.5
concurrencia = "repo"         # repo | worktree | N
local_preference_s = 20
espera_equipo_s = 600         # al único equipo que puede, si ahora no recibe trabajos

[so]
mac_politica = "auto"         # auto | background | nice | none
mac_background_above = 60
linux_politica = "auto"       # auto | systemd | background | nice | none
nice = 10
hilos_blas_a_uno = true

[limpieza]
work_ttl_days = 30
log_ttl_days = 7
min_free_gb = 5               # con menos disco libre, no recibe trabajos de otros

[vigilante]
activo = true
watch_cpu_pct = 200
watch_seconds = 60
lista_blanca = ["Google Chrome", "Safari", "Camtasia", "Code", "trund"]

[panel]
puerto = 7878

[red]
puerto = 7879                 # el mismo en todos los equipos

[copia]                       # para todos los proyectos
variables = ["SECRET_KEY"]    # de tu terminal, que viajan
se_quedan = ["USE_POSTGRES"]  # con una de estas, el trabajo no sale de aquí
```

### 6.3 Perfiles base

| Perfil | Detecta | Núcleos | Remoto | Vuelta a local | Salidas |
| --- | --- | --- | --- | --- | --- |
| test | pytest, py.test, vitest, jest, playwright test, flutter test, dart test, manage.py test, `npm/pnpm/yarn test*` | 2 | sí | permitir | — |
| build | next build, vite build, tsc, vue-tsc, flutter build, `npm/pnpm/yarn run build` | 4 | si se conocen sus salidas | permitir | declaradas por proyecto, o las conocidas |
| script | patrones del usuario (por ejemplo `python scripts/heavy_*.py`, `ffmpeg *`) | 4 | si se conocen sus salidas | permitir | declaradas por proyecto, o las conocidas |
| interactivo | next dev, vite, `--watch`, flutter run, simuladores | — | nunca | — | — |
| docker (v2) | docker build, docker compose build | 4 | por el canal | permitir | imagen en el worker |

### 6.4 Configuración del repo (ejemplo)

```toml
[proyecto]
nombre = "api-core"
concurrencia = "repo"         # repo | worktree | N
requiere = ["python>=3.12", "uv"]

[dependencias]
lockfiles = ["uv.lock"]
instalar = "uv sync --frozen"

[copia]
incluir = [".env.test"]       # ignorados por git que sí se copian
variables = ["DATABASE_URL"]  # variables de entorno que sí viajan

[perfil.build]
salidas = ["dist"]            # vuelven al terminar

[perfil.test]
nucleos = 4
vuelta_a_local = "permitir"

[perfil.script]
patrones = ["python scripts/heavy_*.py"]

[tarea.test]
run = "pytest -n auto {args}"
descripcion = "Batería completa"

[tarea.e2e]
run = "pytest tests/e2e {args}"
requiere = ["docker"]
vuelta_a_local = "prohibir"
```

### 6.5 Modelo de datos

**Trabajo** (tabla `trabajos`)

| Campo | Tipo | Notas |
| --- | --- | --- |
| id | entero | Correlativo en el equipo que lo lanza, que guarda su salida; los demás guardan un resumen. Entre equipos se nombra por la clave del equipo y el número. |
| origen | texto | `agente`, `terminal`, `panel` (relanzado desde él), `vigilante`; con el nombre del agente si se conoce. |
| repo, worktree, cwd | texto | Raíz del repo, nombre del worktree y directorio de lanzamiento. |
| perfil, runner | texto | Por ejemplo `test`, `pytest`. |
| cmd\_original, cmd\_final | texto | El que pidió el agente y el que se ejecutó. |
| maquina | texto | Nombre de la máquina que lo ejecutó. |
| nucleos\_pedidos, nucleos\_concedidos | entero |  |
| limite\_so | texto | Por ejemplo `nice 10`, `taskpolicy -b`, `CPUQuota=400%`. |
| estado | enum | `en_cola`, `copiando`, `instalando`, `ejecutando`, `ok`, `fallido`, `cancelado`, `timeout`, `cortado`, `abandonado`. |
| t\_encolado, t\_inicio, t\_fin | marca de tiempo | Para la espera, la sincronización y la duración. |
| t\_sync\_ms, t\_deps\_ms | entero |  |
| exit\_code | entero |  |
| tests\_ok, tests\_fallidos, tests\_omitidos | entero | Nulos si el runner no se analiza. |
| fallos | JSON | Lista de `{fichero, linea, mensaje}` con rutas locales. |
| vuelta\_a\_local | booleano + motivo |  |
| red | texto | `wifi local` o `Tailscale`; vacío si no salió del equipo. |
| relanzado\_de, repetido | texto | Equipo donde se cortó, o donde falló la primera vez (RF-93). |
| instantanea | texto | Hash del objeto git enviado. |
| log | ruta | Fichero de salida completa. |
| recorrido, cierre, exige, cancelado\_desde | JSON y texto | Por dónde pasó, qué quedó dicho al final, qué necesita y desde qué equipo se canceló. |
| repetible, relanzar | booleano, JSON | Si se puede relanzar sin preguntar, y con qué (RF-78). |
| proyecto, huella, maquina\_clave, suelto | texto y booleano | De qué proyecto es, en qué equipo corrió y si no es de ninguno. |

Lo terminado en los demás equipos se guarda aparte, en la tabla `resumenes`: el mismo trabajo, sin su salida.

**Máquina** (estado en memoria y anunciado por latido): nombre, clave pública, direcciones, red en uso, latencia, versión de trun, núcleos lógicos, presupuesto, núcleos en uso, CPU, RAM, disco libre, estado (`en_linea`, `frenada`, `caida`, `sin_usar`, `otra_version`) y por qué no recibe, si es el caso, capacidades, proyectos que puede hacer y último latido.

**Concesión**: equipo que lanza, número de trabajo, máquina y núcleos. Vive lo que su conexión.

## 7. Interfaces

Todo el estado sale de la API de `trund`. La CLI, el panel, `trun top` y el icono de la barra son clientes de esa API.

### 7.1 Línea de comandos

| Comando | Hace | RF |
| --- | --- | --- |
| `trun [opts] [VAR=v…] <cmd>` | Ejecuta un trabajo. Opciones: `--cores N`, `--timeout S`, `--max-wait S`, `--local`, `--reason "motivo"`, `--host H`, `--no-rewrite`, `--dry-run`, `--json`, `--quiet`. | RF-01 a RF-12 |
| `trun <tarea> [args] [-- flags]` | Ejecuta una tarea de `.trun.toml`. | RF-33 |
| `trun tasks` | Lista las tareas del repo. | RF-33 |
| `trun status [--json]` | Estado: máquinas, ejecución, cola. | RF-74 |
| `trun top` | Vista en vivo en la terminal. | RF-75 |
| `trun stats [--days N] [--json]` | Estadísticas por repo y runner. | RF-74 |
| `trun logs <id> [-f]` | Salida de un trabajo, con seguimiento. | RF-73 |
| `trun cancel [<equipo>/]<id>` / `trun bump <id>` | Cancela o sube un trabajo; con el equipo, uno lanzado desde otro. | RF-22 |
| `trun pause` / `trun resume` | Pausa o reanuda la cola. | RF-21 |
| `trun setup [--no-hook] [--timeouts]` | Configuración, servicio y hook. | RF-60, RF-77 |
| `trun link` / `trun unlink <equipo>` | Vincula o desvincula equipos. | RF-86, RF-87 |
| `trun order [equipo…] [--free]` | Enseña o cambia el orden; `--free`, al más libre. | RF-47, RF-96 |
| `trun` | Menú, para una persona en un terminal. | RF-91 |
| `trun drain <máquina>` / `trun undrain` | Saca o devuelve una máquina al servicio. | RF-80 |
| `trun unlock <máquina>` | Libera reservas atascadas. | RF-56 |
| `trun prune` | Borra ya las copias de proyectos sin uso, en todos los equipos conectados. Solo una persona. | RF-43 |
| `trun doctor` | Diagnóstico. | RF-79 |
| `trun config [get\|set]` | Ver o cambiar la configuración en caliente. | RF-23 |
| `trun hook` | Hook PreToolUse (lee JSON por stdin). | RF-58 |
| `trun panel` | Abre el panel en el navegador. | P-01 |
| `trun instalar --desde <carpeta>` | Pone trun en este equipo desde una carpeta con sus programas; lo usan `make instalar` y la línea de instalación. | RF-89 |
| `trun --version`, `trun --help` | Versión y ayuda. | — |
| `trun provision`, `trun update`, `trun completion` | v2. | RF-81, RF-82 |

### 7.2 Hook de agentes

- **Entrada:** el JSON de `PreToolUse` de Claude Code por stdin; trun usa `tool_name` y `tool_input.command`.
- **Salida:** exit 0 si no hay segmentos pesados sin trun. Si los hay, exit 2 y en stderr el comando corregido y cómo usar trun. También exit 2 con un `trun --local` sin `--reason` si hay otros equipos vinculados. Los textos están en `internal/hook/hook.go`.
- **Instalación:** una entrada en `hooks.PreToolUse` del `settings.json` de cada carpeta de Claude Code (`~/.claude` y la de `CLAUDE_CONFIG_DIR`) con `matcher: "Bash"` y la ruta absoluta a `trun hook`. Opcionalmente, `BASH_DEFAULT_TIMEOUT_MS` (15 min) y `BASH_MAX_TIMEOUT_MS` (60 min) en `env`.
- **Fallo del propio hook:** si el hook falla (no por un exit 2), el comando no se bloquea. Un fallo de trun nunca debe impedir trabajar.

### 7.3 API local de trund

HTTP en `127.0.0.1:7878` (RNF-11). Las rutas `/api/…` exigen una de dos cabeceras: `X-Trun-Sesion`, con la llave que `trun panel` da al navegador a cambio de un código de un solo uso, sin cookies; o `X-Trun-Token`, para programas, con el valor de `~/.trun/token` (0600). Se comprueban `Host` y `Origin`. Vincular, contestar, cancelar o deshacer una vinculación, desvincular, salir del grupo, actualizar, poner o quitar el hook, borrar copias o salidas y cerrar avisos solo se aceptan con la sesión, no con el token. Los errores son JSON con `error` y, si lo hay, `codigo`: 401 `sin_sesion`, 403 `persona`, 404 `no_esta`, 410 `borrada` y 503 `sin_conexion`; el resto, 400.

| Método y ruta | Devuelve o hace |
| --- | --- |
| `POST /api/session` · `GET` · `DELETE` | Cambia el código de un solo uso por la llave del navegador, con su caducidad; dice si quien pregunta es una persona o un programa; y cierra la sesión. |
| `GET /api/status` | Resumen: máquinas, en ejecución, en cola, CPU, pausa, ajustes y avisos. |
| `GET /api/machines` | Estado detallado de cada máquina (modelo 6.5). |
| `GET /api/machines/{equipo}/networks` · `/projects` | Las dos redes con su tiempo, y qué proyectos puede hacer. |
| `GET /api/jobs?state=&repo=&since=&before=&n=` | Trabajos filtrados: `state` es `active`, `finished` o `failed`. |
| `GET /api/jobs/{equipo}/{id}` | Detalle y recorrido por fases de un trabajo. |
| `GET /api/jobs/{equipo}/{id}/log` | Las últimas líneas de la salida (`?n=`, 5.000 como mucho); con `?q=`, cuántas contienen ese texto en toda la salida y las 500 primeras; con `?follow=1`, entera y en directo, desde el byte `?from=`. |
| `POST /api/jobs/{equipo}/{id}/download` | Una dirección de un solo uso, que caduca en 30 s, para descargar la salida entera (`GET /descarga/{codigo}`). |
| `GET /api/stats?days=7` | Estadísticas agregadas. |
| `GET /api/timeline?minutes=60` | Barras de la línea de tiempo por máquina. |
| `GET /api/events` | Flujo SSE: `job.queued`, `job.admitted`, `job.phase`, `job.output`, `job.finished`, `machine.update`, `machine.down`, `machine.up`, `watch.detected`, `queue.paused`, `config.changed`, `link.update`; al conectar, `hola` con el nombre de la conexión y `link.update`; y `estado` con todo, entonces y en cada cambio. |
| `POST /api/events/{conexion}/follow` · `/unfollow` | Empieza o deja de mandar por esa conexión la salida en directo de un trabajo (`job.output`). |
| `POST /api/jobs/{equipo}/{id}/cancel` · `/bump` · `/rerun` | Acciones sobre un trabajo, de cualquier equipo. |
| `POST /api/queue/pause` · `/resume` | Pausa de la cola. |
| `POST /api/machines/{equipo}/drain` · `/undrain` · `/unlock` · `/rename` · `/cores` · `/update` · `/retry` · `/hook` | Acciones sobre un equipo. |
| `PUT /api/order` | Orden y modo de reparto. |
| `PATCH /api/config` | Ajustes en caliente, para todos los equipos: `{"ajustes": {clave: valor}, "dias": [salidas, copias]}`. Las claves son `cpu` (`[parar, seguir]`), `a_la_vez`, `pausa_s`, `ceder` (`auto`, `discreto`, `potencia`), `dias_salidas` y `dias_copias`. `dias`, para bajar los días borrando, son los que la persona ha visto, con un cero en el que no baja: si ya no son esos, no se guarda nada. Solo con la sesión. |
| `GET /api/cleanup?salidas=&copias=` · `POST` | Cuántas salidas y copias se borrarían en todos los equipos guardando esos días; y confirmar o rechazar la limpieza pendiente: `{"si": bool, "dias": [salidas, copias]}`. |
| `POST /api/notices/{id}/close` | Cierra un aviso. |
| `GET /api/agents` · `POST /api/hook` | El texto para otros agentes, y poner o quitar el hook en todos los equipos. |
| `GET /api/link` · `POST /api/link/preview` · `/start` · `/cancel` · `/answer` · `/undo` | Asistente para vincular: equipos, qué va a pasar, estado, respuestas de la persona y «No he sido yo». |
| `GET /api/install` | La línea para instalar trun en otro equipo. |
| `POST /api/machines/{equipo}/unlink` | Desvincula una máquina. |
| `POST /api/watch/{pid}/restore` | Deshace la bajada de prioridad de un proceso vigilado. |

Los clientes locales (`trun`) usan el socket Unix con mensajes JSON por línea: `run`, `queued`, `admit`, `phase`, `done`, `status`, `reload` y `stop`, entre otros (`internal/daemon/protocolo.go`). La concesión local dura lo que dure la conexión (RF-20).

### 7.4 Protocolo entre equipos

- **Transporte:** el canal propio, en el puerto 7879. TLS 1.3 con un certificado por equipo y la clave del otro fijada al vincular. Una conexión de control por pareja, con JSON por línea, y una más por cada trabajo (con su copia), consulta del panel o programa que se actualiza. La abre cualquiera de los dos.
- **Vincular:** solo por la dirección de Tailscale. Quien recibe comprueba con su propio Tailscale (`whois`) que la conexión es de su misma cuenta, y entonces se intercambian las claves públicas.
- **Mensajes de control:** `latido` (el estado del equipo, sus trabajos y su versión; se contesta con `eco`, que dice si el otro está y cuánto tarda), `grupo` (equipos, orden, ajustes y colores), `marca` (pide al otro que abra él la conexión, si este no puede), `mensaje` (lo que un `trund` pide o cuenta a otro: cancelar, actualizarse, volver a probar, limpiar, soltar núcleos y los resúmenes de lo terminado), `baja` y `enterado` (desvincular).
- **Un trabajo** va por su propia conexión, en tramas (`internal/remoto/tramas.go`): la orden, qué copia hay ya, la copia, la fase, la salida, las teclas y el tamaño del terminal, las señales, lo que vuelve y el final.
- **Sincronización:** un paquete de git con lo que falta, por el canal, al espejo; de ahí pasa al directorio de trabajo y, si cambió un lockfile, se instalan las dependencias.
- **Dos formas de ejecutar (RNF-21):** `internal/cliente` lanza en este equipo e `internal/remoto` en otro; las dos usan `internal/proceso` para el terminal, los límites y el fin del árbol de procesos.

### 7.5 Códigos de salida y de error

| Exit code | Significado |
| --- | --- |
| El del comando | Ejecución normal. |
| 128+N | El comando murió por la señal N. |
| 124 | Timeout de trun (`--timeout`). |
| 75 | No llegó a ejecutarse: se agotó `--max-wait`, ningún equipo puede o `prohibir` no lo deja correr aquí. El motivo sale en el mensaje. |
| 76 | Se cortó a mitad en otro equipo y no se sabe si terminó: un script, o un test o un build que ya no se puede repetir en ningún otro sitio. |
| 127 | Comando no encontrado. |
| 2 | Uso incorrecto de trun, o bloqueo del hook. |

| Código de error | Cuándo | Sugerencia que se muestra |
| --- | --- | --- |
| `DAEMON_UNAVAILABLE` | El daemon no arranca ni responde. | Revisar `~/.trun/daemon.log`; se ejecutó en local. |
| `QUEUE_TIMEOUT` | Se superó `--max-wait`. | Reintentar o subir `--max-wait`. |
| `NO_CAPABLE_MACHINE` | Ninguna máquina cumple las capacidades exigidas (75), o la de `--host` no existe (2). | Ejecutar `trun doctor` o revisar `requiere`. |
| `FALLBACK_FORBIDDEN` | No hay otro equipo, o el comando no puede salir, y la política prohíbe la vuelta a local. | Esperar o cambiar la política. |
| `PEER_UNREACHABLE` | El equipo pedido con `--host`, o el único que puede, no responde. | Comprobar que está encendido y con red. |
| `VERSION_MISMATCH` | El otro equipo lleva otra versión de trun. Lo dice `trun doctor`. | Actualizarlo desde el panel o con `trun link`. |
| `LINK_LOST` | Se cortó un trabajo que no se puede repetir. | Comprobar en el otro equipo si terminó. |
| `REMOTE_PATH_MISSING` | Falta un comando en el PATH remoto. | Instalarlo en ese equipo; mientras tanto, el trabajo va a otro. |
| `SYNC_FAILED` | Aviso: no se pudo copiar el proyecto a un equipo, tras intentarlo dos veces, o escribir aquí lo que vuelve. | El trabajo va a otro equipo. |
| `DEPS_INSTALL_FAILED` | Falló la instalación de dependencias en el otro equipo. | Ver el log; el trabajo va a otro. |
| `FILES_LEFT` | Aviso: el trabajo creó o cambió ficheros en el otro equipo. | Declararlos en `salidas` o repetir con `--local`. |
| `FOREIGN_BINARIES` | Aviso: lo que ha vuelto lleva programas de otro sistema. | Repetir con `--local` si se va a ejecutar aquí. |
| `LOCAL_FORCED` | Aviso: un agente ha pedido `--local` sin motivo y el trabajo podría ir a otro equipo. | Quitar `--local` o dar el motivo con `--reason`. |
| `COMMAND_NOT_FOUND` | No se encuentra el programa (127). | Revisar el nombre o el PATH del terminal. |
| `CONFIG_INVALID` | `config.toml` o `.trun.toml` tienen un error. | Corregir la línea que se dice; mientras tanto, siguen los ajustes anteriores. |
| `NO_TESTS_COLLECTED` | Aviso: el runner no ejecutó ningún test. | Revisar el filtro o la ruta. |

## 8. Pantallas

El diseño aprobado es la [página «Para aprobar»](https://claude.ai/artifact/RwNqUz4MYHJyUAUVxHtYQZ) (25/12/2026) y manda sobre la forma. Qué hace cada pantalla, con sus criterios, está en `docs/specs/0004-panel.md`. Todo el contenido llega de la API (7.3) y se actualiza por SSE.

### 8.1 Reglas comunes

- **Estilo:** fondo liso, sin tarjetas, líneas finas y un titular de dos frases por pantalla. Host Grotesk para el texto y JetBrains Mono solo para comandos y salidas. Claro u oscuro según el sistema.
- **Color:** solo significa proyecto, el mismo en todas partes; el rojo, solo que algo falló. Nunca solo el color: siempre con texto o forma (RNF-20).
- **Sin sistemas operativos:** el sistema de un equipo solo sale en sus detalles técnicos, al instalar trun y cuando un proyecto lo necesita.
- **Estados vacíos:** cada lista dice qué hacer cuando no hay nada.
- **Sin conexión con el daemon:** se dice arriba y se reintenta cada 2 s.
- **Acciones destructivas:** se confirman en la misma fila, no en una ventana del navegador.
- **Responsive:** funciona desde 390 px de ancho.
- **Formato:** duraciones como `1 m 42 s`; horas locales en formato 24 h; números con coma decimal.

### 8.2 Pantallas de la v1

| ID | Pantalla | Qué responde | RF |
| --- | --- | --- | --- |
| P-01 | Ahora | Qué corre, dónde, qué espera y por qué. Una barrita por núcleo de cada equipo. Pausar y cancelar. | RF-21, RF-22, RF-55, RF-97 |
| P-02 | Un trabajo | Si pasó, qué falla y dónde, la salida, el recorrido y el comando. Relanzar. | RF-41, RF-42, RF-63 a RF-67, RF-73 |
| P-03 | Icono en la barra de menús (macOS, H3) | El estado sin abrir el navegador, con la pieza del logo como señal. | RF-74 |
| P-04 | Ajustes | Límites de CPU, cuántos a la vez, prioridad, agentes y limpieza, para todos los equipos. | RF-23, RF-96, RF-98 |
| P-05 | Un equipo | Núcleos para trun, red en uso, qué proyectos puede hacer, estado, nombre y desvincular. | RF-76, RF-87, RF-93 |
| P-06 | Vincular | Elegir equipos, un solo «sí», el progreso y qué hacer si uno falla. Instalar trun en otro. | RF-86, RF-90 |
| P-07 | Equipos | El orden, «En mi orden» o «Al más libre», y «Usar». | RF-47, RF-80, RF-96 |
| P-08 | Historial | La línea de tiempo, los trabajos terminados, lo que más CPU gasta y cuánto ha hecho cada equipo. | RF-72, RF-74 |

Los procesos fuera de trun (RF-69 y RF-70) se añaden a P-01 y P-04 en H3, con su lámina aprobada antes.

## 9. Fases y criterios de aceptación

La v1 se entrega en tres hitos. Cada hito se cierra solo cuando pasan todos sus criterios de aceptación (CA). Ninguno se cierra con criterios pendientes.

### 9.1 Hitos

| Hito | Alcance | Se cierra con |
| --- | --- | --- |
| H1 · Núcleo local en el Mac | Cliente y ejecución, admisión y cola, límites del SO, ajuste de runners, perfiles y tareas, hook y `AGENTS.md`, salida para agentes, historial y CLI de consulta, `trun setup` y `trun doctor`. RF-01 a RF-33, RF-58 a RF-61, RF-63 a RF-67, RF-72 a RF-75, RF-77, RF-79, RF-99. | CA-01 a CA-10, CA-17, CA-18, CA-23 |
| H2 · Varios equipos y panel | Vincular equipos y elegir la red (`0002`); orden, copia del código, ejecución en otros equipos y qué pasa si algo falla (`0003`); panel P-01, P-02 y P-04 a P-08 (`0004`), en Mac y Linux. RF-35 a RF-56, RF-76, RF-80, RF-86 a RF-98. | CA-11 a CA-16, CA-21, CA-22, CA-24 y los de las specs 0002, 0003 y 0004 |
| H2b · Windows | Lo mismo que H1 y H2 en Windows 11: servicio, límites, terminar procesos e instalador. Necesita un equipo donde probarlo. | Los criterios de H1 y H2, en Windows |
| H3 · Vigilante y barra de menús | Procesos fuera de trun en P-01 y P-04, y el icono de la barra (P-03). RF-69, RF-70. | CA-19, CA-20 |
| v2 | Docker, plugin de Claude Code, más analizadores, regla en un clic, provision, update, trabajos compuestos. | Se especificará en una revisión de este documento. |

### 9.2 Criterios de aceptación

Entorno de prueba: un Mac, un Linux de escritorio y tres repos de referencia, uno de Python con pytest-xdist, uno de Next.js con Vitest y uno de Flutter.

| ID | Prueba | Resultado esperado | Valida |
| --- | --- | --- | --- |
| CA-01 | `trun python -c "import sys; print('x'); sys.exit(3)"` | Imprime `x`, la salida es idéntica a la del comando sin trun y el exit code es 3. | RF-01, RF-02 |
| CA-02 | Lanzar a la vez en el Mac, sin el Linux, 4 suites con `pytest -n auto` y `vitest run` durante 30 min, midiendo la CPU cada segundo. | CPU por encima del 90 % como mucho 5 s seguidos; media por debajo del 80 %; todos los trabajos terminan con su exit code correcto. | RNF-01, RF-13 a RF-17, RF-24, RF-26 |
| CA-03 | En la misma máquina y a la vez, dos trabajos del mismo repo lanzados desde worktrees distintos y uno de otro repo. | Los del mismo repo se ejecutan uno tras otro; el del otro repo no espera por ellos. | RF-18, RF-19 |
| CA-04 | `kill -9` a un trun en cola y a otro en ejecución. | Núcleos liberados en menos de 2 s; ningún proceso hijo vivo. | RF-20, RNF-07, RNF-08 |
| CA-05 | `trun --timeout 5 sleep 60` | Exit 124 en menos de 16 s; ningún proceso vivo. | RF-05 |
| CA-06 | Con la cola llena, `trun --max-wait 3 pytest` | Exit 75 a los 3–4 s, con el mensaje de reintentar. | RF-06 |
| CA-07 | Con el daemon parado, y después con el daemon roto. | Parado: trun lo arranca y ejecuta. Roto: ejecuta en local con aviso `DAEMON_UNAVAILABLE`. | RF-11, RNF-06 |
| CA-08 | Batería de pruebas unitarias de reescritura (al menos 40 casos: `pytest -n auto`, `-n4`, `--numprocesses=8`, `uv run pytest`, `python -m pytest`, `npx vitest run`, `pnpm jest -w 8`, `flutter test -j 6`, `… -- --flag`). | Todos los casos producen el comando esperado; lo que va tras `--` queda intacto. | RF-26 a RF-29 |
| CA-09 | Batería del hook (al menos 30 comandos): bloquear `pytest`, `cd x && npm test`, `FOO=1 vitest run`, `pnpm build`; permitir `trun pytest`, `git status`, `ls 2>&1 \| grep test`, `cat tests.txt`. | Todos clasificados como se espera; el mensaje de bloqueo propone el comando corregido. | RF-58, RF-59 |
| CA-10 | Ejecutar `trun setup` dos veces sobre un `settings.json` con otros hooks. | Un solo hook de trun; los demás intactos; copia de seguridad creada. | RF-60 |
| CA-11 | Con un cambio sin commitear y un fichero nuevo, lanzar un test que dependa de ellos en otro equipo. | El test los ve allí. `git status`, `git stash list`, `git log` y `.git` son idénticos antes y después. Ningún push a remotos del usuario. | RF-35 a RF-37, RF-41, RNF-13 |
| CA-12 | Cambiar `uv.lock` y lanzar un test en otro equipo; lanzar otro sin cambios. | El primero instala dependencias antes; el segundo las reutiliza (fase "dependencias: 0 s"). | RF-38, RF-39 |
| CA-13 | Provocar un fallo de test en otro equipo. | El fallo y el resumen muestran la ruta del equipo donde se lanzó, no `~/.trun/work/…`. | RF-42, RF-64 |
| CA-14 | (a) Desconectar los demás equipos y lanzar un trabajo. (b) Igual, con política `prohibir`. (c) Cortar la red a mitad de un trabajo remoto. | (a) Se ejecuta donde se lanza, y se dice. (b) Espera. (c) Se relanza una sola vez en otro equipo, o donde se lanzó si no hay, y se avisa. | RF-50 a RF-54 |
| CA-15 | Dos worktrees del mismo repo, y el mismo repo desde otro equipo, lanzan tests en un tercero. | Directorios distintos, sin interferencias. | RF-37, RF-40 |
| CA-16 | Con la red local caída y Tailscale activo. | Usa Tailscale sin intervención, y vuelve a la local cuando está. | RF-48 |
| CA-17 | `trun pytest -k nada_que_coincida` | Resumen con "0 tests ejecutados" y el aviso `NO_TESTS_COLLECTED`. | RF-65 |
| CA-18 | `trun --json pytest` en local y en remoto. | Cada línea de stderr de trun es JSON válido con su fase; la salida del comando no cambia. | RF-66 |
| CA-19 | Lanzar fuera de trun un proceso que use 4 núcleos durante 90 s. | Aparece en "Procesos fuera de trun" antes de 70 s y con la prioridad bajada; "Restaurar" la devuelve. | RF-69, RF-70 |
| CA-20 | Recorrer P-01 a P-08 con trabajos reales y ejecutar cada acción. | Cada bloque y cada acción de la sección 8 funcionan; un evento se ve en el panel en menos de 1 s. | Sección 8, RNF-19 |
| CA-21 | Probar la API desde otra máquina y una petición sin token. | Desde fuera, sin conexión; sin token, 401. | RNF-11, RNF-12 |
| CA-22 | Instalar y vincular dos equipos limpios siguiendo solo lo que dice trun. | Funciona en menos de 15 min. | RNF-17 |
| CA-23 | 100 ejecuciones de `trun true` sin cola. | Mediana del sobrecoste por debajo de 150 ms. | RNF-02 |
| CA-24 | Cambiar 20 ficheros y lanzar un test remoto por LAN. | Fase de sincronización por debajo de 3 s. | RNF-03 |

### 9.3 Cómo se valida

- Cada pull request indica qué RF, RNF y CA toca.
- Al cerrar cada hito se guarda una tabla de resultados de sus CA (pasa o no pasa, con fecha y evidencia).
- Un requisito sin CA que lo valide se considera incompleto y no se implementa hasta tenerlo.

## 10. Supuestos, riesgos, decisiones y control de cambios

### 10.1 Supuestos

- Todos los equipos tienen Tailscale con la misma cuenta. En la misma red se hablan por ella; fuera, por Tailscale.
- Los repos de los agentes son repos git (o worktrees de git). Las carpetas que no lo son se copian igual (RF-44).
- Las herramientas de cada stack (uv, Node y pnpm, Flutter) están instaladas en cada equipo. trun las detecta y, si faltan, pasa al siguiente; en la v1 no las instala.
- Los tests se pueden repetir sin efectos secundarios, por eso el relanzado de RF-53 y la repetición de RF-93 son seguros. Los scripts no, y no se repiten.
- Los agentes respetan el bloqueo del hook y reintentan con el comando propuesto.

### 10.2 Fuera de alcance de la v1

- Mover un proceso que ya está en marcha a otra máquina (no es posible). El vigilante solo baja la prioridad y propone reglas.
- Ejecutar en remoto servidores de desarrollo, modos watch o simuladores (perfil interactivo).
- Caché de resultados de tests entre ejecuciones (al estilo de Nx o Turborepo).
- Máquinas en la nube creadas bajo demanda.
- Multiusuario: cada instalación es de una persona.

### 10.3 Riesgos

| Riesgo | Efecto | Mitigación |
| --- | --- | --- |
| Diferencias entre macOS y Linux (rutas, mayúsculas en nombres de fichero, binarios nativos) | Un test pasa en una máquina y falla en otra. | Repetición la primera vez (RF-93); el resultado indica dónde se ejecutó; capacidad `macos` para fijar tests; política de vuelta a local `avisar`. |
| Tests que necesitan servicios (base de datos, Docker) | Fallan en otro equipo si el servicio no existe, y el agente intenta arreglar un fallo que no lo es. | Repetición la primera vez (RF-93); capacidad `docker`, `requiere` por tarea y `se_quedan` (RF-94). |
| Timeouts de Bash de los agentes | El agente corta un trabajo que solo estaba en cola. | `trun setup --timeouts`; mensaje de cola periódico; `--max-wait` con exit 75. |
| Tests que modifican ficheros (`jest -u`, generadores) | Los cambios se quedan en el otro equipo. | Esas órdenes se quedan donde se lanzan (RF-94); `salidas` (RF-45). |
| El servicio no encuentra las herramientas de tu terminal | `command not found` en el otro equipo. | Se lee el PATH de su shell interactivo (RF-49); `trun doctor` lo detecta. |
| Un programa malicioso en un equipo de tu cuenta | Podría vincularse con otro que tenga trun. | Solo por Tailscale y de tu cuenta; fuera del que lo instaló hace falta aceptarlo allí; aviso con «No he sido yo» (RF-87). |
| `taskpolicy -b` hace los trabajos mucho más lentos | Más espera para los agentes. | Política `auto`: E-cores solo con la CPU por encima del 60 %. |
| La medida de CPU llega con retraso | Se admiten trabajos de más en un pico. | Separación entre admisiones (RF-16) y presupuesto fijo de núcleos como techo. |
| Primera sincronización e instalación lentas en repos grandes | El primer trabajo remoto tarda minutos. | Se muestra el progreso; los cortos se quedan donde se lanzan (RF-47). |

### 10.4 Decisiones tomadas

| Decisión | Alternativa descartada | Motivo |
| --- | --- | --- |
| Implementación en Go: un solo binario (`trun`, que también actúa como `trund` y `trun hook`) con el panel embebido | Python con la biblioteca estándar | Se instala copiando un fichero en cada máquina, sin intérprete ni entornos; arranque rápido para el hook y el cliente (RNF-02); compilación cruzada para Mac y Linux. |
| Reparto por presupuesto de núcleos con histéresis de CPU | Una ejecución por máquina (modelo de rr) | Una máquina de 16 núcleos debe poder llevar varios trabajos a la vez. |
| Sincronización por instantánea git, en un almacén propio | Hacer commit y push; rsync | No ensucia el historial ni toca GitHub, incluye cambios sin commitear, transfiere solo diferencias y funciona igual en todos los sistemas. |
| Un `trund` en cada máquina, simétrico | Workers sin daemon como única opción | Cada máquina protege su propia CPU y puede enviar trabajos. |
| Canal propio entre equipos, con la cuenta de Tailscale como prueba | SSH, que era el plan hasta la 1.3 | Igual en todos los sistemas, sin contraseñas ni claves que pegar. |
| El orden lo pone la persona | Preferencia por el equipo propio o por un sistema | Todos los equipos son iguales; quien los usa sabe cuál prefiere. |
| Hook que bloquea | Solo instrucciones en `CLAUDE.md` | Las instrucciones no garantizan el uso; el bloqueo sí. |
| Panel web servido por trund | App de escritorio nativa | Funciona igual en todos los sistemas y sin compilar. |
| Inspirarse en rr (Road Runner) sin usarlo | Adoptar rr | rr no reparte por CPU, no protege la máquina local, no obliga a los agentes y no tiene panel web. Se toman ideas suyas, como reescribir rutas y `--dry-run`. |

### 10.5 Preguntas abiertas

- Valores finales de presupuesto y umbrales para tu Mac concreto.

### 10.6 Control de cambios

Cualquier cambio de alcance, requisito o pantalla se añade a esta tabla antes de implementarse, con su motivo y los IDs afectados.

| Fecha | Versión del documento | Cambio | IDs afectados |
| --- | --- | --- | --- |
| 26/12/2026 | 1.4.8 | Los tests de Django (`manage.py test`) no salían, y un fallo de Playwright vetaba todo el del proyecto. | RF-26, RF-27, RF-30, RF-64, RF-93 a RF-95, 6.2 |
| 26/12/2026 | 1.4.7 | Solo salían 21 de 714 trabajos: por `--local`, por un npm distinto del que fija el proyecto y porque un test que ni arrancaba vetaba su runner un día. | RF-08, RF-39, RF-58, RF-93, 7.1, 7.2, 7.5 |
| 25/12/2026 | 1.4.6 | Un test que pide a git la lista de ficheros fallaba en los demás equipos, porque la copia no llevaba git. | RF-37 |
| 25/12/2026 | 1.4.5 | Un test temporal con una ruta de su equipo dejaba a otro un día sin tests del proyecto. | RF-93 |
| 25/12/2026 | 1.4.4 | Los agentes añadían `--local` por su cuenta y nada salía: el hook, la ayuda y un aviso les dicen que el equipo lo elige trun. Y al reiniciarse `trund` podía entrar un trabajo de un proyecto con otro en marcha. | RF-08, RF-58, RF-99, 7.2, 7.5 |
| 25/12/2026 | 1.4.3 | Al programar el panel: rutas que faltaban en la API, la salida en directo por la conexión de los cambios y la descarga con un código de un solo uso. Y lo que no coincidía con el programa: mensajes, estados, concesión, códigos 75 y 76 y permisos. | 2, 3.1, RF-39, RF-44, RF-55, RF-78, RF-79, RF-88, RF-60, RF-72, RNF-07, RNF-11, RNF-12, RNF-21, 6.1, 6.2, 6.3, 6.5, 7.1 a 7.5, 8.1, 8.2 |
| 25/12/2026 | 1.4.2 | Lo que vuelve de otro equipo no borra ni pisa nada de la persona, y los secretos de ese equipo se tapan en el historial. | RF-45, RF-94, RNF-14, 7.5 |
| 25/12/2026 | 1.4.1 | El sitio que da otro equipo dura lo que su conexión, y el disco mínimo se puede cambiar. | RF-51, RF-56, 6.2 |
| 25/12/2026 | 1.4 | Varios equipos iguales, con cualquier sistema y en el orden que elige la persona; los trabajos corren de verdad en ellos; canal propio en lugar de SSH; Windows entra en la v1 como H2b; diseño nuevo del panel. Pedido y aprobado por Joaquín el 25/12/2026. | 1.1 a 1.4, 2, 3, RF-18, RF-19, RF-34 a RF-37, RF-40 a RF-42, RF-44 a RF-49, RF-52 a RF-55, RF-57, RF-78 a RF-80, RF-82, RF-86, RF-87, RF-89, RF-90, RF-92 a RF-98, RNF-01, RNF-05, RNF-10, RNF-11, RNF-13, RNF-15 a RNF-17, RNF-21, 6, 7, 8, 9, 10 |
| 25/12/2026 | 1.3 | Vincular equipos con la cuenta de Tailscale, red local antes que Tailscale, menú en la consola, y el panel pasa de H3 a H2. | RF-48, RF-49, RF-78, RF-79, RF-86 a RF-92, RNF-10, RNF-13, RNF-16, RNF-17, CA-22, P-06, 7.3, 9.1 |
| 15/11/2026 | 1.2 | Se decide implementar trun en Go, como un solo binario con el panel embebido. | 10.4, 10.5, RNF-16 |
| 15/11/2026 | 1.1 | La concurrencia por defecto pasa de "por worktree" a "por repo" en cada máquina, porque los repos comparten base de datos y puertos entre worktrees. | RF-18, 3.3, 6.2, 6.4, P-01, P-04, CA-03, CA-15 |
| 15/11/2026 | 1.0 | Versión inicial. | Todos |
