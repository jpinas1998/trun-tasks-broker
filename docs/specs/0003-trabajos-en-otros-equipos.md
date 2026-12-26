# 0003 · Ejecutar los trabajos en cualquiera de tus equipos, en el orden que elijas

**Estado:** en desarrollo
**Pedido por:** Joaquín, en la conversación · **Fecha:** 2026-12-25 · **Rama:** `feat/remote-jobs`

Es una de tres que van juntas: [0002](0002-vincular-equipos.md) (vincular), esta y [0004](0004-panel.md) (el panel).

## Análisis

Lo pedido, con sus palabras: «implementar una aplicación que me distribuyera la carga de trabajo entre la Mac y la PC de
Ubuntu»; y, al ver el primer diseño, «[…] darle prioridad a y eliges los
dispositivos que están conectados […] pero que se comuniquen y se ejecuten los test y ya […]».

**Lo que había.** `internal/plan` ya decidía sobre varias máquinas, pero el servicio solo le daba la propia, sin copia del
código ni ejecución en otro equipo; `docs/SPEC.md` las describía por SSH.

**Lo que puede dar un resultado falso**, que es lo peor que puede pasar con un agente delante:

- Un test que falla allí solo porque falta la base de datos, un `.env` o una herramienta. El agente «arreglaría» un fallo
  que no existe. Lo cubren R-13, R-20 y R-21.
- Un verde que no lo es: tests que allí se saltan porque falta una variable, o un build hecho sin su `.env`. Lo cubren R-9 y
  R-27.
- Un trabajo que termina bien allí y no deja aquí sus ficheros. Lo cubren R-9 y R-18.
- Una orden que mira el historial de git o reescribe ficheros del proyecto. Lo cubre R-8.

**Comprobado el 2026-12-25:** Claude Code lanza los comandos con la entrada estándar vacía (`/dev/null`), así que quedarse
aquí cuando un comando lee datos de una tubería (R-8) no afecta a los agentes.

## Alcance

**Entra:** elegir equipo, el orden y el interruptor «Usar»; la copia del código y sus dependencias; ejecutar allí con la misma
salida; traer los ficheros de los builds; y qué pasa cuando algo se corta o falta.

**No entra:** partir una batería entre equipos (RF-83 a RF-85), Docker (RF-34) y mover un trabajo en marcha.

## Reglas

A qué equipo va:

- **R-1** Todos los equipos son iguales. La persona elige entre «En mi orden» y «Al más libre»; por defecto, en su orden. El
  orden, el modo y el interruptor «Usar» valen para todos, se cambien desde donde se cambien (panel, menú, `trun order` o
  `trun drain`); si se cambió en dos sin conexión entre ellos, decide la 0002 (D-12), y uno apagado lo recibe al volver. Un equipo nuevo entra el último.
- **R-2** «En mi orden»: el primero de la lista que puede dar todos los núcleos pedidos; si ninguno puede, el primero
  con alguno libre. «Al más libre»: el que más núcleos libres tiene; en un empate, el orden. La pausa entre dos
  trabajos de un mismo equipo (RF-16) no cambia el orden: si al primero solo le falta eso, se le espera.
- **R-3** Un equipo puede hacer un trabajo si tiene el sistema y las herramientas que hacen falta y no lleva la marca
  de R-20 o R-21 para ese proyecto. Y ahora mismo lo admite si está conectado, con «Usar» encendido, con la misma
  versión de trun, con disco (R-15), por debajo de su límite de CPU (o parado del todo: RF-17) y sin otro trabajo del
  mismo proyecto (RF-18). Las herramientas salen de `requiere`, del runner y del lockfile; `xcodebuild` y `flutter
  build ios`, `ipa` o `macos` exigen un Mac.
- **R-28** Dos carpetas, en el mismo equipo o en dos, son el mismo proyecto si coincide su `[proyecto] nombre`; si no
  lo tienen, el dueño y el repositorio de su `origin`, se escriba como se escriba; sin `origin`, el nombre de la
  carpeta principal del repositorio, que comparten sus worktrees; y sin git, el de la carpeta. De eso dependen el «uno
  por proyecto», las marcas y el color.
- **R-4** Un trabajo que suele durar menos de 20 s se queda en el equipo donde se lanza, si tiene sitio. Suele durar:
  la mediana de las últimas 5 veces de ese comando en ese proyecto, en cualquier equipo, sin contar espera ni copia;
  sin historial, se reparte.
- **R-5** Con «Usar» apagado, un equipo no recibe trabajos, ni los suyos, pero puede mandarlos. Si ningún otro puede, los suyos
  corren en él y se avisa: trun nunca impide trabajar.
- **R-6** Cada equipo decide sobre sí mismo: el que lanza pide sitio y el otro lo da o no, con sus propios límites. Si dos piden
  a la vez, el segundo pasa al siguiente equipo.
- **R-7** Si ninguno lo admite ahora, el trabajo espera en cola y se dice por qué, con el nombre del equipo o del
  trabajo que lo ocupa. No retiene a los de detrás que caben en equipos que a él no le sirven. Si los únicos que
  pueden hacerlo no reciben trabajos (sin conexión, «Usar» apagado, otra versión o poco disco), los espera 10 minutos
  como mucho («Espera a Mac mini»; `[admision] espera_equipo_s`, y `--max-wait` manda) y termina con 75 y
  `PEER_UNREACHABLE`. Si no puede ninguno del grupo por `requiere`, `NO_CAPABLE_MACHINE`. Si solo falta una
  herramienta que nadie tiene, falla ya, como sin trun; si los equipos no la anuncian, antes se prueba en otro. Una marca tampoco deja un trabajo sin
  equipo: si todos los que tienen el sistema y las herramientas están marcados, va al primero de ellos, y si allí
  vuelve a faltar algo termina con la salida y el código de lo que falló. `--local` y `--host` mandan sobre el orden,
  «Usar» y las marcas. Con `--host`, o si este equipo no puede hacerlo, un script sin salidas conocidas también va, y dice qué
  ficheros dejó, ignorados o no; lo que R-8 no deja salir devuelve 2 y dice por qué.

Qué se queda donde se lanza:

- **R-8** Se quedan: lo interactivo y los modos watch; un comando que recibe datos por la entrada estándar (D-20); el que
  nombra rutas de fuera del proyecto, también con rodeos o por un enlace; el que reescribe ficheros del proyecto (`-u`,
  `--update`, `--update-snapshots`, `--snapshot-update`, `--update-goldens`, `--fix`, `--write`); el que mira el historial
  de git (`-o`, `--onlyChanged`, `--only-changed`, `--changed`, `--changedSince`, `--lastCommit`, `--affected`); un proyecto con submódulos o con otro repositorio dentro (sus propios worktrees no
  cuentan, y no se copian); la carpeta personal; sin git, una de más de 500 MB; y el que lleva, en el comando o en el terminal,
  una variable de `se_quedan` (`[copia]` de `config.toml`). Vale también si la opción está
  dentro de un script de npm, pnpm o yarn. `trun --dry-run` dice el motivo.
- **R-9** Un build o un script solo va a otro equipo si trun sabe qué ficheros deja: los que declara el proyecto en
  `salidas` (vacío: ninguno) o los conocidos (`next build`: `.next`; `vite build`: `dist`; `tsc --noEmit`: ninguno).
  Se queda si no lo sabe, si git sigue esas salidas, o si aquí hay un `.env*` que git ignora, aunque esté dentro de una carpeta ignorada, y el proyecto no
  ha declarado (R-13): sin él, el build terminaría bien con los valores vacíos. El resumen dice por qué se quedó y cómo
  declararlo.

La copia del código:

- **R-10** Se copia el proyecto tal como está en el disco al empezar el trabajo, no al pedirlo: lo guardado sin
  commitear y los ficheros nuevos, también los que git no sigue todavía. Llega byte a byte: sin filtros, sin cambiar
  finales de línea y con los nombres del disco. No se toca nada del repositorio ni se
  ejecutan sus ganchos. Nunca pasa por GitHub ni por ningún remoto.
- **R-11** Solo viaja lo que ha cambiado desde la última vez, y sin el historial de commits: allí la copia es un git desechable
  sin ningún commit (ADR 0002), así que `git ls-files` contesta y lo que mira el historial falla. Si leer y copiar pasa
  de 2 s, se ve el progreso.
- **R-12** Cada carpeta de cada equipo tiene su propia copia en el destino: dos worktrees, o el mismo proyecto lanzado
  desde dos equipos, no se mezclan. Mientras un trabajo usa una copia nadie la cambia: otro de la misma carpeta espera
  o va a otro equipo, aunque el proyecto admita varios a la vez. Allí se conservan las dependencias y las cachés (`.next/cache`), y se
  quita lo que dejó el trabajo anterior. Sin git viajan también `vendor`, `Pods`, `.yarn` y `target` (este no, con Cargo o Maven).
- **R-13** Lo que git ignora no se copia y las variables de tu terminal no viajan, salvo las escritas en el comando y
  una lista fija sin secretos: `LANG`, `LC_ALL`, `TZ`, `CI`, `TERM`, `COLUMNS`, `NO_COLOR`, `FORCE_COLOR` y la marca
  del agente. El proyecto puede pedir las que necesite en `.trun.toml`: `[copia] incluir = [".env.test"]` y `variables
  = ["DATABASE_URL"]`; y tú, en `config.toml`, `variables` para todos los proyectos. Si un trabajo falla allí y aquí hay un `.env` sin declarar, el resumen lo dice.
- **R-14** Si cambia el lockfile, allí se instalan antes las dependencias, con el gestor del proyecto o la orden de `.trun.toml`.
  npm, en la versión exacta que fije `package.json`; el entorno de Python, con el nombre que use el comando (`venv` o `.venv`).
- **R-15** Las copias sin uso en 30 días, o de una carpeta que ya no existe (no basta con no poder leerla), se borran solas;
  `trun prune` lo hace al momento (una persona). Un equipo con menos de 5 GB libres no recibe trabajos de
  otros.

Ejecutar allí:

- **R-16** La salida llega con salida y error separados, en directo (salvo lo que dice R-20), y el código es el del
  comando. En un terminal se ven los colores. Ctrl-C, `--timeout` y cancelar terminan allí el árbol entero. Las rutas
  de la copia salen como las de aquí, y las del proyecto que vayan en el comando se traducen allí.
- **R-17** El trabajo corre con los mismos límites que uno propio de ese equipo, con el entorno del terminal de ese
  equipo (se lee al arrancar y cada hora, 5 s como mucho; si falla, vale el anterior), con los permisos por defecto de
  quien lanza y con las herramientas del proyecto delante (`.venv/bin`, `node_modules/.bin`).
- **R-18** Al terminar, pase o falle, vuelven los ficheros de `salidas` y los que el propio comando nombra
  (`--junitxml`, `--outputFile`, los informes de cobertura), estos con las rutas de aquí. Una carpeta
  de salida conocida sustituye entera a la de aquí, sin restos; de las declaradas y los informes vuelve solo lo que allí se creó o
  cambió, sin borrar nada (D-13), y sin pisar lo que haya cambiado aquí mientras tanto. De `.next` se quedan `cache`, `dev` y
  `lock`. No se sobrescribe nada que git siga, ni una carpeta con su propio repositorio, y nada se pone hasta saber que ese
  resultado es el que vale. Si el trabajo creó o
  cambió allí otros ficheros del proyecto, como un snapshot nuevo, el resumen los nombra con el aviso `FILES_LEFT` y
  dice que con `--local` se quedarían aquí. Si lo que vuelve lleva programas de otro sistema, también se dice
  (`FOREIGN_BINARIES`).
- **R-30** Si un build con salidas conocidas, no declaradas, termina bien pero falta alguna o dejó ficheros en otro
  sitio, ignorados o no (sin contar dependencias, cachés, `*.tsbuildinfo` ni `next-env.d.ts`), se repite aquí. Desde
  entonces se queda aquí hasta que el proyecto declare `salidas`, y el resumen dice qué línea poner.
- **R-19** El resumen dice en qué equipo corrió, por qué red, y si se relanzó o se repitió. El historial lo guarda.

Para que el resultado sea de fiar:

- **R-20** La primera vez que un test o un build falla en un equipo donde ese comando nunca ha pasado, trun lo repite
  donde se lanzó, y vale siempre lo de aquí. Cuenta como que ha pasado solo si pasó ese mismo comando. Si aquí
  fallan los mismos tests (o, sin analizador, salen el mismo código y la misma salida), el equipo se da por bueno para ese
  comando; si no se sabe si es por lo mismo, no se apunta nada. Si aquí pasa, fallan menos o fallan otros, ese equipo deja de recibir ese runner de ese proyecto, con el
  motivo a la vista, hasta que cambien `.trun.toml` o el lockfile, pasen 24 horas o se pulse «Volver a probar»;
  entonces cuenta otra vez como la primera. Si el código cambió entre las dos ejecuciones, vale lo de aquí y no se
  marca nada. Una marca no cuenta para el equipo que lanza. Si es Playwright, o allí
  no cargó ningún test o el runner acabó sin dar su resumen, es solo para ese comando.
- **R-31** Mientras no se sepa cuál vale, un agente recibe la salida al terminar, solo la que vale, y un aviso de que
  es la primera vez; en un terminal, o si el equipo ya estaba estrenado, se ve en directo y, si se repite, se dice
  antes de la segunda que es la que vale. Si lo cortan a mitad de la repetición, suelta la salida que tenía guardada y
  dice que no se llegó a comprobar.
- **R-27** Un verde también se comprueba aquí, aunque el equipo ya esté estrenado, si allí no corrió ningún test, si
  se omitieron más que la última vez que se comprobó, o si se omitió alguno y nunca se ha comprobado. Si aquí se
  omiten menos o falla alguno, vale lo de aquí y el equipo queda marcado como en R-20. Si se omiten los mismos o más,
  el número queda guardado como bueno: es una repetición por comando, no una cada vez. Sin analizador, el resumen dice
  que no se sabe cuántos corrieron.
- **R-29** No se repite aquí lo cancelado, lo que agotó su tiempo, lo lanzado con `--host`, lo que tiene `prohibir`,
  ni lo que este equipo no puede hacer por sistema o herramientas: entonces vale lo de allí, el resumen dice «Primera
  vez en Mac mini, sin comprobar» y el equipo sigue sin estrenar. Si este equipo solo está ocupado, espera su turno, y
  si se agota `--max-wait` esperando, vale lo de allí, sin comprobar; con «Usar» apagado, se comprueba igual y se
  avisa. `--timeout` cuenta para cada ejecución. Todo fallo en otro equipo termina diciendo cómo comprobarlo aquí:
  `trun --local …`.
- **R-21** Si allí falta una herramienta o no se instalan las dependencias, el trabajo pasa al siguiente equipo y ese queda
  marcado para el proyecto, con el motivo, hasta que cambie el lockfile, aparezca la herramienta, pasen 24 horas (si es
  una que los equipos no anuncian, o la instalación) o se pulse «Volver a probar».
- **R-22** Si falla la copia, se intenta otra vez mandándola entera y, si no, pasa al siguiente equipo.

Si se corta a mitad:

- **R-23** Un equipo que pierde la conexión con quien lanzó el trabajo lo termina en menos de 20 s y libera sus núcleos.
- **R-24** Los tests y los builds se relanzan una vez en el siguiente equipo con sitio, avisando; si se corta otra vez, corren
  donde se lanzaron. Si no pueden (`--host`, `prohibir`), 76, como en R-25.
- **R-25** Un script no se repite nunca solo, ni por R-20 ni por R-24, porque podría hacer dos veces lo mismo: termina con
  `LINK_LOST` y código 76, y se dice que no se sabe si acabó. Con `repetir = true` en su perfil, se trata como un test. Si se
  corta antes de haber empezado, sí va a otro equipo; y un 127 suyo no se toma por una herramienta que falta.
- **R-26** `vuelta_a_local` sigue mandando por perfil o proyecto. `permitir`: lo normal. `prohibir`: nunca corre donde
  se lanzó, tampoco por orden; pasada la espera de R-7, o si R-8 no lo deja salir, 75 y `FALLBACK_FORBIDDEN`. `avisar`: marca como «no
  equivalente» solo lo que volvió aquí porque ningún otro pudo.

## Criterios de aceptación

- **CA-1** Dado mi orden NucBox, PC, Mac y la pausa entre trabajos por defecto, cuando lanzo a la vez tres tests de
  proyectos distintos que caben en NucBox, entonces van los tres a NucBox; si solo cabe uno, van a los tres en ese
  orden; y al cambiarlo desde otro equipo, el siguiente trabajo ya lo respeta.
- **CA-2** Dado «Al más libre», entonces cada trabajo va al que más núcleos libres tiene.
- **CA-3** Dado un cambio sin commitear y un fichero nuevo, cuando un test que depende de ellos corre en otro equipo, entonces los
  ve; y aquí `git status`, `git stash list`, `git log` y la carpeta `.git` quedan idénticos.
- **CA-4** Dado un trabajo en cola, cuando edito un fichero antes de que empiece, entonces corre con la edición.
- **CA-5** Dada una prueba que escribe en las dos salidas y termina con 3, entonces aquí se ve lo mismo que sin trun,
  byte a byte y por separado, y el código es 3; también con `FORCE_COLOR`, `TZ` y `LANG` puestos.
- **CA-6** Dado un fallo en otro equipo, entonces las rutas del error y del resumen son las de aquí, y en la salida no
  aparece ninguna ruta de la copia.
- **CA-7** Dado un lockfile cambiado, entonces se instala antes; y sin cambios, la fase dura 0 s.
- **CA-8** Dados dos clones del mismo proyecto en rutas distintas, lanzados desde dos equipos, y dos worktrees,
  entonces hay una copia por carpeta, ninguna ve los cambios de otra y, con «uno por proyecto», no corren a la vez en
  el mismo equipo. Con dos a la vez, dos trabajos de la misma carpeta no comparten copia.
- **CA-9** Dado un proyecto con tests de integración que necesitan una base de datos que solo está aquí, cuando los
  unitarios pasan en otro equipo y después fallan allí los de integración, entonces el resultado es el de aquí, el
  código es 0, un agente ve la salida de una sola ejecución y ese equipo queda marcado. Con un test roto de verdad que
  falla igual en los dos, es rojo y el equipo queda por bueno. Con 200 fallos allí y 1 aquí, se ve el de aquí y queda
  marcado.
- **CA-10** Dado un equipo sin `flutter`, cuando lanzo `trun flutter test`, entonces va al siguiente que lo tiene. Si
  lo que falta se descubre al ejecutar, o fallan las dependencias, también, y queda marcado con el motivo hasta
  «Volver a probar».
- **CA-11** Dado un trabajo a mitad en otro equipo, cuando se corta su red, entonces en menos de 20 s se relanza en otro, una vez,
  y allí no queda ningún proceso; y si se corta otra vez, termina aquí.
- **CA-12** Dado un script a mitad en otro equipo, cuando se corta, entonces no se repite y devuelve 76.
- **CA-13** Dado `next build` en otro equipo, entonces `.next` queda aquí, hecho allí y sin repetirse, también si git
  ignora `next-env.d.ts`; igual con `tsc --noEmit` e `incremental`; y un build sin salidas conocidas se queda aquí y
  dice cómo declararlas.
- **CA-14** Dado Ctrl-C, `--timeout` o cancelar desde otro equipo, entonces en menos de 12 s no queda allí ningún proceso.
- **CA-15** Dado un `.env` ignorado por git, entonces no está en la copia; y declarado en `incluir`, sí. Ninguna
  variable de mi terminal llega allí si no está en el comando, declarada o en la lista de R-13.
- **CA-16** Dado cada caso de R-8, entonces corre aquí y `--dry-run` dice el motivo.
- **CA-17** Dado un equipo con «Usar» apagado, entonces no recibe nada y puede mandar; y si es el único, corre en él con un aviso.
- **CA-18** Dados todos los demás apagados, cuando lanzo un test, entonces corre aquí sin más espera que la de su cola.
- **CA-19** Dados 20 ficheros cambiados, por la wifi, entonces la copia tarda menos de 3 s.
- **CA-20** Dados dos equipos que piden a la vez los últimos núcleos de un tercero, entonces entra uno, y el otro va al siguiente
  o espera.
- **CA-21** Dado un trabajo que suele durar 5 s, entonces corre donde se lanza; uno de 60 s sigue el orden.
- **CA-22** Dada una tarea con `requiere = ["macos"]` y el único Mac apagado, entonces espera, dice a quién y, pasado
  el máximo, termina con 75 y `PEER_UNREACHABLE`; mientras tanto, los demás trabajos avanzan. Si no hay ningún Mac en
  el grupo, `NO_CAPABLE_MACHINE`.
- **CA-23** Dado un repositorio con un fichero de Git LFS, uno con finales de línea CRLF, uno con `skip-worktree`
  editado, uno renombrado solo en mayúsculas entre dos copias y uno que git sigue aunque lo ignore, entonces todos
  llegan como están en el disco, y el renombrado, solo con el nombre nuevo.
- **CA-24** Dado un build con un `.env.local` ignorado y sin declarar, entonces se queda aquí y dice cómo declararlo.
- **CA-25** Dados unos tests que allí se saltan todos porque falta una variable, entonces se comprueban aquí y vale lo
  de aquí.
- **CA-26** Dado `trun pytest --junitxml=r.xml` en otro equipo, entonces `r.xml` es el de esa ejecución, pase o falle;
  y un snapshot nuevo sale nombrado con `FILES_LEFT`. Un fichero que git sigue no se sobrescribe.
- **CA-27** Dado un trabajo lanzado con `--host`, con `prohibir` o que aquí no podría correr, cuando falla allí por
  primera vez, entonces no se repite y el resumen dice «sin comprobar».
- **CA-28** Dado `prohibir`, entonces no corre donde se lanzó ni aunque sea el primero de la lista; y dado `avisar`,
  solo se marca lo que volvió aquí porque ningún otro pudo.
- **CA-29** Dada una copia que falla a mitad, entonces la segunda va entera, y si también falla, el trabajo va a otro
  equipo.
- **CA-30** Dada una copia sin uso en 30 días o de una carpeta borrada, entonces desaparece sola; y un equipo con
  menos de 5 GB libres no recibe trabajos de otros.
- **CA-31** Dado un test que crea un fichero y mira sus permisos, entonces ve los mismos que aquí.
- **CA-32** Dado un `tsc --noEmit` que falla en otro equipo porque allí falta un tipo generado que git ignora,
  entonces vale lo de aquí y el código es 0.
- **CA-33** Dados unos tests que allí omiten 33 y aquí también, entonces se repiten aquí una vez; la siguiente, con
  33, no; y con 40, sí, aunque ese equipo ya estuviera estrenado. Si aquí no se omite ninguno, vale lo de aquí, el
  equipo queda marcado y el siguiente no va a él.
- **CA-34** Dado este equipo con «Usar» apagado o con la CPU ocupada, cuando un test falla por primera vez en otro,
  entonces se comprueba aquí igual.
- **CA-35** Dado que el único Mac del grupo tiene «Usar» apagado, cuando lanzo desde otro equipo algo que exige un
  Mac, entonces termina con 75 pasado el máximo y dice qué encender.
- **CA-36** Dado un build que además de su salida conocida deja otra carpeta ignorada, entonces se repite aquí, las
  dos son de esa ejecución y sin restos, y el resumen dice qué declarar.
- **CA-37** Dado un fichero corregido entre la ejecución de allí y la de aquí, entonces no se marca el equipo; y una
  marca desaparece al cambiar `.trun.toml`.
- **CA-38** Dado el servicio registrado de verdad y un proyecto en Documentos, cuando lanzo un test que va a otro
  equipo, entonces la copia sale sin que macOS pida nada.
- **CA-39** Dados dos clones cuyo `origin` se escribe distinto (`https`, `git@` o un alias de SSH), entonces son el
  mismo proyecto; y un worktree dentro del proyecto no impide que salga.
- **CA-40** Dado que el único equipo con Flutter falla en `flutter pub get`, cuando lanzo `trun flutter test` desde
  otro sin Flutter, entonces termina con la salida y el código de esa instalación, la primera vez y las siguientes,
  sin quedarse esperando.

## Diseño

- `internal/plan`: el orden, el modo, «Usar», las marcas por proyecto y la duración habitual entran como datos; sigue sin E/S
  ni reloj. `elegir` deja de preferir el equipo propio; la separación hace esperar al elegido en vez de saltar a otro; y quien
  espera ya no frena a toda la cola.
- `internal/repo`: la identidad pasa de la ruta de `.git` a la de R-28.
- `internal/copia`: un almacén git propio por carpeta, fuera del repositorio
  ([ADR 0002](../adr/0002-copia-con-un-almacen-git-propio.md)), probado con todos los casos de CA-23. Lee el proyecto y escribe
  las salidas el comando `trun`, con el permiso de tu terminal, nunca `trund` (CA-38).
- `internal/remoto`: la conversación de cada trabajo, por tramas, sobre `internal/canal` (0002). Los dos lados lanzan con
  `internal/proceso`: límites, terminal y fin del árbol de procesos.
- El entorno del terminal de cada equipo lo lee `trund`, y el trabajo se lanza con él y con la máscara de permisos de quien
  lanza, no con la del servicio.
- En el destino: `~/.trun/work/<equipo>-<huella>/<proyecto>@<worktree>-<huella de la ruta>` y `~/.trun/mirrors/` igual. Las marcas de R-20 y R-21, en `~/.trun/proyectos.json` del equipo que ejecuta, que las
  anuncia con su estado.
- `internal/cliente`: guardar la salida en la primera vez (R-20) y relanzar (R-24) viven aquí, junto a la vuelta a local que ya
  hay sin daemon.
- `.trun.toml` gana `[copia]`, `salidas` y `repetir`. Orden nueva: `trun order [equipo…] [--free]`.

## Plan de pruebas

Los `e2e` arrancan varios `trund` en este mismo equipo, cada uno con su `TRUN_HOME`, su puerto, su nombre y su propio PATH, y
lanzan desde carpetas distintas: si no, algunos criterios pasarían por casualidad. «Los dos `e2e`» son
`e2e/remoto_test.go` y `e2e/casos_test.go`.

| CA | Prueba |
|---|---|
| CA-1 | `internal/plan/plan_test.go` y los dos `e2e` |
| CA-2 | `internal/plan/plan_test.go` |
| CA-3 | `internal/copia/copia_test.go` y `e2e/remoto_test.go` |
| CA-4 | `e2e/remoto_test.go` |
| CA-5 | `e2e/remoto_test.go` |
| CA-6 | `internal/remoto/rutas_test.go` y los dos `e2e` |
| CA-7 | `internal/remoto/remoto_test.go` |
| CA-8 | `internal/copia/copia_test.go`, `internal/plan/plan_test.go` y los dos `e2e` |
| CA-9 | `e2e/remoto_test.go` y `e2e/casos_test.go` |
| CA-10 | `internal/plan/plan_test.go`, `internal/daemon/sabe_test.go` y los dos `e2e` |
| CA-11 | `e2e/remoto_test.go` y manual: apagar la wifi del Ubuntu |
| CA-12 | `e2e/remoto_test.go` |
| CA-13 | `internal/perfil/salir_test.go`, `internal/remoto/remoto_test.go` y los dos `e2e`; y manual: un proyecto de Next.js real |
| CA-14 | `internal/remoto/remoto_test.go` y los dos `e2e` |
| CA-15 | `internal/copia/copia_test.go` y `e2e/remoto_test.go` |
| CA-16 | `internal/perfil/salir_test.go`, `internal/copia/copia_test.go` (submódulos, repositorios dentro y carpetas sin git) y `e2e/casos_test.go` |
| CA-17 | `internal/plan/plan_test.go` |
| CA-18 | `e2e/remoto_test.go` |
| CA-19 | manual: con los dos equipos por la wifi |
| CA-20 | `e2e/remoto_test.go` |
| CA-21 | `internal/plan/plan_test.go`, `internal/historial/historial_test.go` y `e2e/casos_test.go` |
| CA-22 | `internal/plan/plan_test.go` y `e2e/casos_test.go` |
| CA-23 | `internal/copia/copia_test.go` |
| CA-24 | `e2e/remoto_test.go` |
| CA-25 | `e2e/remoto_test.go` |
| CA-26 | `internal/perfil/salir_test.go`, `internal/remoto/remoto_test.go` y los dos `e2e` |
| CA-27 | `internal/plan/plan_test.go` y los dos `e2e` |
| CA-28 | `internal/plan/plan_test.go` y `e2e/casos_test.go` |
| CA-29 | `internal/copia/copia_test.go`, `internal/remoto/remoto_test.go` y `e2e/casos_test.go` |
| CA-30 | `internal/daemon/limpieza_test.go`, `internal/plan/plan_test.go` y `e2e/casos_test.go` |
| CA-31 | `internal/remoto/remoto_test.go` y `e2e/remoto_test.go` |
| CA-32 | `e2e/remoto_test.go` |
| CA-33 | `e2e/remoto_test.go` |
| CA-34 | `e2e/remoto_test.go` y `e2e/casos_test.go` |
| CA-35 | `internal/plan/plan_test.go` y `e2e/casos_test.go` |
| CA-36 | `internal/remoto/remoto_test.go` y los dos `e2e` |
| CA-37 | `e2e/remoto_test.go` y `e2e/casos_test.go` |
| CA-38 | manual: en la Mac, tras `trun setup` |
| CA-39 | `internal/repo/repo_test.go` y `internal/copia/copia_test.go` |
| CA-40 | `internal/plan/plan_test.go` y `e2e/remoto_test.go` |

## Impacto

- **Tu código queda copiado** en los equipos que ejecutan, en `~/.trun/work`, y ocupa disco (R-15).
- **Los trabajos corren con tu usuario** de cada equipo, con acceso a lo que ese usuario tenga allí.
- **RNF-01** (CPU por debajo del 90 %) pasa a valer para cada equipo que recibe trabajos.
- **Rendimiento:** la primera copia de un proyecto es entera; después, solo cambios.
- **Documentación:** `docs/SPEC.md` 1.4 (3.3, 4.5, 4.6, 6.4, 7.4 y 7.5) y `AGENTS.md`.

## Preguntas abiertas

Ninguna.

## Decisiones

- **D-1** (la persona) ¿Quién va primero? → El que tú pongas; o «Al más libre» (R-1, R-2).
  - Por qué: «darle prioridad a y eliges los dispositivos que están conectados».
  - Otras opciones: B) el equipo propio primero, que era la propuesta y se descarta.
- **D-2** (la persona) ¿Corren ya los tests en los otros equipos? → Sí, en este bloque.
  - Por qué: «que se comuniquen y se ejecuten los test y ya».
  - Otras opciones: B) dejarlo para el siguiente, que era la propuesta y se descarta.
- **D-3** (al escribirla) ¿Qué se queda siempre donde se lanza? → Lo que dura segundos y lo que allí saldría mal (R-4, R-8).
  - Por qué: mandarlo tardaría más, o daría un resultado distinto.
  - Otras opciones: B) mandarlo todo y que el proyecto diga qué no.
- **D-4** (ronda 2) ¿Y si algo falla en un equipo donde nunca ha pasado? → Se repite aquí una vez, tests y builds, y vale lo de aquí; si aquí va mejor, ese equipo se salta para ese proyecto durante un día o hasta que cambie su configuración (R-20, R-29).
  - Por qué: sin eso, un agente intentaría arreglar un fallo que solo es una base de datos que falta. Cuesta repetir la primera vez que falla cada comando en cada equipo. Si algo cambia después solo aquí, no se detecta: por eso todo fallo de otro equipo dice cómo comprobarlo.
  - Otras opciones: B) repetir aquí todos los fallos, siempre: más seguro y el doble de lento; C) fiarse siempre del otro equipo.
- **D-5** (ronda 1, delicada) ¿Se copian los `.env` y demás ficheros que git ignora? → No, salvo los que el proyecto declare; y un build con un `.env` sin declarar no sale de aquí (R-9, R-13).
  - Por qué: suelen llevar contraseñas, y un build hecho sin ellos termina bien con los valores vacíos.
  - Otras opciones: B) copiarlos siempre entre tus equipos: más cómodo, con tus secretos en todos.
- **D-6** (al escribirla) ¿Y los ficheros que deja un build? → Vuelven aquí; si trun no sabe cuáles son, el build no sale de aquí (R-9, R-18).
  - Por qué: un build que termina bien y no deja nada aquí engaña.
  - Otras opciones: B) dejar todos los builds donde se lanzan.
- **D-7** (al escribirla, delicada) ¿Se repite un script que se corta a mitad? → No, salvo que su perfil lo permita (R-25).
  - Por qué: podría mandar dos veces un correo o escribir dos veces en una base de datos.
  - Otras opciones: B) repetirlo como los tests.
- **D-8** (al escribirla) ¿Con el historial de git? → Sin él: se copian los ficheros, no los commits (R-11).
  - Por qué: la primera copia es mucho más rápida; lo que mira el historial se queda aquí (R-8).
  - Otras opciones: B) copiar el repositorio entero.
- **D-9** (al escribirla) ¿Y una carpeta sin git? → Se copia igual, si no pasa de 500 MB (R-8).
  - Por qué: funciona igual en todos los sistemas y no hay que instalar nada.
  - Otras opciones: B) que esas carpetas no salgan de aquí.
- **D-11** (ronda 1) ¿Cuánto se espera a un equipo apagado que es el único que puede? → 10 minutos, y termina con un código que dice «vuelve a intentarlo» (R-7).
  - Por qué: un agente no puede quedarse parado sin fin (RNF-06).
  - Otras opciones: B) terminar al momento; C) esperar hasta que vuelva.
- **D-12** (ronda 1) ¿Cuándo son dos carpetas el mismo proyecto? → Cuando comparten nombre declarado o `origin` (R-28).
  - Por qué: así no corren a la vez dos copias del mismo proyecto que usan la misma base de datos.
  - Otras opciones: B) solo por el nombre de la carpeta.
- **D-13** (ronda 2, delicada) ¿Qué ficheros escribe trun en tu carpeta al terminar? → Las salidas conocidas, que sustituyen enteras a las que había; de las declaradas, lo que se creó o cambió allí; y los informes que pide el propio comando; nunca lo que git sigue (R-18, R-30).
  - Por qué: si no, un agente leería el informe de la vez anterior o quedaría un build mezclado. En una carpeta declarada puede haber cosas tuyas, y sustituirla entera las borraría: se cambió al revisar el código.
  - Otras opciones: B) no traer nada y solo decir qué quedó allí.
- **D-14** (al escribirla) Si la conexión se corta, ¿se espera a que vuelva? → No: a los 15 o 20 segundos se relanza en otro, y si se corta otra vez, aquí (R-23, R-24).
  - Por qué: es simple y nunca deja dos copias corriendo.
  - Otras opciones: B) seguir allí y recuperar la salida al volver, aunque sea por otra red: se puede añadir después.
- **D-15** (al escribirla) ¿Hay turno entre equipos? → No: cada equipo tiene su cola, y el que ejecuta da el sitio al primero que lo pide (R-6).
  - Por qué: un turno común exigiría que todos estén siempre conectados.
  - Otras opciones: B) turno por orden de llegada en el equipo que ejecuta.
- **D-16** (al escribirla) ¿Primero de tu lista con pocos núcleos, o segundo con todos? → El segundo con todos (R-2).
  - Por qué: el trabajo termina antes.
  - Otras opciones: B) siempre el primero con algo libre.
- **D-10** (idea) ¿Repartir una misma batería entre varios equipos a la vez? → Fuera por ahora (RF-83 a RF-85).
  - Por qué: necesita antes que esto funcione, y cada runner se parte de una forma.
  - Otras opciones: B) incluirlo en este bloque.
- **D-17** (ronda 2) ¿Y si allí pasa, pero con tests omitidos? → Se comprueba aquí una vez y se guarda cuántos se omiten; después solo se repite si se omiten más (R-27).
  - Por qué: un verde con 33 tests saltados por falta de una variable no es un verde.
  - Otras opciones: B) no repetir y solo avisar.
- **D-18** (al escribirla) ¿Sirve aquí un build hecho en otro sistema? → Vuelve, y se avisa si lleva programas de ese otro sistema (R-18).
  - Por qué: casi siempre se lanza para ver si compila, y es lo que más CPU gasta.
  - Otras opciones: B) que los builds solo vayan a equipos con el mismo sistema.
- **D-19** (al escribirla) ¿Qué se considera corto, y qué es poco disco? → Menos de 20 s y menos de 5 GB (R-4, R-15).
  - Por qué: por debajo de 20 s, copiar cuesta más de lo que ahorra.
  - Otras opciones: B) otras cifras, que se cambian en la configuración.
- **D-20** (al programar) ¿Y una tubería abierta que todavía no trae nada? → Un test o un build sale igual y allí espera otra tubería callada; si después llegan datos, se termina allí y se corre aquí (R-8). Un script se queda.
  - Por qué: hay herramientas que dejan la entrada abierta sin usarla; cerrarla allí cambiaría el resultado, y aquí se quedarían sin reparto.
  - Otras opciones: B) quedarse aquí con cualquier tubería.
- **D-21** (al programar) ¿Cuánto dura el sitio que da otro equipo? → Lo que dura la conexión que lo pidió, sin renovarlo cada 30 s ni caducar a los 90.
  - Por qué: la conexión ya se vigila cada 5 s.
  - Otras opciones: B) renovar y caducar, como decía el SPEC (RF-51).
- **D-22** (al programar) ¿Y el `.env` sin declarar con `tsc --noEmit`? → No le impide salir: no lee el `.env` ni deja ficheros (R-9).
  - Por qué: es el control más frecuente de un agente.
  - Otras opciones: B) la misma regla para todos los builds.
- **D-23** (al programar, delicada) ¿Cómo se tapan en el historial de aquí las contraseñas que un equipo tiene en su entorno? → Ese equipo manda sus valores secretos por el canal cifrado a quien lanzó el trabajo, que los guarda solo en memoria y los tapa.
  - Por qué: un test de allí puede imprimirlos (RNF-14).
  - Otras opciones: B) tapar allí la salida, que dejaría de ser igual a la del comando; C) no taparlos.
- **D-24** (al programar) ¿Se fía de un equipo entero cuando pasa la batería completa? → No: de cada comando por separado (R-20).
  - Por qué: por el comando no se sabe si es la batería entera.
  - Otras opciones: B) contarla, como decía la regla.
- **D-25** (la persona) ¿Y si el runner de tests ni arranca allí? → Se salta solo ese comando, no el runner entero (R-20).
  - Por qué: suele ser un test temporal con rutas de su equipo.
  - Otras opciones: B) el runner entero, como antes.
- **D-26** (la persona) ¿Y si allí falla una página de Playwright? → Se salta solo ese comando (R-20).
  - Por qué: cada una falla por lo suyo (letras, teclado).
  - Otras opciones: B) todo Playwright del proyecto, como antes.

## Solución

Como en «Diseño». Lo que no se ve en él:

- `internal/cliente/vueltas.go` decide qué pasa después de cada intento (repetir aquí, relanzar en otro, marcar, dejarlo);
  `fuera.go`, un intento en otro equipo; `salir.go`, si el comando puede salir. La salida que aún no se sabe si vale se
  guarda en memoria, hasta 32 MB; a partir de ahí se suelta y se dice.
- Lo que cada equipo sabe de cada proyecto (qué ha pasado allí, omitidos, marcas y motivo) vive en
  `internal/daemon/sabe.go` y viaja con su estado. Una marca también se va si allí ya va bien lo que fallaba.
- Lo que vuelve espera en `.trun-<pid>/`, dentro del proyecto y fuera de git, hasta saber si vale; lo que dejó un trun
  que murió se limpia solo.
- La cabecera de cada trabajo y `trun --dry-run` dicen por qué no fue al primero de tu lista.
- Un trabajo espera hasta 5 s al anterior de la misma carpeta que se está cerrando en su equipo, en vez de irse a otro.
- El entorno del terminal se relee también al cambiar los ajustes y con «Volver a probar».
- Sin arreglar: un proceso de allí que se separa con `setsid` sobrevive al corte; dos ficheros que solo cambian en
  mayúsculas son uno en un Mac.
- `trun prune` es de una persona, como todo lo que borra. `trun cancel <equipo>/<id>` cancela uno lanzado desde otro.
- «Volver a probar» solo está en el panel (0004): en la consola, `--host` manda sobre la marca y, si allí va bien la
  instalación que fallaba, la quita.

Una sesión de Tailscale SSH no trae `XDG_RUNTIME_DIR`, y `systemd-run` fallaba: arreglado en `internal/sistema/sistema.go`.

## Resultado

Programada, sin cerrar. Pasan la puerta y, en el Ubuntu, las mismas pruebas; entre los dos, CA-19 y la caída del servicio
de CA-11. Falta a mano: CA-11 sin wifi, CA-13 con un Next.js real y CA-38; y lo del arnés que cuenta la 0002.

## Registro del ciclo

| Fecha | Fase | Resultado |
|---|---|---|
| 2026-12-25 | análisis | El planificador ya admite varias máquinas; faltan la copia, la ejecución allí y el orden. El riesgo es un resultado falso, no la velocidad |
| 2026-12-25 | especificación | 26 reglas y 23 criterios. Sale de la 0002, al pedir la persona que los tests corran en los otros equipos |
| 2026-12-25 | ronda 1 | 4 graves, 5 importantes y 1 menor, todos aceptados: se fiaba del equipo entero por un test cualquiera; nada protegía de un verde falso; «el mismo proyecto» no estaba definido; y se podía esperar sin fin a un equipo apagado |
| 2026-12-25 | ronda 2 | 3 graves y 3 importantes, todos aceptados, y 5 más fuera del límite: el fallo de un build en otro equipo no se comprobaba; un verde con tests omitidos valía; y con este equipo ocupado no se comprobaba nada |
| 2026-12-25 | ronda 3 | 2 graves y 2 importantes, todos aceptados: un verde ya desmentido valía la vez siguiente; y con el único equipo posible marcado se esperaba sin fin. Quedan 31 reglas y 40 criterios. Estos arreglos no los ha leído un revisor nuevo |
| 2026-12-25 | aprobación | «si tienes el ok», en respuesta a si daba el OK para programar las tres y para copiar trun a su Ubuntu por SSH y ejecutar allí sus pruebas |
| 2026-12-25 | desarrollo | Programada, con D-20 a D-22. Entre los dos equipos de verdad, por la wifi: `uv run pytest` del Mac al Ubuntu en 1 s con las dependencias, y al revés; 20 ficheros cambiados, en 0,1 s (CA-19); al caer un lado a mitad, se relanza y allí no queda nada (CA-11) |
| 2026-12-25 | revisión, vuelta 1 | `reviewer` y `spec-checker`: 20 hallazgos, arreglados y con prueba: una salida declarada borraba lo que ya hubiera en esa carpeta; se pisaba lo editado aquí mientras tanto; y un script que acaba en 127 se podía lanzar dos veces (D-13, D-23, D-24) |
| 2026-12-25 | revisión, vuelta 2 | 11 hallazgos, arreglados y con prueba: lo que volvía podía borrar un repositorio dentro de una salida; un repositorio de dentro no viajaba sin decirlo; `rm` solo corría allí y aquí no borraba nada; y un trabajo cancelado al empezar salía como cortado. |
| 2026-12-25 | puerta | `harness gate feature` en verde con el código final; las mismas pruebas, en el Ubuntu |
| 2026-12-26 | tras el uso | Cambian R-8, R-13, R-14 y R-20 (D-25, D-26); Django cuenta como test |
