# 0002 · Vincular tus equipos con tu cuenta y conectarlos por la wifi antes que por Tailscale

**Estado:** en desarrollo
**Pedido por:** Joaquín, en la conversación · **Fecha:** 2026-12-25 · **Rama:** `feat/link-devices`

Es una de tres que se aprueban juntas: esta, [0003](0003-trabajos-en-otros-equipos.md) (los trabajos corren en los otros
equipos) y [0004](0004-panel.md) (el panel).

## Análisis

Lo pedido, con sus palabras: «que utilice tailscale en caso de que no esté la conexión local […] pero si ambos estamos
conectados a la misma wifi, que utilice la conexión de la wifi local para la transferencia de cosas, para evitar salida
de datos»; «creo que estaría súper bien tener la CLI también propia nuestra»; «tengo la aplicación aquí, tengo la
aplicación allá, con mi cuenta, la relaciono y listo»; y, al ver el primer diseño, «la aplicación debe abstraerse del
sistema operativo […] la idea sería poder linkear 2, 3, 4 dispositivos, Mac, Windows, de todo».

**Lo que hay hoy.** El núcleo local (H1) funciona en un solo equipo. No hay nada de red: ni conexión entre equipos ni
cuentas. `[[maquina]]` se lee de `config.toml`
(`internal/config/config.go:49`) y solo lo usa `trun doctor`, para probar SSH (`internal/instalar/doctor.go:65`). trun no se
ha ejecutado nunca en Linux ni se ha registrado de verdad como servicio (`docs/resultados/h1.md`).

**Comprobado el 2026-12-25:**

- La Mac y el Ubuntu están en la misma wifi y en la misma cuenta de Tailscale. `tailscale status --json` da en cada uno la
  lista de los demás, con su dueño, su sistema y si están en línea; `tailscale whois <ip>` dice de quién es una conexión
  que llega. Con eso basta para saber qué equipos son tuyos, sin servidor propio.
- En la misma wifi, Tailscale suele ir directo por ella; si no lo logra, pasa por sus repetidores de internet. Ese es el
  caso que hay que evitar, y por eso trun se conecta él mismo por la wifi.
- Por SSH, que era el plan anterior, cada sistema se activa de una forma, Windows no lo trae activado, y en el Ubuntu
  Tailscale SSH pide confirmar en el navegador cada cierto tiempo. Con una conexión propia nada de eso aparece.
- El servicio del Ubuntu se para al cerrar la sesión (`Linger=no`).
- El puerto 7879 está libre en la Mac, y su cortafuegos está apagado.

## Alcance

**Entra:** instalar trun en otro equipo con una línea, `trun link` y `trun unlink` para los equipos que se quiera, la
conexión propia entre ellos, la elección de red, poner al día un equipo con otra versión y `trun` a secas como menú.

**No entra:** qué trabajo va a cada equipo y cómo se copia el código (0003); las pantallas (0004); equipos sin Tailscale o
de otra persona; Windows, que se programa justo después (D-9).

## Reglas

Instalar en otro equipo:

- **R-1** Un equipo con trun da una línea para instalarlo en otro, que vale con `curl` o con `wget`: `(curl -fsSL U ||
  wget -qO- U) | sh`, con U = `http://<su dirección de Tailscale>:7879/instalar`. Solo la sirve por Tailscale y a equipos de la misma cuenta. Deja `trun`
  en `~/.local/bin` y su servicio arrancando solo, sin el aviso para agentes y sin administrador; se niega como root.
  Si se corta, no deja nada a medias. No sustituye una versión más nueva ni toca la configuración que ya hubiera. Si
  esa carpeta no está en el PATH, da la línea que falta.
- **R-2** El equipo instalado puede a su vez instalar otros: cada uno guarda el programa de todos los sistemas que
  trun admite. Los deja la compilación en el primero, R-1 en los demás, y R-13 los renueva. En un sistema que no
  admite (hoy, Windows), la línea lo dice y no deja nada.
- **R-3** En Linux se activa que el servicio siga vivo sin sesión abierta. Si el sistema pide administrador para eso, la
  instalación termina igual, da la orden, y `trun doctor` y el panel lo recuerdan.

Vincular:

- **R-4** `trun link` enseña los equipos de tu cuenta de Tailscale con su estado: en tu misma wifi, por Tailscale, todavía no
  tiene trun, apagado, ya vinculado, no contesta, con un trun demasiado viejo, o no acepta y hay que vincularlo desde él. Se marcan los que se quiera y se confirma una vez. No salen los de otro dueño, los
  etiquetados (no tienen dueño) ni los teléfonos.
- **R-5** Si falta Tailscale o no tiene sesión, se dice el paso que falta y no se cambia nada.
- **R-6** Antes del «sí» se dice qué se permite: ejecutar trabajos y copiarse el código unos de otros. Vincular y
  desvincular solo lo hace una persona, en un terminal o en el panel; con un agente o sin terminal, trun devuelve 2 y dice
  que lo haga ella.
- **R-7** El primer contacto con un equipo de fuera del grupo es siempre por Tailscale. El que recibe pregunta a su
  propio Tailscale de quién es la conexión y rechaza la que no sea de su misma cuenta; ahí se intercambian las claves.
  Nadie entra en un grupo por la wifi sin que lo presente un equipo que ya está en él (R-9).
- **R-26** El que recibe acepta sin preguntar solo al equipo desde el que se instaló, mientras no se haya vinculado
  con nadie. A cualquier otro de la cuenta le hace falta un «sí» de una persona en el que recibe: en su panel o en su
  siguiente `trun` en un terminal. El que pide lo dice («Acéptalo en ese equipo») y espera 5 minutos.
- **R-8** Cada equipo crea al instalarse una clave propia de trun, que no sale de él y solo lee su dueño. Desde que se
  vinculan, todo va cifrado y los dos comprueban la clave del otro en cada conexión, por cualquier red. A una clave
  desconocida se le corta el saludo sin darle ningún dato de trun; a una dada de baja solo se le dice que ya no está.
  Aparte de eso, el puerto solo atiende R-1 y R-7.
- **R-9** Se vincula una vez y todos se conocen: el nuevo entra en el grupo con todos los que ya estaban, y ellos lo
  aceptan por la palabra del que ya conocían, por cualquier red. Uno que esté apagado se entera al volver. Si el nuevo
  ya tenía otros vinculados, entran también. Mandan los ajustes y el orden del grupo que ya existe. Si ninguno tenía
  grupo, los del que haya cambiado alguno; si los dos o ninguno, los del equipo desde el que se vincula. Los que
  entran van detrás, en su propio orden. Antes del «sí» se nombran todos los que entran y de quién son los ajustes que
  quedan. Al juntar dos grupos no entra quien uno de los dos lados tenga desvinculado, y se dice. Cada equipo guarda el orden y los ajustes que tenía antes de entrar.
- **R-10** Todo equipo que entra en un grupo sin haberlo iniciado avisa, en su panel y en el siguiente `trun` en un
  terminal, de quién lo vinculó, con «No he sido yo». Ese botón separa los dos lados que unió esa vinculación, haya
  habido otras antes o después: cada equipo se queda con los de su lado y con los que ese lado haya vinculado después,
  sin los desvinculados desde entonces, y los del otro lado quedan dados de baja en él. Solo los que entraron por ella
  recuperan su orden y sus ajustes de antes. El que lo pulsa no acepta más vinculaciones hasta que alguien vincule
  desde él, y al que lo intente se le dice. El aviso sigue hasta que una persona lo cierra.
- **R-11** Cada equipo se vincula por su cuenta: si uno falla, los demás se quedan, y el que falla no deja nada a medias. Se
  dice por qué y qué hacer: no tiene trun, está apagado, no contesta (cortafuegos o política de Tailscale) o su versión
  es demasiado vieja. Cancelar deja vinculados los que ya habían terminado.
- **R-12** Al terminar, el servicio de cada equipo (no la consola) prueba la conexión de verdad y enseña por qué red
  va y cuánto tarda. Si están en la misma wifi y aun así va por Tailscale, es un aviso con la causa probable: el
  permiso «Red local» de macOS, el cortafuegos del otro o una wifi que aísla a sus equipos. Misma wifi es el mismo
  rango de direcciones y el mismo router; si no se sabe, no se afirma ni se avisa.
- **R-13** Si dos equipos llevan versiones distintas de trun, no se mandan trabajos y se avisa; el grupo (altas,
  bajas, orden y ajustes) se sigue poniendo al día. «Actualizarlo» en el panel, o repetir `trun link`, pone al día al
  más viejo desde el más nuevo, con los programas de R-2, cuando acabe lo que tenga en marcha. Nunca al revés, y nunca
  solo.
- **R-14** Cada equipo sale con su nombre de Tailscale y se puede cambiar; el nombre vale en todos. No se repite: al
  que entra con uno ya usado se le añade un número («PC 2»), y al cambiarlo a mano por uno usado, se dice y no se
  guarda. `--host` lo acepta sin distinguir mayúsculas.
- **R-15** Si un equipo se reinstala y pierde su clave, volver a vincularlo sustituye al anterior y conserva su nombre y su
  sitio en el orden.

Desvincular:

- **R-16** `trun unlink <equipo>` lo quita de todos, con confirmación. Si tiene trabajos en marcha, los nombra; al
  confirmar se cortan y se aplica la 0003 (R-24 y R-25). Ofrece borrar las copias de tu código que tiene; si no se
  marca, se quedan. Con el nombre de este mismo equipo es «Salir del grupo»: se queda solo, con sus ajustes, y
  recuerda a los demás lo justo para decírselo cuando los vea.
- **R-17** Un equipo desvinculado es rechazado por cualquier red, también si intenta reanudar una conexión anterior, y
  las que tenía abiertas se cortan al desvincularlo. La baja gana a cualquier otro cambio de ese equipo hecho en otro
  sitio; solo la supera una vinculación posterior, confirmada por una persona, y esa siempre funciona. Un equipo del
  grupo que no se haya enterado todavía lo sigue aceptando hasta que hable con otro que sí.
- **R-28** Si un equipo del grupo no reconoce a este (perdió su lista, o se deshizo mientras no estaba), no se reintenta sin
  fin ni se borra nada: sale «no conoce a este equipo» y que se vuelva a vincular.
- **R-27** Al volver, uno que estaba apagado se entera de qué pasó y hace solo lo que toca: si lo han desvinculado,
  vacía su lista, borra las copias si se pidió y lo avisa; si se deshizo una vinculación, se queda con los de su lado
  (R-10); si otro se fue, quita solo a ese.

Elegir la red:

- **R-18** trun escucha en un solo puerto, el 7879 (`[network] port`, el mismo en todos). Sin nada vinculado, solo en la
  dirección de Tailscale; si Tailscale aún no está listo, espera y escucha cuando aparezca. Con equipos vinculados, en
  todas las redes. Si está ocupado, `trun doctor` y el panel dicen por quién.
- **R-19** Las direcciones se descubren solas: cada equipo anuncia las suyas y se añade su nombre `.local`. Nadie escribe una IP,
  y que cambie no rompe nada.
- **R-20** Se prueban a la vez la wifi y Tailscale. Si la wifi abre como mucho 500 ms después, se la espera hasta 2 s para
  comprobar la clave, y se usa. Tailscale, solo si la wifi no responde.
- **R-21** Yendo por Tailscale, la wifi se vuelve a probar cada 30 s y al cambiar de red, y se pasa a ella en cuanto responda.
  Un trabajo en marcha no cambia de red.
- **R-22** Basta con que uno de los dos pueda abrir la conexión para que funcione en los dos sentidos.
- **R-23** Los equipos se saludan cada 5 s. Con 15 s de silencio, el equipo queda «Sin conexión desde las hh:mm»; vuelve solo.
- **R-24** `trun status`, `trun top` y el resumen de cada trabajo dicen por qué red va: `wifi local` o `Tailscale`. El
  detalle del equipo dice además si Tailscale va directo o por internet.

Menú:

- **R-25** `trun` a secas, en un terminal y sin un agente, enseña el estado y un menú: ver en vivo, vincular equipos, cambiar el
  orden, pausar o reanudar, abrir el panel y salir. Con un agente o sin terminal, la ayuda y 2, como hasta ahora.

## Criterios de aceptación

- **CA-1** Dados la Mac con trun y el Ubuntu sin él, cuando pego la línea en el Ubuntu, ejecuto `trun link` en la Mac
  y confirmo, entonces en menos de 5 minutos están vinculados y la prueba de R-12 dice red y tiempo, sin haber escrito
  ninguna IP ni contraseña ni confirmado nada más en el Ubuntu. Con la 0003, `trun --host <ubuntu> hostname` desde un
  proyecto responde con su nombre.
- **CA-2** Dados los dos en la misma wifi, cuando se copian 50 MB, entonces van por la dirección local y los contadores de la
  interfaz de Tailscale no suben más de 1 MB.
- **CA-3** Dado un equipo vinculado, cuando la wifi deja de responder, entonces la siguiente conexión va por Tailscale sin tocar
  nada; y cuando vuelve, antes de 40 s se usa otra vez.
- **CA-4** Dado un impostor en la dirección local de un equipo, con otra clave, entonces se rechaza y no recibe nada;
  y un desconocido que llama por la wifi no recibe ningún dato de trun: ni nombre, ni versión, ni equipos.
- **CA-5** Dada una petición de vincular que llega por la wifi, de otra cuenta o de un equipo etiquetado, entonces se rechaza y no
  queda rastro en la lista.
- **CA-6** Dados tres equipos A, B y C, cuando desde A vinculo B y luego C, entonces B y C se conocen sin hacer nada en ellos; y
  si B estaba apagado, lo sabe en menos de 15 s desde que vuelve.
- **CA-7** Dados dos grupos de dos equipos con ajustes distintos y un nombre repetido, cuando vinculo uno de cada,
  entonces la pantalla nombra a los cuatro y dice de quién son los ajustes antes del «sí»; y quedan los cuatro juntos,
  con esos ajustes, el orden de R-9 y nombres distintos.
- **CA-8** Dado un equipo recién vinculado, cuando pulso «No he sido yo», entonces desaparece de todos, los demás
  siguen juntos y rechaza otra vinculación hasta que se haga desde él. Con dos grupos de dos, también si uno está
  apagado, cada grupo vuelve a como estaba, con sus ajustes, y nadie conserva acceso al otro; y uno desvinculado
  entretanto no vuelve a entrar. Y si B vinculó a D después, cuando en B deshago la de A, entonces B y D siguen
  juntos, A no entra en ninguno de los dos y conserva a los que ya tenía.
- **CA-9** Dados tres equipos marcados y uno que no contesta, cuando vinculo, entonces dos quedan funcionando, el tercero dice
  qué hacer y no queda en ninguna lista.
- **CA-10** Dado `trun` sin argumentos, en un terminal abre el menú; sin terminal, o con un agente, devuelve 2 con la
  ayuda. En esos dos casos `trun link` y `trun unlink` devuelven 2 sin cambiar nada; y por la API, con el token local
  y sin la sesión del panel, 403.
- **CA-11** Dado un equipo sin Tailscale o sin sesión, cuando ejecuto `trun link`, entonces dice el paso que falta y no cambia
  nada.
- **CA-12** Dados dos equipos en la misma wifi y el servicio de uno sin permiso para salir a la red local, entonces se
  conectan por la wifi abriendo el otro; y si ninguno puede, van por Tailscale y el resumen dice la causa probable.
  Con el mismo rango y otro router, no se dice que estén en la misma wifi.
- **CA-13** Dadas dos versiones distintas, entonces no se mandan trabajos y se avisa; y al actualizar, el viejo queda con la
  nueva sin cortar lo que tenía en marcha.
- **CA-14** Dado un equipo apagado, cuando lo desvinculo, entonces desaparece de los demás; y al encenderse se le
  rechaza, también si guardaba una sesión cifrada anterior, vacía su lista y lo dice. Una conexión que tuviera abierta
  se corta. Después se puede volver a vincular.
- **CA-15** Dado el Ubuntu vinculado, cuando lo reinicio y nadie inicia sesión, entonces vuelve a salir conectado
  solo.
- **CA-16** Dado un equipo con trun, cuando se pide `/instalar` por la wifi o desde otra cuenta, entonces no se sirve;
  y como root, en un sistema sin programa o cortando la descarga a la mitad, lo dice y no deja ficheros.
- **CA-17** Dado un equipo que se reinstala, cuando lo vuelvo a vincular, entonces no sale dos veces y conserva nombre y orden.
- **CA-18** Dado un equipo sin nada vinculado, entonces el puerto 7879 solo escucha en la dirección de Tailscale.
- **CA-19** Dado un equipo vinculado, cuando lanzo un trabajo por la wifi y otro por Tailscale, entonces `trun status` y el
  resumen dicen la red de cada uno.
- **CA-20** Dado un equipo de la cuenta que no es desde el que se instaló, cuando pide vincularse, entonces no entra
  hasta que alguien lo acepta en el que recibe; y sin respuesta en 5 minutos, no queda nada.
- **CA-21** Dados dos equipos con una hora de diferencia en el reloj y sin conexión entre ellos, cuando en uno cambio
  el orden y en el otro vinculo un tercero, entonces al volver se conservan los dos cambios en todos.
- **CA-22** Dado un equipo con trabajos en marcha y copias de código, cuando lo desvinculo, entonces se nombran antes;
  y las copias se borran solo si lo marqué.
- **CA-23** Dado un equipo que deja de contestar, entonces a los 15 s sale «Sin conexión desde las hh:mm»; y al
  volver, desaparece solo.
- **CA-24** Dado el puerto 7879 ocupado por otro programa, entonces `trun doctor` dice cuál, y los trabajos de aquí
  siguen funcionando.
- **CA-25** Dados tres equipos y dos de ellos sin conexión entre sí, cuando uno desvincula al tercero y el otro le
  cambia el nombre dos veces, entonces al volver el tercero sigue fuera en todos. Y una baja antigua no echa a un
  equipo que se vuelve a vincular.
- **CA-26** Dado un equipo que sale del grupo con los demás apagados, entonces al volver lo quitan y siguen juntos.
- **CA-27** Dado un equipo recién instalado con los ajustes de fábrica y otro con los suyos cambiados, cuando vinculo
  desde el nuevo, entonces quedan los del otro.

## Diseño

- `internal/red`: equipos de la cuenta (`tailscale status` y `whois`, con `--json`), direcciones locales y elección de red.
  La elección es una función pura sobre intentos de conexión, como `internal/plan`.
- `internal/canal`: la conexión propia. TLS 1.3 de la biblioteca estándar con un certificado Ed25519 por equipo y la clave del
  otro fijada; nada de autoridades. La clave se comprueba en `VerifyConnection`, que Go ejecuta también al reanudar, y los
  tiques de sesión se desactivan: con `VerifyPeerCertificate` un equipo dado de baja podía volver a entrar (comprobado). Por pareja hay una conexión de control, con mensajes JSON por
  línea, y una por trabajo (con su copia). Si uno no puede marcar, pide por el control que marque el otro (R-22). El primer byte
  distingue TLS del instalador (HTTP), y este solo se atiende si `whois` dice que es de la cuenta.
- `internal/grupo`: `~/.trun/grupo.json` (0600) con los equipos, sus claves, sus nombres, el orden y los ajustes que
  comparten. Se junta dato a dato (cada equipo, el orden, la pausa, el color de cada proyecto, cada ajuste, y los dos límites de CPU como uno solo) con un contador que sube en cada cambio, no
  con la hora; a igualdad, decide la clave del equipo. Si un equipo está o no en el grupo es un dato aparte de su nombre y de
  «Usar»: una baja gana a otro cambio y solo la supera un alta confirmada después. Al juntar dos grupos, todo lo que enseña
  la pantalla de confirmación se apunta como cambio nuevo, por encima de los contadores de los dos, que no son comparables.
  La respuesta a una clave dada de baja lleva el motivo: desvinculado, vinculación deshecha o salida (R-27). Cada
  vinculación se recuerda como la unión de dos equipos: al deshacer una se quita esa unión y quedan dos lados, sin restaurar
  ninguna foto; al dar de baja a uno, los que él unía siguen unidos entre sí. El orden y los ajustes de antes de entrar se
  guardan en `~/.trun/grupo.antes.json`.
- `internal/vincular`: los pasos de R-4 a R-17, sin terminal ni HTTP. Los usan la CLI y el panel.
- `internal/instalar`: el guion de `/instalar`. `internal/programas`: los programas por sistema en `~/.trun/bin/`, con la
  versión de cada uno. Un `Makefile` nuevo compila Mac (arm64) y Linux (amd64 y arm64), con número de versión y fecha del
  commit (o la hora, si hay cambios sin commitear), y `make install` los deja ahí. El guion lleva la clave pública
  del equipo que lo sirve: así sabe el nuevo a quién aceptar sin preguntar (R-26).
- `internal/cli/menu.go`: flechas y marcas sobre `golang.org/x/term`, que ya se usa. Ninguna dependencia nueva.
- El router se reconoce por su dirección física: `scutil` en Mac y `/proc/net/arp` en Linux (comprobados los dos). Los
  equipos se la dicen, también en el primer contacto; si no se sabe, solo se afirma «en tu misma wifi» cuando Tailscale
  ya va directo por una dirección local.
- `tailscale` se busca en el PATH y, en Mac, también dentro de la aplicación.
- `config.toml` pierde `[[maquina]]` y gana `[network] port`; `trun doctor` deja de probar SSH y rsync. `trun peer` no llega a
  existir.

## Plan de pruebas

CA-2, CA-3, CA-13 y CA-19 se prueban aquí con la prueba de conexión de R-12 y se cierran con trabajos de verdad en la 0003.

| CA | Prueba |
|---|---|
| CA-1 | manual: la Mac y el Ubuntu de verdad, cronometrado |
| CA-2 | manual: contadores de la interfaz de Tailscale antes y después |
| CA-3 | `internal/red/red_test.go` y `e2e/equipos_test.go`; y manual: apagar la wifi del Ubuntu |
| CA-4 | `internal/canal/canal_test.go` |
| CA-5 | `internal/vincular/vincular_test.go`, con un `whois` de prueba |
| CA-6 | `internal/vincular/vincular_test.go` y `e2e/equipos_test.go`, con tres `trund` en puertos distintos; y `internal/grupo/azar_test.go`, con cambios al azar entre varios |
| CA-7 | `internal/grupo/grupo_test.go` |
| CA-8 | `internal/vincular/vincular_test.go`, `internal/vincular/bajas_test.go`, `internal/grupo/grupo_test.go` y `e2e/equipos_test.go` |
| CA-9 | `internal/vincular/vincular_test.go` y `internal/vincular/bajas_test.go` |
| CA-10 | `e2e/equipos_test.go` y `e2e/bajas_test.go`; la parte de la API, en la 0004 |
| CA-11 | `internal/vincular/vincular_test.go` |
| CA-12 | `internal/vincular/bajas_test.go`, `internal/red/red_test.go`, `e2e/equipos_test.go` y manual: con los dos equipos |
| CA-13 | `e2e/equipos_test.go` y `e2e/bajas_test.go` |
| CA-14 | `internal/vincular/bajas_test.go` e `internal/canal/canal_test.go` |
| CA-15 | manual: reiniciar el Ubuntu, avisando antes |
| CA-16 | `e2e/instalar_test.go` |
| CA-17 | `internal/grupo/grupo_test.go` |
| CA-18 | `e2e/equipos_test.go` |
| CA-19 | `e2e/equipos_test.go`, `e2e/remoto_test.go` y manual: con los dos equipos |
| CA-20 | `internal/vincular/vincular_test.go`, `internal/vincular/bajas_test.go` y `e2e/bajas_test.go` |
| CA-21 | `internal/grupo/grupo_test.go` |
| CA-22 | `e2e/bajas_test.go` |
| CA-23 | `e2e/equipos_test.go` |
| CA-24 | `e2e/equipos_test.go` |
| CA-25 | `internal/grupo/grupo_test.go` |
| CA-26 | `internal/vincular/vincular_test.go` y `internal/vincular/bajas_test.go` |
| CA-27 | `internal/grupo/grupo_test.go` |

## Impacto

- **Seguridad:** un equipo vinculado puede ejecutar órdenes en los demás con tu usuario; es lo que hace falta para mandarle
  trabajos. Se abre un puerto nuevo en cada equipo, que sin una clave vinculada no da nada (R-8).
- **Lo que R-6 no puede evitar:** que solo lo haga una persona es un freno contra descuidos de un agente, no una barrera contra
  un programa malicioso que ya corra con tu usuario.
- **Servicio:** `trund` queda instalado y arrancando solo en todos los equipos.
- **Agentes de los otros equipos:** no quedan obligados a usar trun hasta que se pulse «Poner en todos» (0004) o se ejecute
  allí `trun setup`.
- **Documentación:** `docs/SPEC.md` 1.4, un ADR del canal propio, `AGENTS.md`, `CLAUDE.md` (hoy dice «por SSH») y un README con la instalación.

## Preguntas abiertas

Ninguna: las dudas están en «Decisiones», para verlas juntas en el informe.

## Decisiones

- **D-1** (al escribirla, delicada) ¿Qué es «mi cuenta»? → La de Tailscale, que ya tienes en los dos equipos (R-4, R-7).
  - Por qué: identifica tus equipos sin crear otra cuenta, sin servidor y sin coste.
  - Otras opciones: B) una cuenta propia de trun, que exige montar y mantener un servidor; C) un código de un solo uso, sin cuenta.
- **D-2** (la persona, delicada) ¿Cómo hablan los equipos? → Por una conexión propia de trun, cifrada, con una clave por equipo y un puerto nuevo; ya no por SSH (R-8, R-18).
  - Por qué: así da igual el sistema, y desaparecen contraseñas, líneas de claves y confirmaciones. Aprobado: «Me parece perfecto, me parece genial. Sí, completo, avante».
  - Otras opciones: B) seguir por SSH, que hay que activar a mano en cada sistema.
- **D-3** (ronda 4, delicada) ¿Hay que aceptar también en el otro equipo? → No, si se instaló desde el que vincula, que es lo normal; a cualquier otro, sí (R-26).
  - Por qué: «con mi cuenta, la relaciono y listo», sin que cualquier programa de cualquier equipo de tu cuenta pueda entrar en los demás sin que nadie lo vea.
  - Otras opciones: B) aceptar siempre sin preguntar, solo con el aviso; C) preguntar siempre.
- **D-4** (la persona) ¿Cuántos equipos? → Los que quieras; se vincula una vez y todos se conocen (R-9). Se prueba con hasta 8 (RNF-23).
  - Por qué: «el límite que yo pueda linkear».
  - Otras opciones: B) por parejas, repitiendo la vinculación en cada una.
- **D-5** (al escribirla) ¿Cómo llega trun al otro equipo? → Con una línea que pegas allí, que da uno de los tuyos por Tailscale (R-1). Hay que tener Tailscale allí antes.
  - Por qué: sin SSH nadie puede copiarlo desde fuera, y así no hace falta publicarlo en internet.
  - Otras opciones: B) publicarlo en GitHub o en una web y descargarlo de ahí.
- **D-6** (al escribirla, delicada) ¿Quién puede vincular? → Solo una persona, en un terminal o en el panel, nunca un agente (R-6).
  - Por qué: vincular abre acceso entre tus equipos.
  - Otras opciones: B) permitirlo a un agente con una opción.
- **D-7** (al escribirla, delicada) ¿Qué queda en un equipo desvinculado? → Pierde el acceso siempre; las copias de tu código se borran solo si lo marcas (R-16).
  - Por qué: borrar archivos en otro equipo no se hace sin preguntar.
  - Otras opciones: B) borrarlas siempre.
- **D-8** (al escribirla) ¿Y si llevan versiones distintas de trun? → No se mandan trabajos y se avisa; se actualiza con un clic (R-13).
  - Por qué: evita fallos raros entre versiones, y nada se instala solo.
  - Otras opciones: B) actualizar sin preguntar; C) un botón para actualizarlos todos a la vez.
- **D-9** (al escribirla) ¿Cuándo llega Windows? → Se programa justo después de Mac y Linux, cuando haya un Windows donde probarlo. La conexión y las pantallas ya lo contemplan.
  - Por qué: arrancar, limitar y terminar procesos allí es código distinto que no se puede dar por bueno sin ejecutarlo.
  - Otras opciones: B) los tres a la vez; C) en Windows, solo dentro de WSL.
- **D-10** (al escribirla) ¿Y un equipo sin Tailscale? → No se puede vincular; una vez vinculado, por la wifi funciona aunque Tailscale esté apagado.
  - Por qué: es lo que prueba que el equipo es tuyo.
  - Otras opciones: B) un código de un solo uso para esos equipos, que se puede añadir después.
- **D-11** (ronda 4, delicada) ¿Qué deshace «No he sido yo»? → La vinculación entera, también si juntó dos grupos (R-10).
  - Por qué: si no, un equipo tuyo seguiría vinculado con quien no debe.
  - Otras opciones: B) no permitir juntar grupos.
- **D-12** (ronda 4) ¿Y si se cambian cosas en dos equipos sin conexión entre ellos? → Se conservan los dos cambios; si es el mismo ajuste, el que más veces se haya cambiado, sin mirar el reloj (diseño de `internal/grupo`).
  - Por qué: los relojes de dos equipos nunca van iguales, y un alta no se puede perder.
  - Otras opciones: B) mirar la hora y avisar si difieren.
- **D-13** (ronda 5, delicada) Al vincular, ¿qué ajustes quedan? → Los del grupo que ya existe; si no hay grupo, los del equipo que tenga alguno cambiado; en la duda, los del equipo desde el que vinculas. Se dice antes (R-9).
  - Por qué: que un equipo recién instalado no borre los ajustes de los demás.
  - Otras opciones: B) preguntar cada diferencia.
- **D-14** (al escribirla, delicada) ¿En qué redes escucha? → En todas, cuando ya hay algo vinculado; a quien no tenga clave no le dice nada (R-8, R-18).
  - Por qué: así funciona en casa, en la oficina o por cable sin configurar nada.
  - Otras opciones: B) solo en las redes donde haya otro equipo tuyo.
- **D-15** (al escribirla, delicada) ¿Quién puede quitar a quién? → Cualquiera de tus equipos a cualquier otro (R-16).
  - Por qué: sirve para echar uno perdido o robado desde el que tengas a mano.
  - Otras opciones: B) que haya que confirmarlo también allí.
- **D-16** (ronda 5, delicada) ¿Qué gana si uno desvincula a un equipo y otro, sin conexión, le cambia algo? → La baja, siempre (R-17).
  - Por qué: si no, un equipo robado podría recuperar el acceso él solo.
  - Otras opciones: B) que el equipo tenga que estrenar clave para volver.
- **D-17** (al escribirla) Un trabajo que empezó por Tailscale, ¿pasa a la wifi si vuelve? → No: termina por donde empezó; el siguiente ya va por la wifi (R-21).
  - Por qué: cambiar a mitad puede cortar el trabajo.
  - Otras opciones: B) pasar la salida a la wifi en marcha.
- **D-18** (al programar) ¿Y si `config.toml` se cambia con trun parado? → Vale como un cambio hecho en ese equipo al arrancar, y llega a los demás.
  - Por qué: si no, al volver a hablar con el grupo se perdería en silencio lo que acabas de escribir.
  - Otras opciones: B) que manden siempre los del grupo.
- **D-19** (al programar, delicada) ¿Y si se juntan dos grupos y uno tenía desvinculado a un equipo del otro? → Ese no entra, y se dice antes del «sí» (R-9).
  - Por qué: juntar grupos no puede devolver el acceso a quien echaste.
  - Otras opciones: B) que entre, por estar en el otro grupo.
- **D-20** (al programar) ¿Qué pasa con un equipo que ha perdido su lista y al que los demás siguen llamando? → Se dice «no conoce a este equipo» y se vuelve a vincular a mano (R-28).
  - Por qué: aceptarlo solo sería dejar entrar a cualquiera que pierda la lista.
  - Otras opciones: B) volver a presentarlo sin preguntar.

## Solución

Como en «Diseño». Lo que no se ve en él:

- El control vive en `internal/vincular/control.go`: cada equipo marca a los demás y, si se cruzan dos conexiones, los dos
  se quedan con la misma (la wifi antes que Tailscale y, si no, la que marcó el de clave menor).
- Al vincular, el que inicia guarda la unión y espera el «ok» del otro; si no llega, la deshace. Si el otro sí la había
  guardado, se entera al hablar con él: no queda nada a medias sin necesidad de un tercero.
- `trund` lee el grupo antes de atender a nadie y habla con Tailscale después: arrancar sigue tardando lo mismo.
- La marca «lo pide una persona» la pone la consola tras comprobar que hay terminal y ningún agente; `trund` rechaza sin
  ella vincular, contestar, deshacer, desvincular, actualizar y lo que borra o cambia algo en otros (`soloPersona`).
- `scripts/test-on.sh` compila aquí las pruebas y las ejecuta en otro equipo por SSH, sin instalar nada en él.

- El que se va cuenta antes lo que sabe del grupo, y en el primer contacto se manda el documento entero: así una baja no
  depende de que siga encendido quien la hizo.
- En Linux, el programa no resuelve nombres `.local` (va sin cgo): allí valen las direcciones que anuncia el otro equipo.
- **Límite conocido:** un equipo desvinculado cuyo programa se haya modificado a propósito podría volver a hablar con otro
  del grupo que todavía no se haya enterado de la baja, hasta que se entere (R-17). Con el programa normal no pasa.

Al probar en Linux por primera vez apareció un fallo del H1: el `systemd` reciente cambia los `$` del comando. Arreglado
en `internal/sistema/sistema.go`, con su prueba (`TestCommandUntouched`).

## Resultado

Programada, sin cerrar. Las pruebas automáticas y `harness gate feature` pasan en el Mac, y las mismas pruebas en el Ubuntu.
Entre los dos equipos de verdad, en carpetas temporales, se ha comprobado la instalación con una línea, la vinculación y que los datos van
por la wifi (CA-2).

Falta, a mano y con trun instalado en los dos: CA-1 cronometrado con el servicio puesto, CA-3 (apagar la wifi del Ubuntu),
CA-12 con el permiso «Red local» de macOS y CA-15 (reiniciar el Ubuntu). Falta también que el arnés reconozca las pruebas de Go
(`_test.go`): hasta entonces, `specs check` no deja pasar de «en desarrollo».

## Registro del ciclo

| Fecha | Fase | Resultado |
|---|---|---|
| 2026-12-25 | análisis | Los dos equipos ya comparten wifi y cuenta de Tailscale; los dos aceptan SSH por la wifi; falta una clave autorizada |
| 2026-12-25 | especificación | 19 reglas y 11 criterios; 5 decisiones tomadas al escribirla |
| 2026-12-25 | ronda 1 | 3 graves, 6 importantes y 1 menor, todos aceptados: primera entrada, confirmación de Tailscale, PATH del Ubuntu, permiso de red local, paso de wifi a Tailscale, orden con la ejecución remota, deshacer, versiones y requisitos afectados. Quedan 22 reglas y 14 criterios |
| 2026-12-25 | ronda 2 | 1 grave (sin salida si el otro equipo no deja entrar) y 7 importantes, todos aceptados. Quedan 22 reglas y 21 criterios. Hace falta otra ronda porque lo grave cambió R-4 y la primera entrada |
| 2026-12-25 | ronda 3 | 2 graves (trabajos en el otro equipo sin el código; línea pegada inútil con Tailscale SSH) y 3 importantes, todos aceptados. Quedan 24 reglas y 24 criterios. Es la última ronda: estos arreglos no los ha leído un revisor nuevo |
| 2026-12-25 | especificación | La persona da por buenas las decisiones («Ahora me parece perfecto»; vio en el chat 10 de las 15) y cambia D-4: «Igual la visual tiene que ir. En este bloque tiene que ir perfectamente». El panel entra aquí. Quedan 29 reglas y 30 criterios |
| 2026-12-25 | especificación | Falta su OK al diseño de las pantallas antes de programar: «tienes que darme la parte visual de un diseño de cómo quedaría […] antes como parte de la aprobación» |
| 2026-12-25 | especificación | Diseño de las pantallas dibujado y entregado: [página «Para aprobar»](https://claude.ai/artifact/RwNqUz4MYHJyUAUVxHtYQZ). 20 láminas: panel, trabajo, equipo, ajustes, vincular paso a paso y sus fallos, consola y móvil. Falta su OK; lo que cambie respecto a la sección 8 del SPEC se escribe allí al aprobarlo |
| 2026-12-25 | especificación | Cambio de alcance pedido por la persona al ver el primer diseño: varios equipos iguales, orden elegido, cualquier sistema y tests en los otros equipos (D-17 a D-20). Además, «un poco más minimalista y moderno» y un logo más trabajado. Rediseño entregado en la misma página: 23 láminas. Las reglas, los criterios y `docs/SPEC.md` se reescriben, y se revisan de nuevo, cuando confirme el diseño y D-18 y D-20; hasta entonces mandan estas decisiones sobre las reglas de arriba |
| 2026-12-25 | especificación | La persona aprueba el diseño de las pantallas y la conexión propia: «Me parece perfecto, me parece genial. Sí, completo, avante». Se le había dicho que con ese OK se reescribía la especificación y se le enseñaba un resumen antes de programar. Reescrita entera y separada en tres (0002, 0003 y 0004): las rondas 1 a 3 leyeron la versión anterior, por SSH, así que hace falta otra. Quedan aquí 25 reglas y 19 criterios |
| 2026-12-25 | ronda 4 | Primera lectura de la versión nueva: 4 graves y 6 importantes, todos aceptados. Graves: un equipo dado de baja podía volver reanudando su sesión; «No he sido yo» no deshacía la unión de dos grupos; con relojes distintos se perdían altas; y cualquier programa de la cuenta podía vincularse sin que nadie lo viera. Quedan 26 reglas y 24 criterios. Hace falta otra ronda, porque lo grave cambió R-7 a R-10 |
| 2026-12-25 | ronda 5 | 2 graves y 3 importantes, todos aceptados. Graves: una baja podía perder contra otro cambio, y el equipo echado volvía a entrar; y al deshacer una vinculación, un equipo podía quedarse sin los suyos. Quedan 27 reglas y 27 criterios |
| 2026-12-25 | ronda 6 | 1 grave, aceptado: con otras vinculaciones antes o después, «No he sido yo» dejaba dentro al equipo indebido o separaba a uno legítimo. Quedan 27 reglas y 27 criterios. Es la tercera de esta versión y la última: este arreglo no lo ha leído un revisor nuevo |
| 2026-12-25 | aprobación | «si tienes el ok», en respuesta a «¿Me das el OK para programar estas tres especificaciones, y para copiar trun a tu Ubuntu por SSH y ejecutar allí sus pruebas?», tras ver el resumen con las decisiones más delicadas |
| 2026-12-25 | desarrollo | Programada. Al programar: el router se lee con `scutil` y `/proc/net/arp` (el permiso «Red local» de macOS deja a `arp` sin datos), D-18, y el aviso de desvinculado no dice quién fue, porque puede llegar por otro equipo. Pruebas en verde en el Mac y en el Ubuntu de verdad; instalado con la línea y vinculado entre los dos en carpetas temporales: 7 s y 0,7 s, por la wifi local |
| 2026-12-25 | revisión | Dos revisiones de seguridad y de fiabilidad del código ya hecho. Corregidos, con su prueba: un cambio leído antes de otro lo pisaba; una errata en `config.toml` devolvía a todos los ajustes viejos al reiniciar; se instalaba la actualización que había mandado un equipo ya desvinculado; bajas que se perdían al salir con los demás apagados; y dos grupos que se juntaban con un desvinculado dentro (D-19, D-20, R-28) |
| 2026-12-25 | pruebas | CA-2 medido entre los dos equipos: al copiar 55 MB, salen por la wifi y 2 KB por Tailscale |
| 2026-12-25 | puerta | `harness gate feature` en verde con el código final; las mismas pruebas, en el Ubuntu |
