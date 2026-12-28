# 0005 · Medir el reparto: cuánto se espera, por qué y si va a mejor

**Estado:** en desarrollo
**Pedido por:** Joaquín, en la conversación · **Fecha:** 2026-12-28 · **Rama:** `feat/stats-waiting`

Es la primera de tres que van en este orden: esta, [0006](0006-candado-por-recurso.md) (qué puede correr a la vez) y
[0007](0007-entornos-preparados.md) (los entornos en los demás equipos). Va antes para poder comparar.

## Análisis

Lo pedido, con sus palabras: «necesito hacerlo solido y profesional. y poder medir y grrantizarlo q funcione y no sea un
cuello de botella»; y «maziximisar el rendimiento entre las maquinas conectadas».

**Lo que dicen los datos.** Historial de 2.244 trabajos lanzados desde el Ubuntu entre el 25 y el 28/12/2026:

- 65 h en cola (56,5 antes de empezar y 8,5 para repetirse) por 56 h de ejecución. La mitad no espera nada; uno de cada veinte,
  más de 10 minutos.
- Para saber por qué se esperaba hubo que leer textos sueltos del recorrido y simular la cola aparte: trun no lo guarda.

**Lo que hoy se mide mal o no se mide:**

- Lo que se cancela o se abandona en la cola no aparece en `trun stats` ni llega a los demás equipos:
  `internal/historial/todos.go` (`Terminados` y `Cerrados`) solo lee lo que tiene inicio. Son justo los que más pueden haber
  esperado, así que las cifras salen mejores de lo que son.
- «HORAS CPU» son duración × núcleos concedidos (`Estadisticas`), no CPU usada: un trabajo con 4 núcleos que usa uno cuenta
  por cuatro.
- La espera sale como una media. Con esperas de 0 s y de 50 min, la media no describe a nadie. Y en un trabajo que se repite aquí
  incluye lo que corrió en el otro equipo, porque el inicio se vuelve a poner (`internal/daemon/reserva.go`, `admitir`).
- Ese inicio se guarda en memoria al admitir y en disco más tarde. Si `trund` se para entre medias, se pierde: «#3 no se pudo
  guardar: sql: database is closed», y los demás equipos no saben nunca cómo acabó. `TestPanelReinicio` falló por esto 1 de 7 veces.
- CA-23 mide el sobrecoste sin la pausa entre trabajos (`admit_spacing_s = 0`). Con la de verdad, 1,5 s, 50 trabajos mínimos
  lanzados a la vez tardan 89 s en lugar de 2.
- No hay integración continua, aunque RNF-22 pide el informe de cobertura en ella. `internal/daemon` e `internal/cliente` salen
  al 5 % y al 7 % porque los cubren las e2e, que no cuentan.

**Descartado:** un servicio de métricas aparte (Prometheus o parecido). Todo está ya en el historial de cada equipo.

## Alcance

**Entra:** guardar por qué espera cada trabajo y cuánto usa de verdad; que no se pierda ninguno; `trun stats` y el Historial
del panel con lo que importa; tres objetivos a la vista; el simulador como prueba fija; y las pruebas en cada pull request.

**No entra:** cambiar cómo se reparte (0006 y 0007); quitar o acortar la pausa entre trabajos (D-6); gráficas nuevas; y la
prueba de 30 minutos de CA-02 del SPEC, que sigue pendiente en H1.

## Reglas

Que no se pierda nada:

- **R-1** Todo trabajo pedido queda en el historial con su final, también si se fue de la cola: cancelado, abandonado
  (`--max-wait`, o quien lo lanzó murió) o sin equipo. Llega igual a los demás equipos. En el Historial del panel sigue sin
  contar como trabajo (0004, R-10); se cuenta aparte, como «se fueron sin empezar».
- **R-2** El inicio de un trabajo se guarda en disco antes de decirle que empiece, y `trund` no cierra el historial al pararse
  hasta guardar lo que tenga a medias. Si el disco no deja guardar, el trabajo corre igual y se avisa en `daemon.log` (RNF-06).
- **R-3** Si `trund` se para o muere, un trabajo que vuelve a pedir turno conserva su número y lo que llevaba esperado: es el mismo
  trabajo, no otro. También si `trund` no vuelve y el trabajo corre sin él (RF-11). Lo esperado y sus causas se guardan en disco al cambiar
  de causa y cada 15 s; lo que falte tras un reinicio cuenta como `stopped`. Lo que había empezado y no vuelve se cierra como `cancelado`, con
  el motivo «trund se paró», y no cuenta como fallo; lo que estaba en la cola, como `abandonado`, a la última hora guardada. Los dos llegan a
  los demás equipos, y si uno dado por ido vuelve, deja de contar como ido en todos.

Por qué se espera:

- **R-4** La espera de un trabajo es la suma de sus ratos en cola, en todas sus vueltas: antes de empezar, para relanzarse y para
  repetirse. No incluye copiar, instalar ni ejecutar. De cada una se guarda cuánto fue por cada causa, y las causas suman la espera:

  | Causa | Cuándo |
  |---|---|
  | `resource` | otro trabajo usa lo mismo, hay un tope por proyecto, o se espera para correr a solas (0006); y cuál, con su equipo y su número |
  | `folder` | otro trabajo usa su carpeta (0006, R-4), o su copia en ese equipo (0003, R-12) |
  | `cores` | no quedan núcleos libres |
  | `cpu` | la CPU está por encima del límite |
  | `memory` | queda poca memoria (0006) |
  | `pause` | la pausa entre dos trabajos (RF-16) |
  | `turn` | otro que va delante espera ese mismo sitio; si a ese lo para `pause`, `reply` o `stopped`, la causa es la suya |
  | `reply` | se ha pedido sitio a otro equipo y aún no contesta, o dice que no sin otra causa |
  | `environment` | ese equipo está preparando el entorno (0007) |
  | `machine` | ese equipo no recibe trabajos |
  | `stopped` | la cola está en pausa, o trun está arrancando o actualizándose |

  En cada momento hay una sola causa: `stopped`, si la cola está parada; `reply`, si hay una petición sin contestar; y si no, la del
  primer equipo de la lista que puede hacer el trabajo. Si el otro equipo retuvo la petición, dice cuánto y por qué causa, también cuando da
  sitio, y esos segundos van a esa causa.
- **R-5** Aparte se guarda la **espera con sitio**: los segundos en que algún equipo conectado, también el que lanza, con «Usar»
  encendido y sin frenar por CPU ni por memoria, tenía libres los núcleos que le habría dado: los que pide el trabajo o todo su presupuesto, lo
  que sea menor. Cuenta aunque ese equipo no pudiera hacerlo, y se reparte por motivo («usa lo mismo que otro», «solo puede correr aquí: usa
  localhost:3000», «falta el entorno»…); si había varios, el del primero de la lista. No cuentan los ratos de `pause`, `reply` y `stopped`. Es la
  cifra que dice si se desaprovechan equipos.

Cuánto se usa:

- **R-6** De cada trabajo se guarda la CPU usada de verdad, con sus procesos hijos, y la memoria máxima de todo su árbol. El árbol se mira
  cada 5 s. La CPU es la mayor entre lo que dice el sistema al acabar y lo sumado del árbol, porque el sistema no cuenta los hijos de lo que
  se corta. Lo que no se pudo medir sale «sin medir», nunca 0. Si hubo varias ejecuciones, la CPU las suma, con la de las que no valieron
  aparte, y la memoria es la mayor. El árbol se mira también justo antes de cortarlo.
- **R-7** En lo que lee una persona, «CPU usada» es esto, y lo que hoy se llama «HORAS CPU» pasa a «núcleos reservados». Los trabajos
  anteriores a esta versión solo tienen lo segundo, y no se mezclan en la misma suma.

Qué se enseña:

- **R-8** `trun stats` empieza por un resumen del periodo, con el anterior igual de largo al lado: cuántos trabajos y cuántos se fueron sin
  empezar; la espera de la mitad, la del 95 % y la peor; la espera por causas, de más a menos, con el proyecto y el trabajo que más hizo
  esperar; la espera con sitio, por motivo; de cada equipo, qué parte de sus núcleos estuvo reservada mientras estaba encendido, contando
  también lo que luego no valió, las copias y las instalaciones; cuántos salieron a otro equipo, cuántos se repitieron y por qué; y cuántos
  llevaban `--local`, con los tres motivos más frecuentes y «otros». Un día apagado cuenta como 0 s encendido, y se
  compara igual. Si de un equipo no han llegado los datos de un día, se dice cuál, y no se comparan ni su uso ni los totales. Debajo, la tabla de ahora, con la
  espera de la mitad y la del 95 % en lugar de la media, y la memoria máxima.
- **R-9** La espera, sus causas y los objetivos cuentan todos los trabajos pedidos; los que se fueron, hasta que se fueron. Duración, fallos y
  CPU, solo los que empezaron. La duración es la de la ejecución que vale, sin los ratos en cola de después. Un trabajo cuenta en el periodo en
  que acabó o se fue; el que sigue en la cola, en el de ahora, con lo que lleva. Los de antes de esta versión no tienen causas y no entran en ellas ni en
  los objetivos: el resumen dice desde cuándo se mide.
- **R-10** `trun stats --json` sigue dando la lista de hoy: mismas claves, y claves nuevas en cada fila. `horas_cpu` sigue siendo lo
  reservado, y la ayuda lo dice; lo usado es `cpu_used_h`. Solo cambia `espera_media_s`, que en los trabajos nuevos es la de R-4. El resumen
  sale con `trun stats --summary --json`.
- **R-11** El Historial del panel enseña ese resumen en un bloque, «Cómo va el reparto», con los objetivos. Pulsar una causa enseña los
  trabajos que esperaron por ella.
- **R-12** Hay tres objetivos, sobre los últimos 7 días de todos los equipos, iguales para todos. Cada uno dice si se cumple y, si no, la causa
  que más pesa. `stopped` no cuenta en ninguno:
  - El 95 % de los trabajos pedidos espera menos de 60 s. El que agota `--max-wait` cuenta como que pasó de 60.
  - Menos del 10 % de la espera es espera con sitio, o menos de 10 minutos en total.
  - Menos del 5 % de los que salen a otro equipo acaba en otro por algo de ese equipo: allí sale peor que donde se lanzó, no llega a cargar, o
    falta un programa o una dependencia. Las copias que fallan y los cortes de red se enseñan aparte.

  Con menos de 50 trabajos se dice «Aún no hay bastantes trabajos», sin aprobar ni suspender. En el tercero cuentan los que
  salieron.
- **R-13** Los objetivos solo informan: no cambian el reparto, no bloquean nada y no avisan al agente.

Que no empeore:

- **R-14** Una prueba vuelve a pasar un historial real por `internal/plan` y falla si la espera total, o la del 95 %, sale más de un 5 %
  peor que la guardada. Si sale más de un 5 % mejor también falla, hasta guardar la cifra nueva: si no, lo
  ganado se podría perder sin que nadie lo viera. Subirla exige decirlo en la spec que lo cause. La prueba tarda menos de 10 s.
- **R-15** Ese historial va en el repositorio sin nada que identifique: ni comandos, ni rutas, ni nombres de proyectos, ramas o equipos. Solo
  los núcleos de cada equipo y, de cada trabajo: cuándo llegó, contado desde el primero; un número de proyecto, de carpeta, de comando y de equipo que
  lo lanzó; el tipo de runner; si comparte algo o escribe en su carpeta (0006); los núcleos; si podía salir; cuánto duró en cada equipo, marcado
  como estimado donde no corrió; y si no llegó a empezar, cuánto esperó hasta irse.
- **R-16** Otra prueba lanza 50 trabajos a la vez con los ajustes por defecto, sin tocar la pausa. Falla si alguno no termina, si tardan más
  de 120 s en total, si se pasa del presupuesto de núcleos, o si las causas no suman la espera medida desde fuera, de lanzarlo a que empieza el
  comando, con 1 s de margen por trabajo.
- **R-17** En cada pull request corren en Linux `go vet`, las pruebas y las e2e, con un informe de cobertura que cuenta también lo que
  recorren las e2e. Falla por debajo del 80 % en lo que dice RNF-22.

## Criterios de aceptación

- **CA-1** Dado un trabajo cancelado tras esperar 5 s en la cola, entonces sale en `trun stats` como que se fue sin empezar, con su
  espera y su causa, en este equipo y en los demás; y en el Historial no suma como trabajo.
- **CA-2** Dado `trund` parado, y también muerto con `kill -9`, justo después de admitir un trabajo, 3 veces cada uno en las
  pruebas y 50 a mano, entonces los demás equipos saben siempre cómo acabó, y al pararse `daemon.log` no dice nunca «no se pudo guardar».
- **CA-3** Dado un reinicio con 3 trabajos en cola, entonces quedan 3 filas, no 6, con el mismo número y la espera de antes y después del
  reinicio sumada, con sus causas; y ninguna cuenta como fallo. Si `trund` no puede volver, un trabajo en cola corre aquí y queda una sola fila.
- **CA-4** Dado un trabajo que espera 4 s por otro que usa lo mismo y después 3 s porque no hay núcleos, entonces quedan 4 s de
  `resource`, con el equipo y el número del otro, y 3 s de `cores`, con 1 s de margen.
- **CA-5** Dado un trabajo sin cola que corre 10 s en otro equipo, falla, espera 3 s y se repite aquí, entonces su espera es de 3 s. Dado uno que
  corre 10 s allí, falla y agota 5 minutos de `--max-wait` para repetirse, entonces su duración es de 10 s y su espera, de 5 minutos.
- **CA-6** Dado un equipo que tarda 5 s en contestar y al final no, entonces son 5 s de `reply`, aunque el trabajo corra aquí. Dados 3 trabajos
  de 3 proyectos que van a la vez a otro equipo con sitio para todos, o que corren aquí, entonces son unos 4,5 s de `pause` y menos de 1 s de `reply`.
- **CA-7** Dado un trabajo con `--local --reason "usa localhost:3000"` que espera 5 s aquí, con este equipo lleno y otro con todos sus núcleos
  libres, entonces son 5 s de espera con sitio, con ese motivo; también si el otro tiene 3 núcleos en total y el trabajo pide 4; y con los dos
  llenos, 0. Si espera a otro que usa lo mismo con núcleos libres aquí, cuenta, con el suyo.
- **CA-8** Dado un programa que usa 2 núcleos durante 10 s y escribe en 500 MB de memoria, en este equipo y en otro, entonces quedan entre 18 y
  22 s de CPU y entre 450 y 600 MB. Dado `sh -c` con un hijo que usa un núcleo, cancelado a los 20 s, entre 15 y 22 s de CPU. Dado uno de 1 s, su
  memoria sale «sin medir».
- **CA-9** Dado un historial de la versión anterior, entonces `trun stats` lo enseña, la CPU usada sale «sin medir» y `--json` da las mismas
  claves con los mismos valores. Y al volver a la versión anterior con trabajos que no empezaron, sus cifras son las de siempre.
- **CA-10** Dado un equipo que recibe trabajos de los demás con la versión anterior y luego se actualiza, entonces acaba con las mismas medidas y los
  mismos objetivos que los otros.
- **CA-11** Dados 100 trabajos con esperas conocidas, entonces la mitad, el 95 %, la peor y el reparto por causas son los calculados a mano; y dado
  un trabajo que corrió en otro equipo y no valió, sus núcleos cuentan allí. Si un equipo estuvo apagado un día, se compara; si no han llegado sus datos, no, y se dice.
- **CA-12** Dados 90 trabajos sin espera y 10 cancelados a los 20 minutos en la cola, o 10 que siguen en ella, entonces el primer objetivo no se
  cumple, y se dice la causa y qué trabajo la provocó, igual en todos los equipos; tampoco si son 10 que agotan `--max-wait 30`. Con 49 trabajos, «Aún no hay bastantes trabajos».
- **CA-13** Dados 50 trabajos lanzados de golpe con núcleos libres, que solo esperan la pausa, entonces el segundo objetivo se cumple; con 30 minutos de espera con
  sitio de 60, no; ni con 2.000 trabajos de los que 40 esperan 20 minutos con otro equipo libre. Dados
  100 que salen y 6 que acaban aquí porque allí falta el entorno, el tercero no se cumple; si los 6 son cortes de red, sí.
- **CA-14** Dado un planificador con una espera un 6 % peor que la guardada, entonces falla la prueba de R-14; con un 4 %, pasa; y
  con un 6 % mejor, falla hasta que se guarda.
- **CA-15** Dado el historial que va en el repositorio, entonces una prueba comprueba que solo tiene los campos de R-15, todos
  números, sí o no, o de una lista cerrada.
- **CA-16** Dados 50 trabajos a la vez de 5 proyectos con los ajustes por defecto, entonces se cumple R-16.
- **CA-17** Dado un pull request con una prueba rota, entonces la comprobación sale en rojo; y el informe de cobertura de
  `internal/daemon` ya cuenta lo de las e2e.
- **CA-18** Dados los mismos 6 trabajos con la versión anterior y con esta, entonces la diferencia es de menos del 2 % de un núcleo, sumando `trund`,
  los `trun` y los que ejecutan.

## Diseño

- `internal/plan`: `sitio` y `decidir` ya saben por qué un trabajo no entra; devuelven además una causa de la lista de R-4, no solo
  el texto. El planificador suma los segundos con la hora que recibe: sigue sin reloj propio. La respuesta de otro equipo (`daSitio`) lleva la
  causa, y cuánto retuvo la petición.
- `internal/daemon`: `admitir` guarda antes de contestar; al pararse se espera a lo que esté a medias; y quien vuelve a pedir turno manda el
  número que tenía.
- `internal/historial`: columnas nuevas para las causas, la espera con sitio por motivo, la CPU (y la de lo que no valió), la memoria, el motivo de
  `--local`, que pasa por el censor, y por qué acabó en otro equipo: `worse_there`, `not_loaded`, `missing`, `copy`, `cut`, `matched`, `same` o
  `unknown`. Quedan vacías en lo anterior. Dos tablas nuevas: `measures`, por equipo y número, con lo que se mide de
  cada trabajo de los demás, empezara o no; y `usage`, lo que cada equipo suma por día: segundos encendido, núcleos de su presupuesto y núcleos reservados por
  tiempo. A `resumenes` no se le añade nada, porque cada fila se reescribe entera. Las dos se borran cuando se borran los resúmenes (0004, R-23).
- Todo eso va a los demás equipos en un mensaje nuevo, con su propio turno, que guarda 30 días. `resumenes` queda como hoy, y así vale para la versión
  anterior; al actualizarse, un equipo pide las medidas desde el principio. Lo que sigue en la cola de cada equipo llega con su estado: su
  espera, sus causas y su espera con sitio.
- `Estadisticas` calcula el resumen, que usan la consola y el panel por `GET /api/stats`, solo con claves nuevas.
- `internal/proceso`: la CPU del sistema al terminar, y el árbol (`internal/proc`) cada 5 s. Vale igual aquí y en otro equipo, que lo manda con el
  final. `systemd-run --scope`, `taskpolicy` y `nice` conservan el proceso, así que no estorban.
- `internal/simula`, solo para pruebas: el simulador con el planificador real y el historial de R-15, que saca una orden de desarrollo.
- `.github/workflows/`: una comprobación con lo de R-17.

## Plan de pruebas

| CA | Prueba |
|---|---|
| CA-1 | `internal/historial/historial_test.go` y `e2e/panel_test.go` |
| CA-2 | `e2e/panel_test.go`, con la parada en ese punto exacto; y manual, 50 veces |
| CA-3 | `e2e/e2e_test.go` |
| CA-4 | `internal/plan/plan_test.go` y `e2e/e2e_test.go` |
| CA-5 | `e2e/remoto_test.go` |
| CA-6 | `e2e/remoto_test.go` |
| CA-7 | `internal/plan/plan_test.go` |
| CA-8 | `e2e/remoto_test.go` y manual: en el Ubuntu, con `scripts/probar-en.sh` |
| CA-9 | `internal/historial/historial_test.go`, con una base de datos de la versión anterior; y manual: volver a ella |
| CA-10 | `internal/historial/historial_test.go`, con los mensajes de la versión anterior |
| CA-11 | `internal/historial/historial_test.go` |
| CA-12 | `internal/historial/historial_test.go` y `e2e/navegador_test.go` |
| CA-13 | `internal/plan/plan_test.go` e `internal/historial/historial_test.go` |
| CA-14 | `internal/simula`, prueba nueva |
| CA-15 | `internal/simula`, prueba nueva |
| CA-16 | `e2e/e2e_test.go` |
| CA-17 | manual: un pull request de prueba con un fallo a propósito |
| CA-18 | manual: CPU de todos los procesos de trun durante 10 minutos con cada versión |

## Impacto

- **Historial:** columnas y dos tablas nuevas, y ningún cambio en lo guardado.
- **Rendimiento:** guardar al admitir añade una escritura por trabajo; el sobrecoste sigue por debajo de 150 ms (RNF-02).
- **Pruebas:** la de R-16 añade más de un minuto a `make probar`, que hoy tarda uno: corre en su propio grupo, a la vez que las demás.
- **Panel:** el bloque de R-11 necesita su lámina, y tu visto bueno, antes de programarlo.
- **GitHub:** las pruebas corren en sus máquinas cuando subas la rama. Nada se sube sin que lo pidas.
- **Documentación:** `docs/SPEC.md` 1.5 (RF-74, RF-100, RNF-25, 6.5), `AGENTS.md` («Probar») y `docs/casos.md`.

## Preguntas abiertas

Ninguna.

## Decisiones

- **D-1** (al escribirla) ¿Por qué medir antes de cambiar el reparto? → Para poder decir cuánto mejora cada cambio, con las mismas cifras antes y después.
  - Por qué: hoy trun no guarda por qué se espera, y sin eso no se sabe si un cambio ayudó.
  - Otras opciones: B) empezar por la 0006, que es la que más quita, y medir después.
- **D-2** (al escribirla) ¿Qué objetivos? → 60 s de espera para el 95 %, menos del 10 % de espera con sitio y menos del 5 % de repeticiones por culpa del equipo (R-12).
  - Por qué: hoy son unos 610 s, cerca del 80 % y más del 20 %. Son exigentes, y la simulación no asegura los dos primeros: se revisan tras una semana midiendo.
  - Otras opciones: B) no poner cifras hasta tener esa semana.
- **D-3** (al escribirla) ¿Un objetivo sin cumplir avisa o bloquea? → No, solo se ve (R-13).
  - Por qué: un aviso que sale cada día se deja de leer, y un agente no puede hacer nada con él.
  - Otras opciones: B) un aviso en el panel cuando lleve 7 días sin cumplirse.
- **D-4** (al escribirla, delicada) ¿Va en el repositorio un historial real? → Sí, sin nada que identifique (R-15).
  - Por qué: uno inventado no tiene los atascos de verdad, que es lo que hay que vigilar.
  - Otras opciones: B) uno inventado; C) uno real solo en tu equipo, que no serviría en las pruebas de cada pull request.
- **D-5** (al escribirla) ¿Dónde corren las pruebas de cada pull request? → En GitHub, solo con Linux; en el Mac, `make probar` como hasta ahora (R-17).
  - Por qué: los minutos de macOS en GitHub cuestan más que los de Linux.
  - Otras opciones: B) también macOS; C) en tus equipos, con trun.
- **D-6** (idea) ¿Quitar la pausa de 1,5 s entre trabajos? → Fuera. Se mide su coste (causa `pause`) y se decide con ese dato.
  - Por qué: en la simulación cuesta entre 12 y 18 minutos en cuatro días. Solo pesa con muchos trabajos cortos a la vez.
  - Otras opciones: B) que dependa de cuánto pide el trabajo.
- **D-7** (ronda 1) ¿Cuentan en los objetivos los que se fueron sin empezar? → Sí, con lo que esperaron (R-9).
  - Por qué: si no, cancelar por aburrimiento mejoraría la cifra.
  - Otras opciones: B) solo los que empezaron, y decir aparte cuántos se fueron.
- **D-8** (ronda 1) ¿Es un fallo un trabajo que se pierde porque `trund` murió? → No: queda como cancelado, con ese motivo (R-3).
  - Por qué: el comando no falló, y hoy ya se cierra así.
  - Otras opciones: B) `cortado`, que cuenta como fallo.
- **D-9** (ronda 1) ¿Cambia `trun stats --json`? → No: solo gana claves; el resumen va con `--summary` (R-10).
  - Por qué: puede haber algo tuyo que ya lo lea.
  - Otras opciones: B) una forma nueva para todo.
- **D-10** (ronda 2) Si el trabajo podía ir a varios equipos, ¿qué causa se apunta? → Una en cada momento, la del primero de tu lista (R-4).
  - Por qué: con las del equipo donde acabó corriendo, 10 s esperando a uno que no contesta no saldrían en ningún sitio.
  - Otras opciones: B) guardar las de todos los equipos, que son más datos para la misma respuesta.
- **D-11** (ronda 2) ¿Suspende el segundo objetivo si casi no se espera? → No: hacen falta más de 10 minutos en 7 días (R-12).
  - Por qué: en una semana tranquila, 90 s de espera pueden ser el 100 % y no importan a nadie.
  - Otras opciones: B) mirar solo el porcentaje.

- **D-12** (al programar) Which machine gives the cause when the first of the list takes no jobs? → The first one that does; `machine` is only for when none does.
  - Por qué: it is the text `trun status` already shows, and a machine that is off for a day would hide every other cause.
  - Otras opciones: B) the first of the list even if it is off.
- **D-13** (al programar) What if a machine has room and only the pause between jobs is missing? → `pause`, even if the first of the list is full.
  - Por qué: nothing else holds the job back, and that time must not count as waiting with room (R-5).
  - Otras opciones: B) the cause of the first machine of the list.
- **D-14** (al programar) What language do the new names use? → English: causes, columns, tables and `--json` keys (RNF-18).
  - Por qué: Joaquín, on seeing the code: «TODO TIENE Q SER EN INGLES». What already existed is translated apart, and old names are still read.
  - Otras opciones: B) Spanish, like the code that was already here.

## Solución

_Pendiente: se escribe al desarrollar._

## Resultado

_Pendiente: se escribe al cerrar._

## Registro del ciclo

| Fecha | Fase | Resultado |
|---|---|---|
| 2026-12-28 | análisis | Con el historial real y un simulador: la espera iguala a la ejecución, y trun no guarda por qué. Un fallo real al reiniciar pierde el final de un trabajo |
| 2026-12-28 | especificación | 14 reglas y 14 criterios |
| 2026-12-28 | ronda 1 | 2 graves y 8 importantes, todos aceptados: los que se iban de la cola no contaban en los objetivos; cerrar como cortado lo que pierde `trund` creaba fallos falsos; la espera incluía lo que corrió en otro equipo; y volver a la versión anterior daba cifras imposibles. Quedan 17 reglas y 16 criterios |
| 2026-12-28 | ronda 2 | 2 graves, 7 importantes y 1 menor, todos aceptados: el uso de cada equipo pedía datos que no se guardaban, los objetivos podían suspender sin espera o aprobar con la cola atascada, y un equipo sin actualizar perdía las medidas para siempre. Quedan 17 reglas y 18 criterios |
| 2026-12-28 | ronda 3 | La segunda trajo graves. 1 grave, 5 importantes y 1 menor, todos aceptados: la espera por la pausa salía casi toda como «turno» y hacía suspender el segundo objetivo; los datos de otros equipos podían borrarse al reescribir su resumen; y la prueba fija dejaba perder lo ganado. No se quita la memoria por trabajo, como proponía: es el dato que falta para repartir por memoria en el Mac. Quedan 17 reglas y 18 criterios. Lo corregido en esta ronda no lo ha leído otro revisor |
| 2026-12-28 | aprobación | Joaquín, tras ver el informe: «dale mejora todo». Rama nueva y sin subir nada a GitHub. El bloque del panel (R-11) espera a su lámina |
