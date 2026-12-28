# 0004 · El panel: ver y manejar todos tus equipos desde el navegador

**Estado:** en desarrollo
**Pedido por:** Joaquín, en la conversación · **Fecha:** 2026-12-25 · **Rama:** `feat/panel`

Es una de tres que se aprueban juntas: [0002](0002-vincular-equipos.md) (vincular),
[0003](0003-trabajos-en-otros-equipos.md) (los trabajos en otros equipos) y esta.

## Análisis

Lo pedido, con sus palabras: «además de tener una herramienta visual»; «Igual la visual tiene que ir. En este bloque tiene
que ir perfectamente»; «tienes que darme la parte visual de un diseño de cómo quedaría la parte visual antes como parte de
la aprobación»; y «hacerlo un poco más minimalista y moderno. Igual que el logo también lo puedes trabajar un poquitico más».

**El diseño está aprobado:** [página «Para aprobar»](https://claude.ai/artifact/RwNqUz4MYHJyUAUVxHtYQZ), 23 láminas. Manda sobre
la forma; esta spec dice qué hace cada cosa. Sustituye a la maqueta de noviembre y a la sección 8 de `docs/SPEC.md` 1.3.

**Lo que había.** Ni panel ni API HTTP. El servicio contestaba por un socket local (`internal/daemon/protocolo.go:12`) con
el estado, la cola y las acciones, y el historial estaba en SQLite (`internal/historial`). `trun top` ya pintaba lo mismo en el
terminal.

## Alcance

**Entra:** Ahora, Historial, un trabajo, Equipos, un equipo, Ajustes, el asistente para vincular, los avisos, la versión clara y
la oscura, las ventanas desde 390 px de ancho y el logo.

**No entra:** abrirlo desde el teléfono (D-7); los procesos fuera de trun y el icono de la barra de menús (H3), y editar perfiles desde el navegador (se hace en
`config.toml` o `.trun.toml`).

## Reglas

Abrirlo:

- **R-1** `trun panel` lo abre en el navegador de este equipo, y solo lo abre una persona: con un agente o sin
  terminal devuelve 2. Solo escucha aquí (`127.0.0.1`), y sin la sesión que crea esa orden no enseña ni cambia nada:
  dice que se abra con ella. La llave no queda en la dirección ni en el historial del navegador, ni llega a otras webs
  locales; con trun parado, tampoco al programa que coja su puerto. La sesión dura 30 días, aguanta los reinicios de trun
  y se cierra en Ajustes; caben 20, y la más antigua deja sitio. Si el puerto está ocupado, se dice por quién.
- **R-2** Todo lo que usa, letras incluidas, va dentro de trun: no pide nada a internet.
- **R-3** Se abra en el equipo que se abra, enseña y maneja lo de todos los conectados. Un trabajo es del equipo que
  lo lanzó, que guarda su salida, y se nombra por equipo y número, también en la API: el 12 de la Mac no es el 12 de
  NucBox. Los demás guardan un resumen de cada trabajo terminado, sin la salida: de un equipo sin conexión solo falta
  lo posterior al corte («Falta lo lanzado desde Mac mini desde las 15:21») y ver sus salidas, y se dice.
- **R-23** Un equipo se reconoce por su clave, no por su nombre: al cambiárselo, su historial sigue siendo suyo, y
  quien use después el nombre libre no lo hereda. Lo que ya había en el historial es de este equipo. Al desvincular
  uno, los demás conservan sus resúmenes, y él borra los de ellos.

Ahora:

- **R-4** Arriba, cuántos trabajos hay en marcha y cuántos núcleos quedan libres. Debajo, cada equipo con una barrita
  por núcleo: del color del proyecto que lo usa, gris si está libre, un punto si es para ti y una raya si ahora no se puede usar. Con cada uno, su red o
  desde cuándo no responde. Libre es lo que ahora puede recibir un trabajo: un equipo que no recibe no pinta grises ni
  cuenta, y dice por qué: «CPU al 92 %», «No se usa», «Otra versión» o «Poco disco».
- **R-5** «En marcha» y «En cola» llevan proyecto, qué se ejecuta (pytest, build…; el comando entero, al pasar el ratón), equipo y
  tiempo; si espera, el motivo (0003 R-7); y si está copiando el
  código o instalando, eso en lugar del equipo. Se cancela con un segundo clic en la misma fila, y mientras para dice
  «Cancelando…». Pulsar una fila, en cualquier sitio, abre el trabajo.
- **R-6** «Pausar» para la cola de todos los equipos: lo que está en marcha termina y no entra nada más hasta «Reanudar». No sale en la
  bienvenida, con un solo equipo y sin trabajos.
- **R-7** Sin trabajos se dice que está todo libre y cómo lanzar uno; sin otros equipos, se invita a vincular.

Un trabajo y el historial:

- **R-8** Un trabajo enseña el resultado en una frase; qué falla, con su fichero y línea si trun sabe leer ese runner
  y, si no, el final de la salida; la salida (en directo si sigue en marcha, con buscador y descarga); el recorrido
  con el tiempo de cada fase y por qué fue a ese equipo; y el comando pedido y el ejecutado. Si se relanzó o se
  repitió, también se dice.
- **R-9** «Relanzar» lo lanza otra vez en su equipo de origen, desde la misma carpeta, con el código de ahora, las
  mismas opciones y el entorno del terminal de ese equipo (0003 R-17). Un script pide un segundo clic, porque
  repetiría lo que haga. El botón está apagado, y dice por qué, si ese equipo no está conectado, si la carpeta ya no
  existe, si el sistema no deja leerla (en Mac, Documentos o Escritorio sin permiso para trun, y dice dónde darlo) o
  si el comando llevaba un secreto, que trun guarda tapado. Mientras el trabajo está en marcha o en cola, en su lugar
  sale «Cancelar».
- **R-10** El historial enseña cuántos trabajos van hoy y cuántos con fallos, la línea de tiempo por equipo (1, 6 o 24
  horas), lo que más CPU gasta en 7 días y cuántos hizo cada equipo. Debajo de la línea de tiempo, los trabajos
  terminados, del más nuevo al más viejo, con «Solo los que fallan», hasta donde se guarde su salida. Hoy es desde las
  00:00 de este equipo, por hora de fin. Con fallos son los fallidos, los que agotaron su tiempo y los scripts
  cortados; no los cancelados. Lo que no llegó a empezar no cuenta como trabajo. Cada uno cuenta una vez, para el
  equipo que lo terminó. Un fallo se distingue por el borde, no solo por el color.
- **R-11** El color solo significa proyecto; el rojo, que algo falló o que un botón borra o corta algo. Cada proyecto (0003 R-28) tiene el mismo
  color en todas las pantallas y en todos los equipos. Hay 8 colores, los 4 de las láminas y otros 4 de la misma
  familia, que se dan por orden de llegada; el color es un dato del grupo, como el orden, y si al juntarse dos equipos
  se repite uno, lo conserva el proyecto del grupo que ya existía y el otro toma uno libre; al noveno proyecto, el del
  que lleve más tiempo sin usarse. Una carpeta sin git ni `.trun.toml` va en gris, como «sin proyecto». Siempre con el
  nombre al lado.

Equipos:

- **R-12** La lista se ordena con flechas, se elige «En mi orden» o «Al más libre», y cada equipo tiene su interruptor «Usar».
- **R-13** Un equipo enseña y deja cambiar los núcleos para trun y su nombre; su CPU de la última hora; las dos redes, cuál se usa y su
  tiempo; qué proyectos puede hacer, y si no, por qué, con «Volver a probar»; versión, arranque, memoria y disco. Desde ahí
  se desvincula (0002 R-16).
- **R-14** Vincular en el panel hace lo mismo que `trun link`, con el mismo código: elegir, un solo «sí», el progreso
  de cada equipo y qué hacer con el que falle o con el que pida aceptarlo allí (0002 R-26). A un equipo sin trun se le
  da la línea para instalarlo; en Windows, por ahora, «Llega después».

Ajustes:

- **R-15** Se cambian los dos límites de CPU, cuántos a la vez por proyecto, la pausa entre trabajos, cuánto ceden el
  paso y la limpieza. Solo esos ajustes valen para todos los equipos; los puertos, los perfiles y los núcleos son de
  cada uno. Se aplican al momento, sin reiniciar. Los dos límites de CPU son un solo ajuste: si se cambian en dos
  equipos sin conexión entre ellos, queda la pareja entera de uno. Cada uno se guarda solo al salir del campo o con
  Intro, y lo dice. Un valor imposible dice cuál es el problema y no se guarda; la limpieza va de 1 a 365 días. Bajar
  esos días borra salidas en todos los equipos, así que pide un segundo clic que dice cuántas y nombra los equipos sin
  conexión, que lo harán al volver. La pausa de la cola sigue puesta aunque se reinicie trun. Qué ajustes quedan al
  vincular lo dice la 0002 (R-9).
- **R-24** `trun config set` y editar `config.toml` a mano cuentan como un cambio más y también llegan a todos, pero
  solo si el fichero es válido. Con errores, vacío o borrado no cambia nada en ningún equipo, tampoco al reiniciar:
  trun guarda aparte la última configuración válida, la usan el servicio, los comandos y el aviso para agentes, y se
  dice qué está mal. Un ajuste que falte en el fichero no es un cambio: sigue el que había. Tampoco lo es lo que el
  fichero ya decía: si trun no lo ha podido escribir, vale lo del grupo y no vuelve lo de antes al reiniciar, y
  `trun config get` da el valor que se usa.
- **R-25** Ningún equipo borra salidas ni copias por una bajada de la limpieza que no haya confirmado una persona,
  venga de donde venga: el panel, `trun config set`, el fichero, vincularse a un grupo que guarda menos o volver tras
  estar apagado. Hasta entonces sigue limpiando con los días que tenía, también si se reinicia, y Ajustes lo enseña
  como pendiente, con cuántas se borrarían en cada equipo. Se confirma cada ajuste por separado, y solo para los
  equipos que estaban entonces en el grupo: a quien entra después, sale y vuelve, o pierde sus datos, se le pregunta otra
  vez.
- **R-16** «Poner en todos» instala el aviso de Claude Code en los equipos conectados, en cada carpeta de Claude Code
  que use ese equipo (`~/.claude` y la de `CLAUDE_CONFIG_DIR` de su terminal), con copia de seguridad y sin tocar
  otros avisos, y dice en cuántos equipos y carpetas está. Un equipo sin Claude Code no se toca ni cuenta. Se quita
  desde el mismo sitio. «Copiar el texto» da el de los demás agentes.

Siempre:

- **R-17** Lo que cambia se ve en menos de 1 s sin recargar. Si trun se para, se dice, se reintenta cada 2 s y vuelve
  solo. Vale con cualquier número de pestañas abiertas.
- **R-18** Los avisos salen arriba, de uno en uno, el más grave primero, y dicen cuántos quedan detrás: recién
  vinculado, otro equipo pide vincularse, te han desvinculado, `config.toml` tiene un error, equipo caído a mitad de un trabajo, otra versión,
  ningún otro responde, va por Tailscale en la misma wifi, y se para al cerrar la sesión. Cada uno con lo que se puede
  hacer y con «Cerrar»: cerrado, no vuelve por el mismo hecho, y los que dependen de un estado se van solos al
  arreglarse.
- **R-19** Claro u oscuro según el sistema. Funciona desde 390 px de ancho, entero con el teclado, con contraste 4,5:1 y sin movimiento
  si el sistema lo pide.
- **R-20** El logo es la «t» con la pieza suelta. En la pestaña del navegador, la pieza va del color del proyecto que
  empezó el último, gris si no hay nada en marcha y roja sin conexión.
- **R-21** Vincular, aceptar, «No he sido yo», desvincular, salir del grupo, actualizar otro equipo, poner o quitar el aviso
  de Claude Code, borrar copias en otro equipo, cerrar avisos y confirmar que se borren salidas solo se aceptan con la sesión del
  navegador (R-1) o de una persona en un terminal, nunca con el token local que usan los programas: con él, 403.
- **R-22** Una salida muy larga enseña sus últimas 5.000 líneas y deja descargarla entera; el buscador mira en toda. Para enseñarla se
  leen sus últimos 8 MB: con líneas larguísimas pueden ser menos de 5.000. En directo, si algo se corta se vuelve a pedir sola: nunca
  se queda a medias como si hubiera acabado, tampoco al reiniciarse trun. Lo que se abre con trun parado se ve en cuanto vuelve.

Estados que no tienen lámina. Cada uno se enseña a la persona, en captura, antes de cerrar la spec:

| Pantalla | Estado | Qué dice |
|---|---|---|
| Ahora | sin trabajos | «Todo libre.» «N núcleos esperando trabajo.», y la orden para lanzar uno |
| Ahora | en pausa | «La cola está en pausa.», cuántos esperan y «Reanudar» |
| Ahora | copiando o instalando | «Copiando el código a NucBox K12» o «Instalando dependencias en NucBox K12» |
| Historial | vacío | «Todavía no hay trabajos.», y la orden para lanzar uno |
| Un trabajo | en marcha | «Lleva 1 m 12 s en NucBox K12.», con la salida en directo |
| Un trabajo | en cola | «Espera a web-next@precios.», su sitio en la cola y «Saldrá aquí en cuanto empiece.» |
| Un trabajo | correcto | «Pasan 413 tests.» |
| Un trabajo | build o script correcto | «Terminó bien en 7 m 40 s.» |
| Un trabajo | falló y trun no lee ese runner | «Falló con el código 2.», y el final de la salida en lugar de «Qué falla»; si es corta, solo la salida |
| Un trabajo | agotó su tiempo | «Se paró a los 10 minutos.», y de dónde sale ese máximo |
| Un trabajo | cancelado | «Cancelado desde MacBook Air.» |
| Un trabajo | no llegó a empezar | «No llegó a empezar.», y a qué esperaba |
| Un trabajo | su salida no está | «La salida está en Mac mini, sin conexión.» o «La salida se borró por la limpieza.» |
| Un trabajo | sin tests | «No se ejecutó ningún test.» «Revisa el filtro o la ruta.» |
| Un trabajo | se cortó o sin comprobar | lo que dice 0003 (R-25 y R-29) |
| Un equipo | sin conexión | desde cuándo, y lo último que se sabe |
| Un equipo | este | sin «Desvincular»; en su lugar, «Salir del grupo» |
| Un equipo | un proyecto marcado | «Allí fallan 3 tests y aquí pasa» o «Le falta flutter», con «Volver a probar» |
| Un equipo | desvincular con trabajos en marcha | los nombra antes de confirmar |
| Ajustes | bajar la limpieza | «Se borrarán 214 salidas en 3 equipos.», con «Borrar» y «No»; si no hay ninguna tan antigua, «Guardar» y «No» |
| Ajustes | limpieza pendiente de confirmar | «Se ha pedido guardar menos tiempo: las salidas 1 día. Ahora se guardan las salidas 7 días. Se borrarían 214 salidas.», con «Borrar» y «No»; con varios equipos, lo de cada uno en su línea |
| Ajustes | `config.toml` con errores | la línea que está mal, y que siguen los ajustes anteriores |
| Un trabajo | en marcha, y su equipo se va | «No hay conexión con NucBox K12.» «No se sabe cómo sigue este trabajo.», sin botones; vuelve solo |
| Un trabajo | se abre con trun parado | «Ahora no se puede ver.» «Se verá en cuanto vuelva trun.» |
| Vincular | esperando a que lo acepten | «Acéptalo en ese equipo, porque no se instaló desde este» |
| Todas | sin sesión | «Abre el panel desde trun.», y la orden |
| Todas | trun está parado | «No hay conexión con trun», y la pieza en rojo; desaparece solo |
| Todas | versión clara | la de «Ahora», aplicada a las demás |

## Criterios de aceptación

- **CA-1** Dado el panel abierto en la Mac, cuando un trabajo lanzado en otro equipo empieza, espera o termina,
  entonces se ve en menos de 1 s sin recargar; también con ocho pestañas abiertas en trabajos en marcha, y en la
  última se puede cancelar.
- **CA-2** Dada una petición sin sesión ni token, entonces 401 y ningún dato; con el token, cada acción de R-21 da
  403; un código usado o de más de 30 s no abre sesión; otro servidor local abierto en el mismo navegador no recibe la
  llave, y ninguna petición la lleva en la dirección; y desde otro equipo de la red, no hay conexión al 7878.
- **CA-3** Dado el panel sin internet, entonces se ve igual, con sus letras. Lo único que lleva fuera son dos
  enlaces de Tailscale: para descargarlo y para aprobar un equipo en su consola.
- **CA-4** Dados cuatro equipos con trabajos de tres proyectos, uno de ellos con la CPU por encima de su límite,
  entonces las barritas de cada uno suman sus núcleos, los colores coinciden con las filas y son los mismos en los
  cuatro equipos, aunque dos los hubieran repartido por su cuenta antes de vincularse, el frenado dice por qué y no
  cuenta, y el número de libres es la suma de los grises.
- **CA-5** Dado un trabajo en marcha en otro equipo, cuando lo cancelo aquí, entonces termina allí en menos de 12 s y quien lo lanzó
  recibe su código.
- **CA-6** Dado «Pausar», entonces no entra ningún trabajo en ningún equipo y los que estaban terminan; `trun status`
  lo dice en todos, también después de reiniciar uno.
- **CA-7** Dado un orden nuevo puesto aquí, entonces lo tienen todos y el siguiente trabajo lo sigue, se lance donde se lance.
- **CA-8** Dado un trabajo con dos tests fallidos, entonces salen los dos con su fichero y línea, se copian y la salida se descarga
  entera.
- **CA-9** Dado un trabajo cuya carpeta ya no existe, o cuyo comando llevaba un secreto, entonces «Relanzar» está
  apagado y dice por qué; y un script pide un segundo clic.
- **CA-10** Dados dos equipos sin vincular, cuando lo hago desde el panel, entonces quedan igual que con `trun link`.
- **CA-11** Dado un valor imposible en Ajustes, entonces se dice y no se guarda; y uno válido, puesto en el panel, con
  `trun config set` o a mano en `config.toml`, cambia la admisión en todos los conectados sin reiniciar, también si
  los dos límites cambian a la vez o en dos equipos sin conexión. Con un `config.toml` vacío o con una errata, ningún
  equipo cambia nada ni borra nada, y se avisa; también si se borra el fichero o se reinicia trun con la errata
  puesta.
- **CA-12** Dado un equipo con dos carpetas de Claude Code y otros avisos, cuando pulso «Poner en todos», entonces
  queda uno solo de trun en cada una, los demás intactos y una copia de seguridad; en un equipo sin Claude Code no se
  crea nada; y quitarlo lo deja como estaba.
- **CA-13** Dado el panel abierto, cuando `trund` se para, entonces lo dice; y cuando vuelve, desaparece solo y la
  sesión sigue valiendo.
- **CA-14** Dada cada pantalla a 390 y a 1280 px, en claro y en oscuro, entonces nada se sale, todo se alcanza con el
  teclado, el contraste es 4,5:1 o más y coincide con su lámina o con la tabla de estados, y la persona ha visto las
  capturas de lo que no tenía lámina.
- **CA-15** Dado el panel vacío (sin trabajos, sin otros equipos, sin historial), entonces cada pantalla dice qué hacer.
- **CA-16** Dado un equipo sin conexión, entonces Ahora, Historial y Equipos dicen qué falta de él, y las cifras
  anteriores al corte no cambian.
- **CA-17** Dado un nombre de proyecto, de rama o una salida con HTML dentro, entonces se ve como texto y no se ejecuta.
- **CA-18** Dado un trabajo con el número 12 en dos equipos, cuando cancelo o abro uno, entonces el otro no se toca; y
  «hoy» cuenta cada trabajo una vez, también los que se lanzan en uno y corren en otro.
- **CA-19** Dados dos avisos, cuando cierro el primero, entonces sale el segundo, y el primero no vuelve.
- **CA-20** Dado un test corto que falló hace horas, entonces lo encuentro en el historial con el teclado en menos de
  cinco pasos.
- **CA-21** Dada una salida de 200 MB, entonces la pantalla se abre en menos de 2 s y la descarga está entera.
- **CA-22** Dado un equipo con trabajos hechos, cuando le cambio el nombre y otro toma el antiguo, entonces cada uno
  conserva los suyos; también los de un historial anterior a esta versión.
- **CA-23** Dada la limpieza en 7 días, cuando escribo 14 pasando por el 1, entonces no se borra nada; y al ponerla en
  3, solo tras el segundo clic, que dice cuántas salidas. Y dado un equipo con salidas de 90 días, cuando entra en un
  grupo que guarda 7, o un agente baja la limpieza y trun se reinicia, entonces no se borra ninguna hasta confirmarlo.
- **CA-24** Dado un `flutter test` y un build que fallan, entonces el trabajo dice el código y enseña el final de la
  salida.

## Diseño

- `internal/panel`: la API de 7.3 y los ficheros del panel embebidos (`embed`), servidos por `trund`. HTML, CSS y JavaScript sin
  dependencias ni paso de compilación; un módulo por pantalla. Los avisos en vivo, por SSE.
- La llave: `trun panel` abre la dirección con un código de un solo uso, detrás de `#`, que caduca en 30 s. La página lo cambia
  por una llave que guarda en el almacén de esa dirección y puerto y manda en una cabecera, sin cookies: una cookie de
  `127.0.0.1` llegaría a cualquier otro servidor local, en cualquier puerto. Los cambios en vivo se leen con `fetch`, no con
  `EventSource`, que no admite cabeceras. Cada descarga usa un código de un solo uso que caduca en 30 s. Todas las pestañas
  comparten una sola conexión (`SharedWorker`), por la que llega también la salida en directo: el navegador abre como mucho 6
  a la vez con una misma dirección. En `~/.trun/sesiones.json` (0600) queda solo su
  huella. Se comprueban además `Host` y `Origin`, y la página solo puede ejecutar su propio código (`Content-Security-Policy`).
- Los datos de otros equipos llegan por la conexión de la 0002: cada uno manda sus cambios a los demás. Los resúmenes de R-3 se
  mandan al terminar cada trabajo, se ponen al día al volver la conexión y se guardan en el historial con la clave del equipo de
  origen y la del que ejecutó; antes solo había un nombre, así que lo anterior se asigna a este equipo.
- `config.Cargar` devolvía los valores de fábrica ante un fichero roto, y el servicio limpia nada más
  arrancar. Pasa a guardar la última configuración válida en `~/.trun/config.valida.toml` y a partir de ella;
  la limpieza lleva los días en uso y los pendientes de confirmar. `~/.trun/config.leida.json` recuerda los ajustes comunes que decía
  el fichero: solo lo que ya no diga lo mismo lo ha cambiado alguien. Los límites de CPU se validan y se mandan juntos.
- Un cambio del panel y la lectura de `config.toml` van en fila, y dos trun que lo escriben a la vez se esperan. trund contesta
  que ha guardado el final de un trabajo; si no llega a decirlo, lo apunta quien lo lanzó.
- «Que no se note»: «Automático» es `auto`; «Siempre lo más discreto», `background` en Mac y el peso más bajo de CPU en Linux; «A toda
  potencia», `none`. Cada sistema traduce a lo suyo (`mac_politica`, `linux_politica`).
- `internal/instalar` da todas las carpetas de Claude Code (`carpetasClaude`), leídas del entorno del terminal y no del servicio.
- `internal/grupo` (0002) reparte los ajustes; cada equipo los escribe en su `config.toml` con `config.Fijar`, que ya aplica en
  caliente. Los núcleos para trun son de cada equipo y no se reparten.
- Letras Host Grotesk y JetBrains Mono, las dos con licencia abierta (OFL), con su texto de licencia al lado.
- Colores y medidas: los de las láminas, como variables de CSS en un solo fichero.

## Plan de pruebas

Las del navegador (`e2e/navegador*_test.go`) abren las pantallas en un Chrome de verdad; sin ninguno instalado, se
saltan. `TRUN_SCREENSHOTS=carpeta` deja una imagen de cada una.

| CA | Prueba |
|---|---|
| CA-1 | `e2e/panel_test.go::TestPanelEnVivo` y `TestNavegadorEnVivo`, con ocho pestañas |
| CA-2 | `e2e/panel_test.go::TestPanelEntrar`, `TestNavegadorEntrar`, `TestNavegadorPuertoAjeno`, y `TestLlaves` en `internal/panel/panel_test.go` |
| CA-3 | `internal/panel/panel_test.go::TestPantallasSinNadaDeFuera`, y `TestNavegadorPantallas`, que mira cada petición |
| CA-4 | `e2e/navegador_test.go::TestNavegadorPantallas`, y `TestColores` en `internal/grupo` |
| CA-5 | `e2e/panel_test.go::TestPanelEnVivo` |
| CA-6, CA-7 | `e2e/panel_test.go::TestPanelPausaYOrden` |
| CA-8, CA-24 | `e2e/panel_test.go::TestPanelResultado` |
| CA-9 | `e2e/panel_test.go::TestPanelRelanzar`, `TestPanelReinicio`, `TestPanelSigueTrasReinicio`, `TestPanelCortadoAlParar`, `TestNavegadorSalida`, `TestEnDirecto`, y los dos clics en `TestNavegadorEnVivo` |
| CA-10, CA-19 | `e2e/panel_test.go::TestPanelVincular`, `TestNavegadorVincular`, y manual: con los dos equipos |
| CA-11, CA-23 | `e2e/panel_test.go::TestPanelAjustes`, `TestPanelConfirmacionVieja`, `TestPanelConfigBorrado`, `TestPanelConfigDeOtraForma`, `TestConfirmar` y `TestConfirmarSinConexion` en `internal/grupo`, y los clics en `TestNavegadorTeclado` y `TestNavegadorUso`; al azar, `TestAzarLimpieza`, y con errata, sin memoria o a la vez, `TestPanelErrataYSinMemoria` y `TestPanelAjustesALaVez` |
| CA-12 | `e2e/panel_test.go::TestPanelAvisoClaude` |
| CA-13 | `e2e/panel_test.go::TestPanelVuelve` y `TestNavegadorEnVivo` |
| CA-14 | `e2e/navegador_test.go::TestNavegadorPantallas`, `TestNavegadorEstados`, `TestNavegadorMasEstados`, `TestNavegadorSinSuEquipo` y `TestNavegadorUso`; las láminas y las capturas, manual |
| CA-15 | `e2e/navegador_test.go::TestNavegadorTeclado` |
| CA-16 | `e2e/panel_test.go::TestPanelSinConexion`, y las pantallas de un equipo caído en `TestNavegadorPantallas` |
| CA-17 | `e2e/navegador_test.go::TestNavegadorPantallas` y `TestPantallasSinNadaDeFuera` |
| CA-18 | `e2e/panel_test.go::TestPanelEnVivo` |
| CA-20 | `e2e/navegador_test.go::TestNavegadorTeclado` |
| CA-21 | `e2e/panel_test.go::TestPanelSalidaEnorme` |
| CA-22 | `internal/historial/historial_test.go` y `TestPanelSinConexion` |

## Impacto

- **La sesión** separa a la persona de un agente despistado; no frena a un programa malicioso que ya corra con tu usuario.
- **Quién ve qué:** la salida de los trabajos de un equipo se ve desde todos los vinculados.
- **Puerto 7878** en `127.0.0.1`, solo para este equipo.
- **Peso:** las letras y las pantallas añaden menos de 1 MB al programa.
- **Documentación:** `docs/SPEC.md` 1.4 (7.3 y sección 8) y `AGENTS.md`.

## Preguntas abiertas

Ninguna: las dudas están en «Decisiones», para verlas juntas en el informe.

## Decisiones

- **D-1** (la persona) ¿Consola o aplicación visual? → Las dos en este bloque, con la misma lógica.
  - Por qué: «Igual la visual tiene que ir. En este bloque tiene que ir perfectamente».
  - Otras opciones: B) la consola ahora y el panel después, que era la propuesta y se descarta.
- **D-2** (la persona) ¿Qué estilo? → El de las láminas aprobadas: sin tarjetas, un color por proyecto, claro y oscuro, y el logo nuevo.
  - Por qué: «un poco más minimalista y moderno»; al verlo, «Me parece perfecto, me parece genial».
  - Otras opciones: B) la maqueta de noviembre.
- **D-3** (al escribirla, delicada) ¿Qué se ve desde cada equipo? → Lo de todos, también la salida de sus trabajos (R-3).
  - Por qué: todos son tuyos, y así da igual dónde lo abras.
  - Otras opciones: B) cada panel, solo lo de su equipo.
- **D-4** (al escribirla) ¿«Pausar» para uno o para todos? → Para todos; para uno está «Usar» (R-6).
  - Por qué: el orden y los ajustes también valen para todos.
  - Otras opciones: B) solo el equipo donde se pulsa.
- **D-5** (al escribirla, delicada) ¿Puede el panel poner el aviso de Claude Code en otros equipos? → Sí, solo al pulsarlo, con copia de seguridad (R-16).
  - Por qué: así los agentes de todos piden turno. Cambia un fichero de Claude Code en cada equipo.
  - Otras opciones: B) hacerlo a mano en cada uno con `trun setup`.
- **D-6** (al escribirla) ¿Navegador o aplicación de escritorio? → Navegador.
  - Por qué: es igual en todos los sistemas y va dentro del mismo programa.
  - Otras opciones: B) una aplicación por sistema.
- **D-7** (ronda 1, delicada) ¿Se abre desde el teléfono? → Todavía no: las láminas estrechas son para una ventana pequeña en el ordenador.
  - Por qué: solo escucha en el propio equipo, y abrirlo a la red es otra decisión de seguridad.
  - Otras opciones: B) poder abrirlo desde el teléfono por Tailscale, con su propio permiso: se puede añadir después.
- **D-8** (ronda 1) ¿Dónde se encuentra un trabajo ya terminado? → En una lista en Historial, con «Solo los que fallan». Añade algo a una lámina aprobada.
  - Por qué: en 24 horas, un test de 30 segundos es una raya que no se ve ni se puede pulsar.
  - Otras opciones: B) dejar solo la línea de tiempo.
- **D-9** (ronda 1, delicada) ¿Qué pasa al relanzar? → Corre en su equipo de origen con el entorno de su terminal; un script pide confirmar (R-9).
  - Por qué: repetir un script puede repetir lo que hizo.
  - Otras opciones: B) solo copiar el comando.
- **D-10** (ronda 1, delicada) ¿En qué carpetas de Claude Code se pone el aviso? → En todas las que use cada equipo (R-16).
  - Por qué: en esta Mac se trabaja con `~/.claude-work`; en `~/.claude` no serviría de nada.
  - Otras opciones: B) solo en la carpeta de siempre.
- **D-11** (ronda 2, delicada) ¿Hay que pulsar «Guardar» en Ajustes? → No: se guarda solo al salir del campo. Menos bajar los días de limpieza, que borra salidas y pide confirmarlo (R-15).
  - Por qué: es un paso menos, y todo lo demás se deshace igual de fácil.
  - Otras opciones: B) un botón «Guardar».
- **D-12** (ronda 2, delicada) ¿Qué saben los demás de un equipo apagado? → Un resumen de cada trabajo que terminó: comando, proyecto, resultado y tiempo; la salida, no (R-3).
  - Por qué: así las cifras del día no cambian al apagar uno.
  - Otras opciones: B) no guardar nada y decir que falta todo lo suyo.
- **D-13** (ronda 2, delicada) ¿Y si `config.toml` tiene una errata? → No cambia nada en ningún equipo, y se avisa (R-24).
  - Por qué: hoy volverían los valores de fábrica, y la limpieza borraría salidas en todos.
  - Otras opciones: B) que lo editado a mano valga solo en ese equipo.
- **D-14** (al escribirla) ¿Puede un agente cambiar los ajustes de todos? → Sí, con `trun config set`, menos lo que borra datos (R-21, R-24).
  - Por qué: se ve en el panel y se deshace.
  - Otras opciones: B) que también sea solo de una persona.
- **D-15** (ronda 3, delicada) ¿Quién puede hacer que se borren salidas antiguas? → Solo una persona, y vale para todos los equipos de ese momento y para esa bajada, no para otra posterior, aunque sea a los mismos días (R-25).
  - Por qué: es lo único de Ajustes que no se puede deshacer.
  - Otras opciones: B) avisar en el «sí» de vincular, que no cubre los demás caminos.
- **D-16** (al programar) ¿Quién ha pedido guardar menos días? → No se dice: «Se ha pedido guardar…».
  - Por qué: puede venir de un agente, del fichero o de otro equipo, y trun no sabe quién editó el fichero.
  - Otras opciones: B) decir «Un agente», que a veces sería falso.
- **D-17** (al programar) ¿Qué hace «No» con una limpieza pendiente? → Vuelve a los días que había, en todos los equipos.
  - Por qué: si no, el aviso seguiría ahí para siempre.
  - Otras opciones: B) esconder el aviso y dejarla pendiente.
- **D-18** (al programar) ¿Qué enseña Ahora con un solo equipo y sin trabajos? → La lámina «Primera vez», con sus barritas y la orden para lanzar.
  - Por qué: trun ya sirve con un solo equipo, y así se ve.
  - Otras opciones: B) solo los tres pasos para vincular.
- **D-19** (al programar) ¿Dónde se cierra la sesión del navegador? → En Ajustes, en «Este navegador».
  - Por qué: la sesión dura 30 días, y en un equipo prestado hay que poder cerrarla.
  - Otras opciones: B) esperar a que caduque.
- **D-20** (al programar) Si un equipo se cae con varios trabajos, ¿qué enlace lleva el aviso? → El historial, y dice cuáles se relanzan solos.
  - Por qué: con un enlace a uno solo, los demás no se ven.
  - Otras opciones: B) un aviso por trabajo.

- **D-21** (al programar) ¿Cómo se instala trun en otro equipo si ya hay alguno que vincular? → Con «Instalar trun en otro equipo», siempre en Vincular.
  - Por qué: con la lista llena no había por dónde llegar a la línea que se pega.
  - Otras opciones: B) solo con la lista vacía.
- **D-22** (al programar) ¿Se comprueba con criptografía que quien contesta es trun antes de darle la llave? → No: se mira que sea su página.
  - Por qué: evita dársela a otro servidor que coja el puerto. Uno hecho a propósito podría leerla del navegador igual, con cualquier diseño: comparte dirección.
  - Otras opciones: B) un reto y su respuesta en cada conexión.
- **D-23** (al programar) ¿Y si `config.toml` está escrito de una forma que trun no sabe cambiar? → El cambio vale en todos y el fichero se queda igual (R-24).
  - Por qué: rechazarlo dejaba a ese equipo sin poder volver a un valor que su fichero ya decía.
  - Otras opciones: B) no dejar cambiarlo desde el panel; C) reescribir el fichero entero, y perder sus comentarios.

## Solución

- `internal/daemon` junta lo que sabe de todos: `foto.go` (el estado que se ve), `resumenes.go` (los trabajos terminados que se
  mandan los equipos), `consulta.go` (preguntar o pedir algo a otro equipo), `salida.go`, `avisos.go` y `dias.go` (la limpieza en
  uso y la pendiente).
- `internal/panel` es solo la puerta: `sesion.go` (quién entra), `api.go` y `equipos.go` (las rutas), `envivo.go` (los cambios, en una
  conexión por navegador). `daemon` no lo conoce: se engancha con `daemon.Panel`.
- `internal/panel/web` son las pantallas, un módulo cada una sobre `base.js`, que pinta sin dependencias y nunca convierte un
  texto en HTML. `trabajador.js` es la conexión que comparten las pestañas.
- `internal/config` traduce los errores del fichero a «línea 15: el valor de cpu_high no vale», sin repetir el valor, que podría ser un
  secreto, y guarda la última configuración válida.

## Resultado

Programada, sin cerrar. Pasan la puerta y, en el Ubuntu, las mismas pruebas, con Chrome en los dos. Falta que la persona
dé por buenas las capturas (CA-14), y lo del arnés que cuenta la 0002.

## Registro del ciclo

| Fecha | Fase | Resultado |
|---|---|---|
| 2026-12-25 | análisis | No hay panel ni API; el servicio ya tiene los datos por su socket. El diseño aprobado cambia la sección 8 entera |
| 2026-12-25 | especificación | La persona aprueba el diseño: «Me parece perfecto, me parece genial. Sí, completo, avante». 21 reglas y 17 criterios, sacados de las 23 láminas. Sale de la 0002 |
| 2026-12-25 | ronda 1 | 4 graves y 6 importantes, todos aceptados, y 5 de los 6 menores. Graves: dos trabajos con el mismo número en equipos distintos; un equipo recién instalado podía borrar los ajustes de los demás; un agente podía saltarse «solo una persona» con el token; y «Relanzar» podía ejecutar un comando con el secreto tapado o repetir un script. Quedan 22 reglas y 21 criterios. Cambian cinco láminas: Historial, Avisos, Vinculando, Instalar y Primera vez. Hace falta otra ronda por lo grave |
| 2026-12-25 | ronda 2 | 2 graves y 4 importantes, todos aceptados, y los dos choques con otros documentos. Graves: con un equipo apagado, el historial perdía todo lo suyo y no lo decía; y una errata en `config.toml` podía borrar los ajustes y las salidas de todos los equipos. La sesión deja de usar cookies. Quedan 24 reglas y 24 criterios. Hace falta una tercera por lo grave |
| 2026-12-25 | ronda 3 | 2 graves y 2 importantes, todos aceptados. Graves: con una errata en `config.toml`, un reinicio habría borrado salidas; y vincularse a un grupo que guarda menos días, también. Quedan 25 reglas y 24 criterios. Es la última ronda: estos arreglos no los ha leído un revisor nuevo |
| 2026-12-25 | aprobación | «si tienes el ok», en respuesta a «¿Me das el OK para programar estas tres especificaciones, y para copiar trun a tu Ubuntu por SSH y ejecutar allí sus pruebas?», tras ver el resumen con las decisiones más delicadas |
| 2026-12-25 | desarrollo | Programada, con D-16 a D-20. Mirando las pantallas en el navegador se corrigen, entre otras cosas, desbordes en el recorrido, los errores de `config.toml` en inglés y sin su línea, nombres de equipo con una mayúscula inventada y un rojo con poco contraste |
| 2026-12-25 | pruebas | Cada criterio con su prueba, también en un Chrome de verdad: 14 pantallas y 9 estados, anchas y estrechas, sin nada que se salga, con el contraste medido y todo al alcance del tabulador |
| 2026-12-25 | revisión, vuelta 1 | Cuatro revisores (código, spec, pantallas y documentación). Todo arreglado y con prueba. Graves, 4: una confirmación antigua dejaba borrar salidas más tarde; confirmar un ajuste confirmaba otro que no se había visto; y con `config.toml` borrado, cualquier cambio devolvía a todos los ajustes de fábrica. Importantes: la salida en directo se quedaba parada al abrir o recargar, en blanco con una ráfaga y a medias tras un corte; «Cancelar» se volvía «Relanzar» bajo el cursor; lo relanzado moría al reiniciar trund; un trabajo que atravesaba un reinicio quedaba «cancelado» en los demás; y un `config.toml` con claves con punto se estropeaba. Con las pruebas nuevas salen dos más: al vincular no se decía que hay que aceptarlo en el otro equipo, y un aviso falso de «otra versión» al conectar. De ahí, D-21 y D-22. Otros casos: `grep -rn "ConfirmarLimpieza(" internal` → 2 usos, los dos con los días vistos; `grep -rn "DePartida()" internal` → 3 usos, ninguno con los de fábrica; `grep -rn "io.Copy(" internal/panel` → 2, 1 más arreglado (seguir por la API); `grep -rn "Setsid: true" internal` → 5, solo el de relanzar escribía a trund; `grep -rnE "vivo\.\w+ = " internal/panel/web` → 6, todos en `app.js`, en orden; `grep -rn "key: 'si'" internal/panel/web` → 1, sin otra pregunta en su sitio |
| 2026-12-25 | revisión, vuelta 2 | Un revisor nuevo del código: 1 grave, 3 importantes y 5 menores, comprobados y arreglados, cada uno con su prueba, que falla con el código de antes. Grave: lo confirmado en un equipo sin conexión valía para otro que hubiera entrado mientras, y le borraba salidas. Importantes: tras reiniciar trun, la salida en directo se daba por acabada; subir los días de un ajuste confirmaba la bajada pendiente del otro; y un `config.toml` que trun no sabe cambiar devolvía a todos los ajustes viejos al reiniciar. Menores: el aviso de limpieza no se iba con un equipo apagado; un cambio rechazado se guardaba; una errata podía dejar el fichero peor; lo que acababa con trun parado constaba como cancelado; y a quien pedía a la vez una actualización no se le contestaba. Otros casos: `grep -rnF 'Confirmada(' internal` → 5, todos con el equipo por el que se pregunta; `grep -rnF 'red.Ajustar(' internal` → 3, y solo uno mandaba lo del fichero sin mirar si había cambiado; `grep -rnF 'T: "done"' internal` → 5, 1 tras haber corrido, el que se perdía; `grep -rnE "^ +cambia(\(|:)" internal/panel/web` → 6, 4 más arreglados: Historial, un equipo, Ajustes y Vincular, si se abrían con trun parado, no se ponían al día al volver |
| 2026-12-25 | revisión, vuelta 3 | Otro revisor nuevo, solo de lo cambiado: 1 grave, 3 importantes y 6 menores; arreglados todos menos uno, con prueba. Grave: quien perdía los datos de su grupo y se volvía a vincular podía borrar salidas sin que se le preguntara. Era la tercera vez en R-25: ahora hay historias al azar (`TestAzarLimpieza`), que encontraron otro camino y fallan sin cada parte del arreglo. Importantes: corregir una errata devolvía a todos los ajustes viejos si trun no recordaba qué decía el fichero; dos cambios a la vez perdían uno; y un script cortado al pararse trund constaba como cancelado. Menores: una actualización pedida dos veces, los ajustes perdidos con errata y sin grupo, D-23, un campo con días sin guardar y el foco en otra pregunta. Con las pruebas nuevas salen tres más: un cambio del panel podía volver atrás, la pregunta de los días salía dos veces y decía «Guardado» sin estarlo. Sin arreglar: de dos bajadas confirmadas en dos equipos sin conexión, vale una y la otra se vuelve a preguntar. Otros casos: `grep -rnF 'red.Ajustar(' internal` → 3, los tres en fila ahora; `grep -rn 'FijarVarios(' internal` → 3, por donde pasa toda escritura. Es la última: estos arreglos no los ha leído un revisor nuevo |
| 2026-12-25 | puerta | `harness gate feature` en verde, con las pruebas del panel en Chrome; las mismas en el Ubuntu, y sin carreras de datos |
