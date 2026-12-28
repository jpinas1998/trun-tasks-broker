# 0006 · Que varios trabajos del mismo proyecto corran a la vez si no se estorban

**Estado:** borrador
**Pedido por:** Joaquín, en la conversación · **Fecha:** 2026-12-28 · **Rama:** `feat/resource-lock`

Es la segunda de tres: después de [0005](0005-medir-el-reparto.md) (medir) y antes de
[0007](0007-entornos-preparados.md) (los entornos en los demás equipos).

## Análisis

Lo pedido, con sus palabras: «Un solo trabaja por proyecto a la vez. 5 de los 6 que esperan están parados por esa regla, aunque sean
ramas distintas»; «Entonces mientras la Mac está con 0 de 6. Esto es lo que lo frena».

**Cómo funciona hoy.** `ocupa` (`internal/plan/plan.go`) no deja entrar un trabajo en un equipo si allí corre otro del mismo proyecto
(RF-18). Se decidió el 15/11/2026 porque los worktrees comparten base de datos y puertos.

**Lo que dicen los datos** (2.244 trabajos del Ubuntu, del 25 al 28/12/2026):

- Esa regla es el 97 % de la espera antes de empezar: 54,7 h de 56,6. Mientras había cola, el Ubuntu usaba la mitad de sus núcleos.
- 1.433 trabajos de menos de 30 s esperaron 21,8 h para ejecutar 3 h.
- La mitad no comparte nada: 1.146 son Vitest, `tsc`, pytest y parecidos. Los tests de voltia, eco y caefy usan SQLite en memoria; solo
  tocan PostgreSQL si se les pide (`TEST_USE_POSTGRES`, `DATABASE_URL`).

**Lo que se gana.** Repitiendo esos trabajos con el planificador real y las reglas R-1, R-2 y R-4, la espera baja de 82,8 h a 30,6 (un
63 %) y las esperas de más de 10 minutos, de 140 a 58. Ningún proyecto con más de 25 trabajos espera más que antes. El simulador exagera la
espera de hoy un 27 % y no cuenta la memoria, los choques ni las repeticiones: sirve para comparar reglas, no como promesa.

**El riesgo** es que dos trabajos que sí se estorban corran a la vez. Si uno falla, el agente intentaría arreglar un fallo que no existe; y
si prueba el servidor del otro, puede pasar sin probar nada. En el historial no hay casos que lo descarten, porque hoy nunca coinciden. Lo
cubren R-2 a R-12, con un hueco que se dice en D-4.

**Descartado:** `concurrencia = 2` para todos, que ya existe. Quita más espera en la simulación (a 7,7 h), pero juntaría dos tests
con la misma base de datos sin enterarse.

## Alcance

**Entra:** qué usa cada tipo de trabajo; que solo se esperen los que usan lo mismo; cómo lo declara un proyecto, en su repositorio o
fuera; qué pasa si dos chocan; no llenar la memoria; y verlo en la consola y el panel.

**No entra:** dar a cada trabajo su propia base de datos o su propio puerto (D-7); más núcleos cuando sobran y los cortos primero, que
eran el punto 4 del análisis; y los choques entre proyectos distintos, que siguen como hoy.

## Reglas

Quién espera a quién:

- **R-1** En un mismo equipo, dos trabajos del mismo proyecto (0003, R-28) no corren a la vez si usan algún recurso en común. Si no,
  corren a la vez mientras haya núcleos. En equipos distintos nunca se esperan.
- **R-2** Qué usa cada trabajo, si el proyecto no dice otra cosa:

  | Qué se ejecuta | Qué usa |
  |---|---|
  | Vitest, Jest, pytest, `flutter test`, `dart test`, `tsc --noEmit` y `vue-tsc --noEmit` | nada en común |
  | Django (`manage.py test`), Playwright, `flutter test` con `integration_test` o `-d`, los demás builds, los scripts, la puerta de calidad y todo lo que trun no conoce | `comun` |

  `comun` es un solo recurso por proyecto: todos los de la segunda fila van de uno en uno entre sí, y no estorban a los de la primera. Se mira lo
  que hay dentro del comando, no su nombre ni su perfil: `sh -c`, un script de npm o una tarea usan lo de todos sus comandos, y basta uno de la
  segunda fila para usar `comun`. `cd`, `echo`, `true` y `rm` no cuentan.
- **R-3** Un trabajo de la primera fila pasa a usar `comun` si tiene puesta una variable de base de datos (`DATABASE_URL`, o un nombre con
  `POSTGRES`, `MYSQL` o `MONGO`) o una de `se_quedan`. Se miran las que verá donde corra: las del comando, también las escritas dentro de un `sh -c`, un
  script de npm o una tarea; las que viajan; los valores de prueba de 0007; y las del terminal de ese equipo, que lo comprueba al dar sitio. También
  con `--local` y con un solo equipo. Vacía, 0, `false`, `no` u `off` no cuentan; una `DATABASE_URL` de SQLite, tampoco.
- **R-4** En la misma carpeta, un trabajo que escribe en ella no coincide con ningún otro. Escriben los builds, los scripts, la puerta y lo
  desconocido de la segunda fila, `rm`, y cualquiera que deje ficheros (`--coverage`, `--junitxml`, `salidas`). Y en otro equipo la copia sigue
  siendo de un solo trabajo (0003, R-12): otro de la misma carpeta espera o va a otro equipo.
- **R-5** El proyecto puede decirlo por runner en `.trun.toml`, en una tabla `[usa]`: `django = []`, si no usa nada en común; o con los
  nombres que quiera, `playwright = ["web"]`, y solo se esperan los que comparten alguno. `script` vale para todos los scripts. En una tarea,
  `usa = [...]` vale para toda ella. Lo que diga manda sobre R-2 y R-3, y no sobre R-4. Un trabajo que usa `comun` espera también a los que usan un
  nombre propio, y al revés: trun no sabe si es lo mismo.
- **R-6** Quien no puede entrar por esto no se queda sin turno: mientras espera, ningún trabajo posterior de su proyecto que le estorbe entra
  en el equipo donde va a correr. Los que no le estorban y los de otros proyectos, sí. También hay turno entre equipos, y esto cambia la 0003 (D-15): el que
  lanza sigue pidiendo sitio cada 3 s aunque lo vea ocupado, y el otro le guarda el turno desde la primera petición, sea lo que sea lo que falte (lo mismo
  que otro, núcleos, CPU o memoria). Los que llegan después a su cola van detrás. Lo suelta si el trabajo entra en otro equipo o a los 10 s sin pedirlo.

Si dos chocan:

- **R-7** Un test o un build que, mientras corría, coincidió en ese equipo con otro de su proyecto se repite a solas, en ese mismo equipo, y vale
  lo que salga, en dos casos:
  - Falle o pase, su salida lleva una señal de choque: un puerto ocupado, una base de datos que ya existe, está en uso o está bloqueada. Una señal que
    sale también a solas deja de contar para ese mismo comando durante 30 días.
  - Falla, y la pareja no está probada. Una pareja es su runner y el runner con el que coincidió, en ese proyecto y en ese equipo; si fueron varias, basta
    una sin probar. Queda probada cuando coinciden 3 veces seguidas sin chocar: pasan los dos, o el que falla da lo mismo a solas. Vale 30 días.

  El runner de un trabajo son los de todas sus partes: `npm run typecheck` es `tsc`, y `tsc --noEmit && vitest run`, `tsc` y Vitest. `tsc --noEmit` y `vue-tsc
  --noEmit`, si no hay nada más, ni se repiten ni forman pareja: solo leen su carpeta, y de eso ya se ocupa R-4.
- **R-8** A solas es sin ningún otro trabajo de su proyecto en ese equipo, con el turno de R-6. Se espera como mucho 5 minutos, y nada si alguno de los
  que hay que esperar suele tardar más (la mediana de 0003, R-4). Si no hay hueco, o se agota `--max-wait`, vale el primer resultado, y el resumen dice «sin
  comprobar», con quién coincidió y la orden para comprobarlo. Se puede pedir con `trun --alone <comando>`.
- **R-9** Si a solas va mejor, o ya no lleva la señal, es que chocaron. Con señal, esa pareja deja de coincidir en ese equipo durante 30 días o hasta
  «Volver a probar»; si fueron varias, todas, porque no se sabe cuál. Sin señal puede ser un test inestable: no se separa, pero la cuenta de R-7 vuelve a cero, y
  sus fallos se siguen repitiendo. Todo lo aprendido se olvida si cambia `.trun.toml` o la sección del proyecto en `config.toml`, y lo que se declare en `usa`
  manda sobre ello. Si el código cambió entre las dos ejecuciones, vale la segunda y no se aprende nada.
- **R-10** Lo que falla por primera vez en otro equipo se repite donde se lanzó, como hasta ahora (0003, R-20, R-27 y R-30; 0007, R-17), coincidiera allí o no: corre con R-1,
  sin ir a solas. Si aquí fallan los mismos tests y sin señal de choque, vale ese rojo. Si no, y R-7 lo pide por algo de aquí, se repite una vez más, a solas:
  es la última. Si aquí va mejor, con señal en la de allí cuenta como choque, y sin ella, como cosa del equipo: solo se apunta uno de los dos.
- **R-11** Qué se repite por coincidir se decide mirando dentro del comando, como en R-2: solo si todas sus partes son tests o builds que trun conoce. Con un script
  o algo desconocido dentro, no se repite, se llame como se llame, salvo con `repetir = true`; el resumen dice con quién coincidió. Tampoco lo cancelado ni lo que
  agotó su tiempo. Con `--host` sí, porque es en el mismo equipo.
- **R-12** La salida que se lee es una sola. Sin terminal, un test o un build guarda su salida desde que empieza y suelta al acabar solo la que
  vale, como en 0003 R-31; si lo cortan, suelta la que tenga. Al empezar dice cómo verla mientras: `trun logs <id> -f`. No la guardan los que no se repiten por
  coincidir (R-11 y `tsc --noEmit`), ni con «uno» ni con `--alone`, que no coinciden con nadie. Si pasa de 32 MB, la suelta y ya no se repite: el resumen dice con quién coincidió y la orden para comprobarlo. En
  un terminal se ve en directo, y antes de la segunda se avisa de que es la que vale.

Que quepa en el equipo:

- **R-13** Un equipo con menos del 15 % de la memoria disponible, y con algún trabajo en marcha, no admite otro. Sin ninguno en marcha,
  admite uno: la cola nunca se para por esto. Se mira al decidir, no cada 30 s como hoy. Se cambia en `[admision] ram_libre_pct`, en cada equipo.
- **R-14** El presupuesto de núcleos, el límite de CPU, la pausa entre trabajos y el orden de llegada siguen igual.

Ajustes y lo que se ve:

- **R-15** «Cuántos a la vez por proyecto» gana una opción, «Los que no se estorben» (`concurrencia = "recurso"`), que pasa a ser la de por
  defecto. R-1 y R-4 valen siempre; «uno», «uno por carpeta» y un número son un tope que se suma a ellas. Entre dos trabajos del mismo proyecto con
  ajustes distintos se cumplen los dos topes, y al cambiarlo vale también para los que ya están en la cola.
- **R-16** Un grupo que nunca cambió ese ajuste pasa al nuevo cuando todos sus equipos llevan esta versión, como un cambio más, y un aviso en el
  panel lo dice, con «Volver a uno». Hasta entonces no se puede elegir, y Ajustes dice qué equipo falta por actualizar. Si alguien lo había
  cambiado, se queda como está.
- **R-17** Lo que se puede escribir en `.trun.toml` se puede escribir también, para un proyecto, en `config.toml` del equipo que lanza, bajo
  `[proyecto."<nombre>"]`: así no hay que tocar cada repositorio. El nombre es el corto, que enseña `trun status`, o el de `origin`, que enseña
  `--dry-run`. Si dos proyectos comparten el corto, ese no vale para ninguno y se avisa. Manda sobre los perfiles globales, y el `.trun.toml` del
  repositorio manda sobre él, clave a clave.
- **R-18** Un trabajo que espera por esto, por su carpeta o por el tope de R-15, dice qué usa y quién lo tiene: «espera a #2334 (django): los dos usan lo común de voltia». `trun
  --dry-run` dice qué usa el comando y de dónde sale: de serie, por una variable, o declarado.

## Criterios de aceptación

- **CA-1** Dados tres `vitest run` de tres worktrees del mismo proyecto, en un equipo con 6 núcleos libres, entonces corren los tres a la vez; y
  tras 3 veces seguidas sin fallos, la pareja queda probada.
- **CA-2** Dados dos `manage.py test` del mismo proyecto y un `vitest run`, entonces los de Django van uno tras otro, y Vitest no espera a ninguno.
- **CA-3** Dados `sh -c "vitest run && playwright test"`, un `npm test` que hace `playwright test && vitest run`, y `next build`, entonces los tres
  usan `comun`; y `npm run typecheck`, que hace `tsc --noEmit`, y `rm -rf coverage && vitest run`, no.
- **CA-4** Dado `USA_REDIS=1 pytest`, con esa variable en `se_quedan`; `TEST_USE_POSTGRES=1 pytest --local` con un solo equipo; y un script de npm que
  hace `TEST_USE_POSTGRES=1 vitest run`, entonces los tres usan `comun`; con `DATABASE_URL=sqlite://` o `TEST_USE_POSTGRES=0`, no. Y si la variable solo
  está en el terminal del otro equipo, allí también.
- **CA-5** Dados `next build` y `tsc --noEmit` de la misma carpeta, o dos `vitest run --coverage`, entonces van uno tras otro; de dos carpetas, los
  segundos van a la vez; y `tsc --noEmit` y `vitest run` de la misma, también. Dos trabajos de la misma carpeta no comparten la copia de otro equipo.
- **CA-6** Dado `[usa] django = []`, entonces dos Django de dos carpetas coinciden, y dos Playwright, no. Con `script = ["bd"]` y `playwright = ["web"]`,
  un script y un Playwright coinciden; y con solo lo primero, no. Dos `flutter test integration_test` van uno tras otro, y dos `flutter test`, a la vez.
- **CA-7** Dados trabajos que llegan sin parar con `usa = ["bd"]`, y también desde otro equipo, entonces un script que espera entra en cuanto terminan
  los que había al llegar él; y los de otros proyectos no se paran. Dado un equipo con trabajos propios que no paran, usen `comun` o sean Vitest que esperan por
  núcleos, un script que otro le manda con `--host` entra en cuanto acaban los que había al pedirlo.
- **CA-8** Dados dos tests que usan el mismo puerto sin decirlo, cuando chocan, falle el que entró primero o el segundo, entonces el que falla se
  repite a solas aunque la pareja estuviera probada y un tercero del proyecto, de cualquier runner, quiera entrar; el código es 0, el resumen dice con cuál
  chocó, y esa pareja ya no coincide en ese equipo. Si chocó con un Jest y un pytest a la vez, se separa de los dos.
- **CA-9** Dado un test que no puede abrir su puerto y pasa contra el servidor de otra rama, con el error en su salida, entonces se repite a solas y vale
  lo que salga. Dado uno que escribe ese mismo error siempre, también a solas, se repite una vez y no más; y otro comando del mismo runner que choca de verdad sí
  se repite.
- **CA-10** Dado un test roto de verdad que coincide siempre con otro, entonces se repite como mucho 3 veces en ese equipo, sale en rojo con sus
  fallos y la pareja queda probada; el cuarto fallo no se repite. Si solo coincide con un `tsc --noEmit`, no se repite nunca; un `tsc --noEmit` que falla, tampoco;
  y `sh -c "tsc --noEmit && vitest run"`, sí.
- **CA-11** Dado un test inestable que falla al coincidir y pasa a solas, sin señal, 5 veces, entonces las 5 vale el verde y la pareja sigue coincidiendo.
- **CA-12** Dado un test que falla por primera vez en otro equipo, solo, y se repite donde se lanzó mientras corre allí otro del proyecto con su mismo puerto, entonces
  se repite una vez más, a solas, y el código es 0. Si falla en los dos por el mismo test y sin señal, sale en rojo con dos ejecuciones. Si coincidió en el otro equipo
  y aquí pasa, sin señal queda apuntado el equipo y no la pareja; con señal, al revés.
- **CA-13** Dado `trun npx jest --json > r.json` que se repite, entonces el fichero solo tiene la segunda salida, también si el otro llegó cuando ya había
  escrito; y `trun logs <id> -f` enseña la primera mientras corre.
- **CA-14** Dado un script que falla tras coincidir con un test, o `npm run build:release`, que hace `vite build && node publicar.mjs`, entonces no se repiten, y el
  resumen nombra el otro trabajo.
- **CA-15** Dado un proyecto con una puerta que suele durar 30 minutos en marcha, cuando un test que coincidió con ella falla, entonces termina enseguida
  con su primer resultado y «sin comprobar», y los demás del proyecto no se paran.
- **CA-16** Dado un equipo con el 10 % de la memoria disponible y un trabajo en marcha, entonces el siguiente va a otro equipo o espera, y
  dice que es por la memoria; sin ninguno en marcha, entra. Si la memoria baja entre dos admisiones seguidas, la segunda ya lo ve.
- **CA-17** Dado un proyecto con `concurrencia = 2`, entonces dos Django van uno tras otro, dos Vitest a la vez, y un tercero espera.
- **CA-18** Dado un grupo de dos equipos que nunca cambió el ajuste, con uno sin actualizar, entonces sigue en «uno» y los demás ajustes llegan a los
  dos; al actualizar el segundo, pasa al nuevo en los dos y sale el aviso. Dado uno con `2` puesto por una persona, también antes de vincularse, sigue en
  2. «Volver a uno» vale también para lo que ya está en la cola.
- **CA-19** Dado `[proyecto."voltia".usa]` con `script = []` en `config.toml`, entonces vale sin tocar el repositorio; si su `.trun.toml` dice otra
  cosa, vale la del repositorio; y con dos proyectos que se llaman igual, no vale para ninguno y se avisa.
- **CA-20** Dado el historial de 0005 R-15, entonces con R-1, R-2 y R-4 la espera total baja al menos un 50 % respecto a «uno», y ningún proyecto con más de 25
  trabajos espera más que antes.
- **CA-21** Dado `trund` reiniciado con dos trabajos del mismo proyecto en marcha, entonces los dos siguen, otro que use lo mismo espera, y si uno
  falla por un choque de antes del reinicio, se repite igual.
- **CA-22** Dada una semana de uso con 0005 puesta, entonces la espera por trabajo baja al menos un 40 % respecto a la semana anterior, y menos del 2 % de
  los trabajos acaba «sin comprobar».

## Diseño

- `internal/perfil`: cada tipo de comando dice qué usa (R-2), junto a sus núcleos. Un comando compuesto suma lo de todas sus partes, en vez de
  quedarse con la primera o la última, como hace hoy al elegir el runner; `partes` deja de tirar las variables que encuentra dentro.
- `internal/plan`: `Trabajo` gana qué usa y si escribe en su carpeta, y `ocupa` compara eso en vez de contar los del proyecto. El turno de R-6
  usa `tomadas`, que ya reserva sitio a quien va delante, pero solo frente a los que le estorban; `Ceder` deja de decir que no por tener cola propia:
  apunta el turno de quien pide, con la hora de este equipo, y manda el orden de llegada. `decidir` ya no descarta sin pedir al equipo que ve ocupado. El límite de memoria va en `sitio`, junto al de la CPU. Todo se prueba sin E/S.
- `internal/daemon`: con quién coincidió cada trabajo se guarda en disco. Las parejas, probadas o separadas, son de cada equipo y van junto a las marcas
  (`sabe.go`). `Corre` lleva qué usa cada trabajo.
- `internal/resultado`: las señales de choque de R-7, una lista corta con sus pruebas.
- `internal/cliente`: la repetición a solas y guardar la salida son las piezas de 0003 R-20 y R-31, con otro motivo, también para los que corren aquí.
- `internal/config`: la tabla `[usa]`, `usa` en las tareas, `[proyecto."…"]` en la global y `concurrencia = "recurso"`. La huella que suelta lo aprendido mira
  también esa sección. «Nunca cambió el ajuste» es que el contador del grupo está a cero y el valor es `"repo"`: un número puesto antes de vincularse no lo mueve.
- El canal lleva qué usa cada trabajo, para que el equipo que lo recibe decida igual (0003, R-6).
- Panel: la opción nueva en Ajustes, el motivo en la cola, y las parejas que no coinciden en la página del equipo, con «Volver a probar».

## Plan de pruebas

| CA | Prueba |
|---|---|
| CA-1 | `internal/plan/plan_test.go` y `e2e/e2e_test.go` |
| CA-2 | `internal/plan/plan_test.go` y `e2e/e2e_test.go` |
| CA-3 | `internal/perfil/salir_test.go` |
| CA-4 | `internal/perfil/salir_test.go`, `internal/plan/plan_test.go` y `e2e/remoto_test.go` |
| CA-5 | `internal/plan/plan_test.go` y `e2e/remoto_test.go` |
| CA-6 | `internal/plan/plan_test.go` |
| CA-7 | `internal/plan/plan_test.go` y `e2e/remoto_test.go` |
| CA-8 | `e2e/remoto_test.go`, con dos tests que abren el mismo puerto |
| CA-9 | `e2e/e2e_test.go` |
| CA-10 | `e2e/e2e_test.go` |
| CA-11 | `e2e/e2e_test.go` |
| CA-12 | `e2e/remoto_test.go` |
| CA-13 | `e2e/e2e_test.go` |
| CA-14 | `e2e/e2e_test.go` |
| CA-15 | `internal/plan/plan_test.go` y `e2e/e2e_test.go` |
| CA-16 | `internal/plan/plan_test.go` y `e2e/e2e_test.go` |
| CA-17 | `internal/plan/plan_test.go` |
| CA-18 | `internal/grupo`, prueba nueva, `e2e/equipos_test.go` y `e2e/navegador_test.go` |
| CA-19 | `e2e/e2e_test.go` |
| CA-20 | `internal/simula`, la prueba de 0005 R-14 |
| CA-21 | `e2e/e2e_test.go` |
| CA-22 | manual: `trun stats --days 7` antes y después, guardado en `docs/resultados/` |

## Impacto

- **Cambia una decisión de fondo:** «un trabajo por repo en cada máquina» (RF-18, `CLAUDE.md` y la 1.1 del SPEC). Al aprobarla se escribe su
  ADR y se corrige `CLAUDE.md`.
- **Los equipos irán más cargados:** los núcleos que hoy sobran con cola se usan. Los límites de RNF-01 no cambian, y se comprueban otra vez con
  `e2e/ca02.py`.
- **Algunos fallos tardarán el doble en salir**, los que se repiten. En esos cuatro días habrían sido 6,7 h como mucho, si se repitieran todos.
- **El Mac tiene 8 GB:** sin R-13, varios trabajos a la vez lo llevarían a usar el disco como memoria. Frena a los siguientes, no a los que ya
  entraron y siguen creciendo.
- **Los agentes ven la salida de tests y builds al acabar**, no según sale. Los scripts siguen en directo.
- **CA-03 del SPEC** cambia: del mismo repo, solo se esperan los que usan lo mismo.
- **Documentación:** `docs/SPEC.md` 1.5 (3.3, RF-01, RF-18, RF-41, RF-101, 6.2, 6.4, 7.1 y CA-03), `docs/cases.md` (una columna «Qué usa»), la 0003 (R-3,
  R-20, R-31 y D-15) y la 0004 (R-15).

## Preguntas abiertas

Ninguna.

## Decisiones

- **D-1** (al escribirla, delicada) ¿Se quita «uno por proyecto»? → Sí, por defecto: solo se esperan los que usan lo mismo (R-1).
  - Por qué: es casi toda la espera, y la mitad de los trabajos no comparte nada.
  - Otras opciones: B) dejarlo y que cada proyecto lo cambie; C) dos a la vez para todos, que espera menos pero junta los que chocan.
- **D-2** (al escribirla) ¿Los que comparten algo se separan por tipo (base de datos, navegador, scripts)? → No: de uno en uno todos ellos (R-2).
  - Por qué: un script puede usar cualquier cosa. Separarlos ahorraría en la simulación unas 7 h más de espera. Es el siguiente paso si 0005 dice que compensa, y cada proyecto puede hacerlo ya con `[usa]`.
  - Otras opciones: B) separarlos desde el principio: es la cifra de 22 h que te di en el análisis, con más riesgo de choques.
- **D-3** (al escribirla) ¿Y pytest, que a veces usa una base de datos? → Corre a la vez, salvo que una variable diga que la usa (R-2, R-3).
  - Por qué: los dos proyectos que lo usan van con SQLite en memoria. En caefy, pytest es lo que más espera: 9,8 h.
  - Otras opciones: B) de uno en uno, como Django, y que cada proyecto lo suelte.
- **D-4** (ronda 2, delicada) ¿Y si dos chocan sin que nadie lo haya dicho? → Se repite a solas si hay señal de choque, aunque haya pasado, o si falla y esa pareja aún no está probada; y vale eso (R-7).
  - Por qué: el agente no puede recibir un fallo que solo es de coincidir. Quedan dos huecos: una pareja probada que choca sin dejar señal da un rojo falso, y un test que pasa contra el servidor de otra rama sin decirlo en su salida, un verde falso. Los dos se cierran con `[usa]`. En los tests de voltia y caefy que he mirado y abren un puerto, se pide uno libre, así que esos no chocan.
  - Otras opciones: B) probar cada comando por separado: cierra el primer hueco y repite muchos más fallos de verdad; C) no repetir y solo decirlo.
- **D-5** (al escribirla) ¿Cuánta memoria se deja libre? → El 15 % (R-13).
  - Por qué: el Mac está ahora en el 43 % disponible. Es un freno para casos extremos, no un reparto por memoria.
  - Otras opciones: B) no mirarla, como hoy; C) reservar por trabajo lo que gastó la última vez, cuando 0005 lo mida.
- **D-6** (al escribirla, delicada) ¿Se cambia solo al actualizar? → Sí, si nadie había tocado ese ajuste y todos los equipos están al día, con un aviso y «Volver a uno» (R-16).
  - Por qué: si hay que ir a cambiarlo, quien más lo necesita no se entera.
  - Otras opciones: B) seguir igual y ofrecerlo en Ajustes.
- **D-7** (idea) ¿Dar a cada trabajo su base de datos y su puerto? → Fuera.
  - Por qué: exige que cada proyecto lea un número que ponga trun. Permitiría que tampoco se esperaran los de Django y Playwright.
  - Otras opciones: B) añadir ya la variable y que la use quien quiera.
- **D-8** (al escribirla) ¿Puede un proyecto con muchos agentes quedarse con el equipo? → Puede llenarlo, pero los demás entran por orden de llegada (R-14).
  - Por qué: en la simulación ningún proyecto con más de 25 trabajos espera más que hoy. 0005 dirá si pasa.
  - Otras opciones: B) guardar siempre sitio para un segundo proyecto.
- **D-9** (ronda 1) ¿Y dos trabajos de la misma carpeta? → A la vez solo si ninguno escribe en ella (R-4).
  - Por qué: un build rehace ficheros que otro está leyendo. Cuesta 2 h más de espera en la simulación.
  - Otras opciones: B) solo separar a dos que escriben lo mismo.
- **D-10** (ronda 2) ¿Cuánto se espera para repetir a solas? → 5 minutos, y nada si se sabe que no va a haber hueco; después vale lo primero, dicho como «sin comprobar» (R-8).
  - Por qué: una puerta de calidad en marcha puede durar media hora. Un agente no puede quedarse parado, ni parar al proyecto mientras.
  - Otras opciones: B) esperar siempre; C) no esperar nunca.
- **D-11** (al escribirla) ¿Se puede declarar sin tocar el repositorio? → Sí, en `config.toml` del equipo que lanza (R-17).
  - Por qué: ninguno de tus proyectos tiene `.trun.toml`.
  - Otras opciones: B) solo en el repositorio, que comparte lo dicho con todos tus equipos.
- **D-12** (ronda 2) ¿Cuándo ve un agente la salida de un test o un build? → Al acabar, y solo la que vale; mientras, con `trun logs <id> -f` (R-12).
  - Por qué: el primero de los dos que chocan casi siempre ha escrito algo ya cuando entra el segundo. Si su salida ya se hubiera leído, no se podría repetir sin dejar dos.
  - Otras opciones: B) en directo, y si choca decir que se repita a mano: el agente recibe un rojo falso con una nota.
- **D-13** (ronda 2) ¿Y si a solas va mejor, pero no hay señal de choque? → Vale lo de a solas, y no se separan (R-9).
  - Por qué: puede ser un test inestable, y separar Vitest de Vitest por eso devolvería el proyecto a uno en uno durante un mes.
  - Otras opciones: B) separarlos a la segunda vez, como decía la primera versión.
- **D-14** (ronda 2) Si falla en otro equipo y además coincidió allí, ¿a quién se culpa? → Sin señal, al equipo; con señal, a coincidir (R-10).
  - Por qué: en cuatro días se repitieron 284 trabajos por cosas del equipo. Sin culpar a nadie, volvería a fallar igual cada vez.
  - Otras opciones: B) no apuntar nada.
- **D-15** (ronda 2) ¿Hay turno entre equipos? → Sí: el que ejecuta guarda el turno a quien se lo pide, por orden de llegada (R-6). Cambia la D-15 de la 0003.
  - Por qué: sin él, un trabajo mandado a un equipo que siempre tiene cola propia no entraría nunca. No hace falta que todos estén conectados.
  - Otras opciones: B) una sola cola para todos los equipos, que sí lo exige.
- **D-16** (ronda 3) Lo que falla en otro equipo y se repite aquí, ¿espera a estar solo? → No: corre como cualquiera, y solo si falla distinto y coincidió, una vez más a solas (R-10).
  - Por qué: son unas 70 repeticiones al día. Si cada una parase al proyecto hasta 5 minutos, se perdería parte de lo ganado.
  - Otras opciones: B) siempre a solas, como proponía el revisor: como mucho dos ejecuciones, y más espera.
- **D-17** (ronda 3) ¿Se reparte a los demás equipos qué parejas chocan? → No: cada equipo aprende lo suyo (R-9).
  - Por qué: cuesta una repetición más por equipo y ahorra tener que ponerlos de acuerdo.
  - Otras opciones: B) un dato común del grupo, como decía la primera versión.

## Solución

_Pendiente: se escribe al desarrollar._

## Resultado

_Pendiente: se escribe al cerrar._

## Registro del ciclo

| Fecha | Fase | Resultado |
|---|---|---|
| 2026-12-28 | análisis | El 97 % de la espera antes de empezar es la regla «uno por proyecto», y la mitad de esos trabajos no comparte nada. Regla simulada con el planificador real |
| 2026-12-28 | especificación | 13 reglas y 15 criterios |
| 2026-12-28 | ronda 1 | 3 graves, 6 importantes y 1 menor, aceptados: quien repite a solas podía no encontrar hueco nunca; un comando con Playwright dentro pasaba por inofensivo; y una pareja probada ya no se comprobaba jamás. En esto último se eligió otra opción que la del revisor, por su coste (D-4). Quedan 17 reglas y 20 criterios |
| 2026-12-28 | ronda 2 | 4 graves, 5 importantes y 1 menor, aceptados: el primero de dos que chocan recibía un rojo falso, un verde contra el servidor de otra rama no se comprobaba, a los 5 minutos valía el rojo de otro equipo, y no había turno entre equipos. En dos puntos se eligió otra opción que la del revisor (D-13 y D-14). Quedan 17 reglas y 22 criterios |
| 2026-12-28 | ronda 3 | La segunda trajo graves. 4 graves y 3 importantes, aceptados: lo que se repite donde se lanzó también puede chocar, «a solas» no lo era del todo, un build con un script dentro podía publicar dos veces, y el turno entre equipos no llegaba a pedirse. En lo primero se eligió otra opción que la del revisor (D-16). Quedan 18 reglas y 22 criterios. Lo corregido en esta ronda no lo ha leído otro revisor |
