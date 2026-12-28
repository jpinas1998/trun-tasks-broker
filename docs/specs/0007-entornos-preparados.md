# 0007 · Entornos preparados en los demás equipos

**Estado:** borrador
**Pedido por:** Joaquín, en la conversación · **Fecha:** 2026-12-28 · **Rama:** `feat/ready-environments`

Es la tercera de tres, después de [0005](0005-medir-el-reparto.md) (medir) y [0006](0006-candado-por-recurso.md) (qué puede correr a
la vez).

## Análisis

Lo pedido, con sus palabras: «la máquina que solicita repartir el trabajo tiene que definir qué requisitos hace falta para preparar
entonces un ambiente en el lugar donde van a correr las pruebas. Un ambiente no con Docker, pero sí preparar el ambiente para poder
completar el trabajo»; y «que […] tenga una especie de tarea que se ejecute cada un día, 2 días o cada cierto tiempo en configuración que
se determine, que haga la limpieza de esos entornos de trabajo».

**Lo que ya hay.** El equipo que lanza busca los lockfiles y manda la orden de instalar (`internal/perfil/salir.go`, `Dependencias`). El
otro la ejecuta dentro del propio trabajo, en la copia de cada carpeta (`internal/remoto/ejecutor.go`, `instalar`). La limpieza corre una
vez al día, sin poder cambiarlo, y borra las copias con 30 días sin uso (`internal/daemon/limpieza.go`).

**Por qué falla.** Comprobado en el Mac el 28/12/2026, en copias desechables:

| Proyecto | Qué pasa | Por qué |
|---|---|---|
| caefy | 102 trabajos acabaron con «exit 4», sin cargar ningún test | falta `pydantic`, que está en los requisitos de «services/docker», y trun solo mira en «services». En la única copia que instaló los dos, los tests cargan. trun lo achacaba al `.env` |
| eco | «no tiene .venv/bin/python» | los requisitos están en «backend/requirements», y trun no mira ahí. Además apunta a Python 3.14, y trun usa el `python3` que salga primero |
| voltia, Django | cada comando falla allí y se repite | `SECRET_KEY` no llega. Con un valor cualquiera, `manage.py check` pasa |
| voltia, Vitest | ningún Vitest va al Mac en 24 h | allí falla un test, y la marca es para todo el runner sin decir cuál |

Hay dos fallos de fondo: trun no compara lo que instala con lo que aquí funciona, y descubre la misma carencia una vez por comando (hay 91
marcas, casi todas por dos causas).

**Lo que se gana.** En la simulación, sola, quita unas 16 h de espera de 83 y 4 h de ejecución. Después de la 0006 casi no quita más espera: lo
que quita son repeticiones, 284 de los 532 trabajos que salieron. Y es lo que hace falta para mandar al Mac más trabajo del que hoy recibe.

**Compartir un entorno entre ramas**, que propuse en el análisis, ahorra disco pero no tiempo. Medido en el Mac con caefy: clonar su
`node_modules` (69.386 ficheros) tarda 16 s como recomienda Apple y 4 de la forma que desaconseja; instalarlo de cero, 6 s de mediana. Y dos ramas
con el mismo lockfile pueden necesitar cosas distintas, como el cliente que genera Prisma. Queda fuera (D-7).

## Alcance

**Entra:** la receta de cada proyecto, que calcula el equipo que lanza; probarla en los demás antes de mandarles trabajos; un estado con su causa
en vez de una marca por comando; que un test que solo falla allí aparte ese comando y no todo el runner; y la limpieza configurable.

**No entra:** Docker; bases de datos y servidores en `localhost`; instalar Python, Node, Flutter o navegadores (RF-81: se dice qué falta y cómo
instalarlo); compartir entornos entre ramas (D-7); mandar la puerta de calidad a otro equipo, que necesita el historial de git; y preparar el
entorno en el equipo donde se lanza.

## Reglas

La receta:

- **R-1** La receta dice qué necesita un lenguaje (Python, Node o Dart) en una carpeta de un proyecto para correr en otro equipo: la versión de Python y los programas; los
  pasos de instalación, cada uno en su carpeta y con los ficheros de los que depende; los valores de prueba; y cómo se comprueba. La hace el equipo que lanza, y viaja con el trabajo. Un
  comando con dos lenguajes necesita las dos. Es la misma receta, en cualquier rama, si coinciden los pasos, el contenido de los ficheros de R-12 y la versión y la ruta de Python;
  si no, es otra, sin probar. Cambiar los valores o la comprobación obliga a comprobar, no a instalar.
- **R-2** Sale de tres sitios, y el primero manda sobre el siguiente: el `.trun.toml` del proyecto; su sección en `config.toml` (0006, R-17); y lo
  que trun detecta. Un paso declarado en `pasos` dice su lenguaje (`para = "python"`) y sustituye solo a lo detectado de ese lenguaje en su carpeta. `instalar`, que ya existe,
  sigue sustituyendo a todo; con los dos a la vez, `CONFIG_INVALID`.
- **R-3** Los lockfiles se tratan como hasta ahora (0003, R-14): `uv.lock`, `poetry.lock`, `Pipfile.lock`, `package-lock.json`, `npm-shrinkwrap.json`,
  `pnpm-lock.yaml`, `yarn.lock` y `pubspec.lock`; sin ninguno, `package.json` o `pubspec.yaml`. En Python sin lockfile, trun mira todos los
  ficheros de requisitos que git sigue en el proyecto (los `.txt` con «requirements» en el nombre o en su carpeta) y elige los menos posibles que
  nombran, ellos o los que incluyen con `-r`, todos los paquetes instalados aquí que alguno nombra y que no pide otro paquete instalado. En un empate, el que
  nombra menos paquetes que aquí no están; después, los más cercanos a la carpeta del comando; y después, por orden alfabético. Se instala la versión que diga el fichero, y `trun recipe` nombra las que no son la de aquí. Solo lee nombres y
  versiones: no ejecuta nada.
- **R-4** Un paquete instalado aquí que no está en ningún fichero, ni lo pide otro paquete instalado, tampoco como extra, no se instala allí solo:
  `trun recipe` lo nombra, con la línea para añadirlo. `pip`, `setuptools` y `wheel` no cuentan. Puede ser privado, y pedirlo por su nombre a un índice
  público traería el de otra persona.
- **R-5** El entorno de Python de aquí es el que nombra el comando o, si no nombra ninguno, el `.venv` o `venv` más cercano subiendo desde su carpeta,
  sin salir del proyecto. Allí trun lo crea en la misma ruta y con la misma versión, sin contar el último número, e instala en él todos los ficheros elegidos
  con una sola orden, salvo que unos lleven `--hash` y otros no: entonces, una por fichero. Los pasos declarados corren con él activado. A uv se le pide esa versión sin descargarla; a poetry y a pipenv, que lo dejen en el
  proyecto. Si no hay esa versión no se usa otra: «falta Python 3.14».
- **R-6** Si aquí no hay entorno con el que comparar, como en un worktree recién creado, se usan los mismos ficheros, la misma versión de Python y la misma
  ruta que en la última receta que funcionó para esa carpeta y ese lenguaje, si esos ficheros siguen estando. Si no, los de la carpeta, como hasta ahora.
- **R-7** Los `.env` siguen sin viajar (0003, R-13). Un proyecto puede poner valores de prueba, `[copia] valores = { SECRET_KEY = "solo-pruebas" }`. Solo se
  ponen en los tests y en la comprobación, nunca en un build ni en un script, y solo si ese nombre no viene ya en el comando, en las variables que viajan ni en
  un `.env` declarado en `incluir`. No son secretos, porque van en un fichero de configuración; `trun recipe` enseña los nombres, no los valores. trun nunca saca un
  valor de un `.env`: dice qué nombre falta y en qué fichero de aquí está.

Probarla antes:

- **R-8** Una receta que un equipo no ha probado se prueba allí en segundo plano, cuando se lanza un trabajo que podría salir. Solo en equipos que ahora
  recibirían ese trabajo (0003, R-3), salvo por la CPU o por estar llenos. El trabajo no espera: va a otro equipo o donde se lanzó, y si sigue en la cola cuando
  la receta queda lista, ya puede ir. Con la receta lista, otra carpeta con la misma instala lo suyo al empezar su trabajo, como hasta ahora.
- **R-9** Si el único equipo que puede hacer el trabajo está probando la receta, el trabajo lo espera, y lo dice con el tiempo que lleva: «Mac prepara el entorno de
  voltia, 40 s». Cuenta para `--max-wait`. Si aquí faltan las dependencias (no está «node_modules» o el entorno de Python, y el runner tampoco se encuentra por otro lado), este equipo
  no cuenta mientras otro tenga la receta lista o la esté probando, ni sirve para comprobar (0003, R-20 y R-27; aquí, R-17): vale lo de allí, «sin comprobar». Si no queda otro, corre
  aquí, como sin trun.
- **R-10** En cada equipo se prueba una receta a la vez, con los límites de un trabajo y 2 núcleos de su presupuesto como mucho. No empieza con la CPU frenada ni con poca memoria
  (0006, R-13), salvo que no haya nada en marcha en ese equipo: entonces empieza con un núcleo. Con menos disco que `min_free_gb` no empieza. Se ve en «Ahora» y se puede
  cancelar: la receta queda rota, con la causa «prueba cancelada», y un trabajo que solo podía ir allí termina con 75 y lo dice. A los 15 minutos se corta y queda rota.
- **R-11** Llegada la copia, la prueba es de ese equipo: sigue aunque el comando que la pidió acabe o se vaya la red. Un corte durante la copia la anula, y se intenta
  con el siguiente trabajo. A quien lanzó nunca se le hace esperar por esto.
- **R-12** Nunca se usa algo a medias ni viejo. Antes de instalar o de borrar dependencias se quita el apunte de lo instalado, y la carpeta se aparta con un cambio de nombre, fuera de la copia, con
  la copia reservada como si la usara un trabajo. Los pasos de una misma carpeta son una sola instalación: si cambia uno, se aparta una vez y se repiten todos en orden. El apunte
  depende también de la versión y la ruta del entorno de Python; de la versión de Node; de los ficheros a los que llegan `-r` y `-c`; de `package.json`, «pyproject.toml» y «.npmrc»; y, si el proyecto usa Prisma,
  de sus ficheros «.prisma». Otros generadores de código se declaran en `segun`.

Comprobar:

- **R-13** Instalada, se comprueba allí con el código del trabajo que la pidió, en 2 minutos como mucho:
  - pytest: sus argumentos y `--collect-only -q`, sin los de informes, cobertura ni workers.
  - Django: `manage.py check`, solo con `--settings` y `--pythonpath`.
  - Vitest, Jest, Playwright, Flutter y los builds conocidos: que arranquen con `--version`.
  - Un script no se comprueba, porque no se puede ejecutar sin que haga su trabajo: con sus dependencias instaladas, queda listo.

  El proyecto puede poner otra orden por runner: `comprobar = { pytest = "…" }`.
- **R-14** El estado es de cada receta y de cada runner, en cada equipo, y vale para todas las carpetas con esa receta. No cargar es no dar resumen, no correr ningún test, o fallar al
  importar un fichero de test. Puede ser:
  - **listo**: la comprobación pasó, o solo algunos ficheros no cargan. Recibe trabajos.
  - **roto**: no se pudo instalar, falta la versión de Python o un programa, o en la comprobación no carga nada y aquí ese mismo trabajo, con el mismo código, sí cargó.
    Lleva una causa en una línea y qué hacer. Lo que falla al instalar rompe todos los runners de esa receta; lo que falla al comprobar, solo el suyo.
  - **sin comprobar**: no carga nada allí, y aquí tampoco o no se sabe; o se agotó su tiempo. Recibe trabajos como hoy (0003, R-20), y se comprueba con el siguiente.
- **R-15** A un equipo con la receta rota no va ningún comando de ese runner, ni se repite nada por eso. Se dice una vez al día a quien lanza, y siempre en `trun recipe` y en la
  página del equipo. Lo que falló al instalar se prueba otra vez con el siguiente trabajo, pasados 10 minutos; lo que le faltaba, en cuanto
  aparece, como hoy; lo demás, a las 24 horas; y todo, con «Volver a probar». Volver a probar
  algo roto instala de cero.
- **R-16** Si todos los equipos que pueden hacer un trabajo están rotos, no se espera a que se arreglen. Si falta un programa o la versión de Python, termina con 127. Si falló al instalar hace
  menos de 10 minutos, termina con la salida y el código de aquello (0003, CA-40), y dice de cuándo es; si hace más, se prueba otra vez y el trabajo la espera (R-9). Si solo falló la
  comprobación, va al primero y vale lo que salga.
- **R-17** Si en un equipo listo un trabajo no carga alguno de sus ficheros de test, se repite aquí siempre, aunque ese comando ya hubiera pasado allí. Si aquí carga con el mismo código, solo ese
  comando deja de ir (0003, D-25). Si dos comandos distintos seguidos de ese runner con esa receta no cargan nada allí y aquí sí, el runner queda roto.
- **R-18** Cuando un test falla allí y aquí pasa, solo deja de ir ese comando, de cualquier runner, como ya pasa con Playwright (0003, D-26), y el motivo nombra los tests. Se olvida, como
  hoy, todo lo que había pasado allí de ese runner en ese proyecto: si otro comando incluye el mismo test, la primera vez se repite aquí.

Limpiar:

- **R-19** La limpieza corre cada `cada_dias` días (1 por defecto, de 1 a 30), y también cuando el disco baja de `min_free_gb`, antes de dejar de recibir trabajos.
  Si el equipo estaba apagado o dormido, al volver. Borra lo de hoy (0003, R-15): las copias de worktrees eliminados y las que llevan `work_ttl_days` sin usarse (30), con sus dependencias.
- **R-20** Además, las dependencias instaladas no pasan de `deps_max_gb` en cada equipo (10). Si pasan, se borran las de las copias que llevan más tiempo sin usarse. El código de esas
  copias se queda, y las dependencias se vuelven a instalar cuando haga falta.
- **R-21** Nunca se borra lo que usa un trabajo o una prueba, ni lo usado en la última hora. Lo que la persona tiene en sus carpetas no se toca nunca.
- **R-22** `cada_dias` vale para todos los equipos (0004, R-15), y `deps_max_gb`, para cada uno. Bajar el máximo no borra nada hasta que lo confirme una persona, como con las
  copias (0004, R-25). Tampoco la primera vez, al actualizar: el panel dice cuánto se borraría.
- **R-23** `trun prune` limpia al momento, con las mismas reglas, y `trun prune --dry-run` dice qué borraría y cuánto ocupa. El primero sigue siendo de una persona; el
  segundo lo puede usar un agente.

Lo que se ve:

- **R-24** `trun recipe` dice, para la carpeta donde se está, la receta con el origen de cada parte, y el estado de cada runner en cada equipo, con la causa y la línea exacta que lo
  arregla y dónde ponerla. `trun recipe prepare [equipo]` la prueba ya y espera. Los dos los puede usar un agente, y tienen `--json`. No se llama `trun env` porque `trun env CI=1 pytest`
  ya es ejecutar el programa `env`, y lo sigue siendo.
- **R-25** La página de un equipo enseña las recetas de cada proyecto con su estado, cuánto ocupan sus dependencias, cuándo se limpió y cuándo toca. «Volver a probar» sigue ahí.

## Criterios de aceptación

- **CA-1** Dado un proyecto con dos ficheros en «backend/requirements», dev y prod, los dos con `-r` a uno base, y un entorno en «backend/.venv» hecho aquí con el primero, cuando lanzo
  pytest, entonces el otro equipo instala solo el de dev, en esa misma ruta, queda listo y los tests corren allí a la primera, sin repetirse.
- **CA-2** Dado un proyecto con sus requisitos de desarrollo en la raíz y un paquete que solo está en los de la carpeta «docker», instalado aquí, entonces la receta lleva los dos ficheros
  en un solo entorno y ningún comando falla allí por ese paquete. Un tercer fichero, de documentación y con hashes, que solo coincide en un paquete que ya pide otro, no entra. Con dos
  ficheros que valen igual, sale siempre el mismo.
- **CA-3** Dado un paquete instalado aquí a mano, entonces allí no se instala, y `trun recipe` lo nombra con la línea para añadirlo; y uno que solo pide otro paquete no se nombra.
- **CA-4** Dado un proyecto de Django que sin `SECRET_KEY` no arranca, con ella en un `.env` de aquí, entonces Django queda roto en el otro equipo, y `trun recipe` dice el nombre, el fichero
  y la línea que poner, sin el valor; 10 comandos distintos de Django después no van allí ni se repiten; el Vitest del mismo proyecto sí va; y al declarar el valor de prueba, Django
  queda listo y va, sin volver a instalar, también con `manage.py test apps.web --parallel 4`.
- **CA-5** Dado un equipo sin probar y este con sitio, cuando lanzo un test de 2 s, entonces empieza aquí al momento y termina sin esperar a la prueba, que sigue allí si la copia ya había
  llegado; si no, la hace el siguiente trabajo.
- **CA-6** Dado este equipo lleno y un trabajo en cola, cuando el otro termina la prueba, entonces el trabajo va a él. Dado un worktree nuevo sin «node_modules», el trabajo espera a que el
  otro termine de probar y pasa allí, en vez de fallar aquí; también con la receta ya lista y este equipo el primero de la lista. Si allí pasa con tests omitidos, el código es 0 y el
  equipo no queda marcado.
- **CA-7** Dados dos worktrees con la misma receta, ya lista, entonces el primer trabajo del segundo va directo al otro equipo, instala lo suyo y no ve nada del primero.
- **CA-8** Dado un cambio en un fichero al que llega un `-r`, entonces se instala otra vez en esa carpeta, y en la otra, no. Dado un cambio solo en «schema.prisma», entonces `tsc
  --noEmit` da allí lo mismo que aquí. Con dos pasos en una carpeta, al cambiar el segundo quedan hechos los dos. Con otra versión de Node, se
  instala otra vez. Un cambio en `package.json` no obliga a probar otra vez Python.
- **CA-9** Dado un proyecto cuyo entorno de aquí es Python 3.14, y otro equipo que solo tiene 3.12, entonces allí queda roto con «falta Python 3.14»; y si tiene las dos, se
  crea con la 3.14 aunque `python3` sea la otra, también desde un worktree nuevo sin entorno. Con uv no se descarga ninguna.
- **CA-10** Dada una rama con el «conftest» de pytest roto, y también `pytest tests/a.py` con un `import` mal escrito que se corrige mientras el trabajo está en la cola, entonces la
  receta no queda rota en el otro equipo.
- **CA-11** Dada una receta lista y un comando que nombra un fichero que allí no existe, aunque ese comando ya hubiera pasado, entonces vale lo de aquí y solo ese comando deja de ir. Si el
  siguiente comando distinto tampoco carga allí y aquí sí, el runner queda roto, y el tercero ya no va. Dado `pytest` entero con un fichero de 500 que allí no se puede importar y aquí sí,
  vale lo de aquí, y `pytest tests/a.py` sigue yendo.
- **CA-12** Dado un test de Vitest que falla allí y aquí pasa, lanzado con `vitest run src/pages/clientes`, entonces ese comando no va, el motivo nombra el test, y `vitest run src/otra` sigue
  yendo; y `vitest run`, que ya había pasado allí, si falla se repite aquí, también cuando la marca haya caducado. Con Playwright, lo mismo.
- **CA-13** Dado `kill -9`, quedarse sin disco o cambiar el lockfile a mitad de una instalación, y volver después al lockfile de antes, entonces se instala entera otra vez y ningún trabajo
  usa lo que quedó a medias.
- **CA-14** Dada una limpieza que borra unas dependencias justo cuando llega un trabajo a esa copia, repetido 100 veces, entonces el trabajo nunca corre con ellas a medias.
- **CA-15** Dado un equipo que prueba una receta, entonces no pasa de su presupuesto de núcleos ni empieza otra, y cancelarla desde «Ahora» la termina en menos de 12 s. Con «Usar»
  apagado no se prueba nada allí. Dado un script con `salidas`, no se ejecuta ninguna vez más que las que lanza el agente.
- **CA-16** Dado que el único equipo con Flutter no puede instalar las dependencias, entonces el trabajo termina con esa salida y ese código, la primera vez y las siguientes, sin quedarse
  esperando; y si a los 10 minutos ya se puede instalar, el siguiente trabajo corre. Con otro equipo que sí puede, el que falló vuelve a recibir trabajos sin que nadie haga nada.
- **CA-17** Dado que el único equipo que puede tiene la CPU al 95 % por otro programa, sin trabajos de trun, entonces prueba la receta con un núcleo y el trabajo corre. Si se cancela esa
  prueba, el trabajo termina con 75.
- **CA-18** Dado `cada_dias = 2`, entonces limpia cada 2 días; y si el equipo estaba dormido cuando tocaba, a los pocos minutos de volver.
- **CA-19** Dadas unas dependencias que pasan del máximo, entonces se borran las menos usadas, nunca las que están en uso, y el código de esas copias sigue.
- **CA-20** Dado un equipo con más dependencias que el máximo que se actualiza a esta versión, entonces no borra nada hasta que lo confirme una persona, y dice cuánto se liberaría.
- **CA-21** Dado `trun prune --dry-run`, entonces lista lo que se borraría con su tamaño y no borra nada; `trun prune` borra eso mismo.
- **CA-22** Dado el valor de un `.env` de aquí, entonces no aparece en la receta, `daemon.log`, el historial ni `trun recipe`; y el de un `valores` con nombre de secreto, tampoco en los
  tres últimos. Un build no recibe ningún `valores`.
- **CA-23** Dado `trun env CI=1 pytest` con un test roto, entonces corre pytest y sale en rojo.
- **CA-24** Dados eco, caefy y voltia de verdad, lanzados desde el Ubuntu, entonces los dos primeros quedan listos en el Mac sin escribir nada, y voltia, con una línea; al menos un trabajo de cada
  uno corre allí y vale; y en una semana acaba en otro equipo menos del 5 % de lo que sale por algo del Mac (0005, R-12).

## Diseño

- `internal/receta`, nuevo: hace la receta de una carpeta. `Dependencias` pasa aquí. Elegir los requisitos (R-3) no ejecuta nada ni usa la red: se prueba con carpetas de ejemplo.
- `internal/remoto`: `instalar` se queda, con R-5 y R-12. Hay una petición nueva, probar una receta, con la misma copia, los mismos límites y el mismo canal. La copia la sigue leyendo el
  comando `trun`, nunca `trund` (ADR 0002). Si aquí cargaron los tests lo sabe `trund` por el resultado del trabajo, y se lo manda al otro equipo.
- El estado de cada receta vive en `~/.trun/proyectos.json` del equipo que ejecuta, con la causa y la salida final, pasada por el censor, y viaja con el estado del equipo, como las marcas.
- `internal/resultado`: dice qué ficheros de test no se pudieron importar, que hoy cuentan como tests fallidos (pytest, Django, Vitest y Jest).
- `internal/plan`: el estado es una condición más de los equipos, como las marcas, y probar tiene su causa de espera (0005, R-4).
- En el equipo que lanza: `~/.trun/recetas.json`, la última receta buena de cada proyecto (R-6): nombres de ficheros, versión de Python y ruta del entorno. Ningún valor.
- `internal/daemon/limpieza.go`: el intervalo y el máximo, sobre lo que ya hay.
- `.trun.toml`, y lo mismo en `config.toml` por proyecto:

  ```toml
  [dependencias]
  pasos = [{ para = "python", en = "services", instalar = "pip install -r docker/requirements.txt", segun = ["docker/requirements.txt"] }]
  comprobar = { pytest = "pytest --collect-only -q" }

  [copia]
  valores = { SECRET_KEY = "solo-pruebas", DEBUG = "True" }
  ```

## Plan de pruebas

Los `e2e` usan proyectos de ejemplo que repiten los casos de eco, caefy y voltia, con un índice de paquetes en una carpeta: sin internet.

| CA | Prueba |
|---|---|
| CA-1 | `internal/receta`, prueba nueva, y `e2e/remoto_test.go` |
| CA-2 | `internal/receta`, prueba nueva, y `e2e/remoto_test.go` |
| CA-3 | `internal/receta`, prueba nueva |
| CA-4 | `e2e/remoto_test.go` |
| CA-5 | `e2e/remoto_test.go` |
| CA-6 | `internal/plan/plan_test.go` y `e2e/remoto_test.go` |
| CA-7 | `e2e/remoto_test.go` |
| CA-8 | `internal/remoto/remoto_test.go` |
| CA-9 | `internal/receta`, prueba nueva, y `e2e/casos_test.go` |
| CA-10 | `e2e/remoto_test.go` |
| CA-11 | `internal/resultado`, sus pruebas, y `e2e/remoto_test.go` |
| CA-12 | `e2e/remoto_test.go` |
| CA-13 | `internal/remoto/remoto_test.go` |
| CA-14 | `internal/daemon/limpieza_test.go` |
| CA-15 | `internal/plan/plan_test.go` y `e2e/remoto_test.go` |
| CA-16 | `e2e/remoto_test.go` |
| CA-17 | `internal/plan/plan_test.go` y `e2e/remoto_test.go` |
| CA-18 | `internal/daemon/limpieza_test.go` |
| CA-19 | `internal/daemon/limpieza_test.go` |
| CA-20 | `internal/daemon/limpieza_test.go` y `e2e/navegador_test.go` |
| CA-21 | `e2e/casos_test.go` |
| CA-22 | `e2e/remoto_test.go` |
| CA-23 | `e2e/e2e_test.go` |
| CA-24 | manual: una semana de uso, con `trun stats --days 7` guardado en `docs/resultados/` |

## Impacto

- **Disco:** baja en el Mac, que hoy tiene 20 GB libres y 19 en copias: el tope es de 10.
- **Se instala código del proyecto en segundo plano** en tus otros equipos, con tu usuario: lo mismo que hoy, pero antes de que un trabajo lo necesite.
- **Red:** los paquetes se bajan de internet en el equipo que se prepara, como hoy.
- **Cambia la 0003:** R-14 y R-15 (la receta y la limpieza), R-20 y R-21 (la marca es de un comando, y una receta rota evita tener una por cada uno). Al programar, esas reglas se acortan y
  apuntan aquí: ese documento ya no admite más texto.
- **Cambia la 0004:** R-13, R-15 y R-25. Lo nuevo del panel necesita su lámina, y tu visto bueno, antes de programarlo.
- **Documentación:** `docs/SPEC.md` 1.5 (RF-39, RF-43, RF-93, RF-102, 6.1, 6.2, 7.1 y 10.3) y `docs/cases.md` (tablas 2 y 3).

## Preguntas abiertas

Ninguna.

## Decisiones

- **D-1** (la persona) ¿Quién dice qué necesita el entorno? → El equipo que lanza (R-1).
  - Por qué: «eso al final lo sabe la máquina que está ejecutando el código».
  - Otras opciones: B) que lo descubra el equipo que recibe, como hoy.
- **D-2** (la persona) ¿Cada cuánto se limpia? → Cada 1 día, y se cambia en la configuración (R-19).
  - Por qué: «cada un día, 2 días o cada cierto tiempo en configuración».
  - Otras opciones: B) solo cuando falte disco.
- **D-3** (al escribirla) ¿Hay que escribir una receta en cada proyecto? → No: trun la deduce comparando con el entorno de aquí, y solo se escribe lo que no puede saber (R-2, R-3).
  - Por qué: ninguno de tus proyectos tiene `.trun.toml`. Así se arreglan eco y caefy sin tocar nada; voltia necesita una línea.
  - Otras opciones: B) declararla siempre: más exacta, y nadie la mantiene.
- **D-4** (al escribirla, delicada) ¿De dónde sale `SECRET_KEY`? → De un valor de prueba que pones tú; trun nunca copia el del `.env` (R-7).
  - Por qué: puede ser la de producción. Mantiene lo que ya se decidió en la 0003 (D-5).
  - Otras opciones: B) copiar el `.env` entre tus equipos si lo declaras, que ya se puede con `incluir`; C) que trun invente un valor.
- **D-5** (al escribirla) ¿Espera el trabajo a que se pruebe el entorno? → No, salvo que solo pueda ir allí (R-8, R-9).
  - Por qué: puede tardar minutos, y el trabajo puede empezar ya en otro sitio.
  - Otras opciones: B) esperar si aquí hay mucha cola.
- **D-6** (al escribirla) ¿Instala trun Python, Node o los navegadores? → No: dice qué falta y la orden para instalarlo (R-5).
  - Por qué: cambia el equipo fuera de `~/.trun`, y eso quedó para la v2 (RF-81). Tu Mac ya tiene Python 3.12 y 3.14.
  - Otras opciones: B) instalarlos dentro de `~/.trun` si está `uv`.
- **D-7** (ronda 1, delicada) ¿Comparten entorno las ramas con las mismas dependencias, como te propuse? → No, por ahora: cada una instala lo suyo.
  - Por qué: tarda lo mismo o más que instalar, y dos ramas mezcladas pueden dar un verde falso. El disco lo resuelve el máximo de R-20.
  - Otras opciones: B) compartirlos: unos 1,5 GB menos por cada rama de caefy, con más casos que probar.
- **D-8** (ronda 2, delicada) ¿Cuánto pueden ocupar las dependencias? → 10 GB por equipo; la primera vez se pregunta antes de borrar (R-20, R-22).
  - Por qué: tu Mac tiene 20 GB libres. Lo borrado se vuelve a instalar solo, pero la primera limpieza se llevaría unos 9 GB.
  - Otras opciones: B) además, borrar las que lleven 14 días sin usarse, como decía la primera versión: es un ajuste más y solo actúa cuando no falta sitio; C) sin máximo.
- **D-9** (ronda 3) Un test que solo falla allí, ¿aparta todo el runner? → No, solo ese comando (R-18).
  - Por qué: un test de voltia dejó al Mac un día sin ningún Vitest. Es lo que ya pediste para Playwright, y cuesta una repetición por cada comando distinto que incluya ese test.
  - Otras opciones: B) apartar los que incluyen ese test, mirando sus rutas, como decían las versiones anteriores: menos repeticiones y más casos en los que equivocarse.
- **D-10** (ronda 1, delicada) ¿Se instala allí un paquete que aquí se puso a mano y no está en ningún fichero? → No: se dice cuál es (R-4).
  - Por qué: por el nombre no se sabe de dónde vino, y uno privado se pediría a un índice público. Además, el proyecto debería declararlo.
  - Otras opciones: B) instalarlo con la versión de aquí.
- **D-11** (ronda 1) ¿Dónde se prueba una receta nueva? → En todos los equipos que podrían recibir ese trabajo, uno a uno (R-8, R-10).
  - Por qué: así están listos cuando haga falta. Con «Usar» apagado, no.
  - Otras opciones: B) solo en el primero de tu lista.
- **D-12** (idea) ¿Preparar también el equipo donde se lanza, en un worktree nuevo? → Fuera.
  - Por qué: ahí trun no escribe en tus carpetas. Está apuntado en `docs/cases.md`.
  - Otras opciones: B) ofrecerlo con `trun recipe prepare` cuando lo pida una persona.
- **D-13** (idea) ¿Mandar la puerta de calidad al otro equipo? → Fuera: es el siguiente paso.
  - Por qué: necesita el historial de git. En la simulación, con el resto de mejoras, la espera baja de 18 h a 10.
  - Otras opciones: B) meterlo aquí.
- **D-14** (ronda 2) Si solo un equipo puede hacer algo y falla al instalar, ¿cuándo se reintenta? → Con el siguiente trabajo, pasados 10 minutos (R-16).
  - Por qué: puede haber sido un corte de internet de dos minutos, y hoy se reintenta siempre.
  - Otras opciones: B) en cada trabajo, que tarda más en fallar; C) solo a las 24 horas.
- **D-15** (ronda 2) ¿Cuándo se da un runner por roto si la comprobación pasó? → Cuando dos comandos distintos seguidos no cargan allí y aquí sí (R-17).
  - Por qué: uno solo puede ser cosa de ese comando. Volver a comprobar exigiría guardar en disco comandos que pueden llevar secretos.
  - Otras opciones: B) al primero.
- **D-16** (ronda 3) En un worktree nuevo, sin dependencias, ¿sirve este equipo para comprobar lo que salió en otro? → No: vale lo de allí, «sin comprobar» (R-9).
  - Por qué: aquí fallaría siempre, y el agente recibiría un rojo de algo que pasó.
  - Otras opciones: B) no mandar fuera los trabajos de un worktree sin dependencias.

## Solución

_Pendiente: se escribe al desarrollar._

## Resultado

_Pendiente: se escribe al cerrar._

## Registro del ciclo

| Fecha | Fase | Resultado |
|---|---|---|
| 2026-12-28 | análisis | Reproducidos en copias desechables los fallos de caefy y voltia, y visto el de eco. No era el `.env` de caefy, como decía trun, sino un fichero de requisitos que no se instalaba |
| 2026-12-28 | especificación | 25 reglas y 21 criterios |
| 2026-12-28 | ronda 1 | 4 graves, 5 importantes y 1 menor, aceptados: un fallo del código dejaba roto el equipo; se podía usar un entorno a medio borrar; dos ramas distintas podían compartir entorno; y un valor de prueba podía acabar dentro de un build. Se quita lo de compartir entornos (D-7). Quedan 25 reglas y 22 criterios |
| 2026-12-28 | ronda 2 | 6 graves y 4 importantes, todos aceptados: `trun env` tapaba al programa `env` y daba un verde falso; el código que genera Prisma podía quedar viejo; la comprobación podía ejecutar un script de verdad; había esperas sin fin; y un corte de internet dejaba un rojo fijo un día. Se quita el límite de 14 días. Quedan 25 reglas y 24 criterios |
| 2026-12-28 | ronda 3 | La segunda trajo graves. 4 graves y 3 importantes, todos aceptados: con la regla escrita caefy no se habría instalado nunca; un worktree sin dependencias daba rojos falsos; un fichero que no se puede importar contaba como un test fallido; y no se decía qué es «la misma receta». Se quita la comparación de rutas (D-9). Quedan 25 reglas y 24 criterios. Lo corregido en esta ronda no lo ha leído otro revisor |
