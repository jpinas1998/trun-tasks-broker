# NNNN · Título corto de la funcionalidad

**Estado:** borrador
**Pedido por:** quién lo pide y dónde (conversación, tarjeta de Trello, informe) · **Fecha:** AAAA-MM-DD · **Rama:** `tipo/ámbito-descripción`

<!-- Copia este archivo como `docs/specs/<número>-<nombre>.md` (el siguiente número libre, con cuatro cifras) y
añádelo al índice `docs/specs/README.md`. Lo comprueba `harness specs check`: las doce secciones de abajo son
obligatorias («Decisiones», desde la spec `[specs] reviewed_from` de `harness.toml`), y cada estado pide escritas las suyas. La guía de cada sección va en comentarios como este: no cuenta
como texto escrito. El ciclo completo, en `docs/ciclo-de-desarrollo.md`.

Estados: borrador → aprobada → en desarrollo → en revisión → implementada (o descartada).

Secciones opcionales del proyecto: si `harness.toml` declara `[specs] extra_sections`, cada una va como `## <nombre>`
justo antes de «Preguntas abiertas», y el chequeo la exige escrita desde «aprobada». Las habituales:
  ## Sin conexión            qué pasa sin red: qué se guarda en local, qué sale después por la bandeja de salida,
                             idempotencia (el id que lleva lo que crea el cliente) y cómo se ve el estado pendiente.
  ## Contrato de la API      endpoints que se añaden o cambian (método, ruta entera, cuerpo, respuesta, errores) y
                             el fichero del contrato que se actualiza; cambios solo aditivos.
  ## Despliegue por componentes  si backend y clientes se despliegan por separado: qué funciona con el backend
                             anterior y con el nuevo, y si hace falta subir el nivel de la API.
  ## Base local              tablas o columnas de la base del dispositivo, su migración (versión, volcado y test) y
                             qué pasa con los datos que ya hay en los teléfonos.
  ## Ayuda y textos          textos visibles en cada idioma, la ayuda o las novedades que cambian. -->

## Análisis

<!-- Obligatorio desde «aprobada». Qué se pide, con las palabras de quien lo pide. Cómo funciona hoy (con
`archivo:línea` de lo que se toca y, si hace falta, los datos reales). Qué se ha entendido, qué se ha descartado y
por qué. Lo que se decidió sin que la petición lo dijera va en «Decisiones». -->

## Alcance

<!-- Obligatorio desde «aprobada». **Entra:** lo que esta entrega hace. **No entra:** lo que queda fuera a propósito
(y, si se hará después, dónde se apunta). -->

## Reglas

<!-- Desde «aprobada», cada regla con su texto (no el `…`). Una regla de negocio por línea, verificable: quién puede,
qué se permite, qué se rechaza y con qué mensaje. -->

- **R-1** …

## Criterios de aceptación

<!-- Dado … cuando … entonces …: algo que una prueba o una revisión puede decir si se cumple. Cada uno como
`- **CA-n** …`; otro formato no se reconoce. -->

- **CA-1** …

## Diseño

<!-- Obligatorio desde «aprobada». Modelo y migraciones, servicios, API, interfaz (pantallas, componentes y patrones
que se reutilizan) y textos: lo que cambia en cada capa, sin repetir lo que ya dicen `AGENTS.md` y la
documentación del dominio. -->

## Plan de pruebas

<!-- Desde «en revisión», cada criterio con al menos un archivo de tests que exista (un id de test completo vale) o
`manual: qué se comprueba a mano y cómo`. -->

| CA | Prueba |
|---|---|
| CA-1 | `<carpeta>/test_<tema>.py` |

## Impacto

<!-- Obligatorio desde «aprobada». Documentación (`AGENTS.md`, `docs/`, contrato, ayuda, ADR en
`docs/adr/`), datos de producción y migraciones, rendimiento, permisos, despliegue, presupuesto de contexto de los
agentes. -->

## Preguntas abiertas

<!-- Lo que falta decidir. Se marca `- [x]` con la respuesta al cerrarse, o `- [x] … — pasada al usuario: …` si la
decide él; una spec implementada no deja ninguna `- [ ]`. -->

- [ ] …

## Decisiones

<!-- Obligatoria desde «aprobada». Lo que se decidió sin que la petición lo dijera, para que la persona lo vea antes de
programar (`harness specs report <número>`) y lo cambie si quiere. Entre paréntesis, de dónde sale: `al escribirla`,
`ronda n` (la revisión sin contexto), `la persona`, `al programar` o `idea` (amplía lo pedido: queda fuera). Se añade
`, delicada` si toca dinero, permisos o quién ve qué, datos que ya existen, mensajes a clientes o algo que no se puede
deshacer. Lo que sigue a cada una lleva dos espacios de sangría: así sale en el informe. Si no hubo ninguna, se dice y
por qué.

- **D-1** (ronda 1, delicada) ¿Quién abre el reporte? → Solo quien lo genera (R-4).
  - Por qué: quién ve qué no se amplía sin pedirlo.
  - Otras opciones: B) todo el grupo; C) quien ve todos los tableros.
-->

- **D-1** (al escribirla) … → …

## Solución

<!-- Obligatoria desde «en revisión». Lo que se construyó de verdad: los archivos y símbolos de cada capa
(`archivo::símbolo`), las decisiones que se tomaron por el camino y por qué, y qué documentación se actualizó. -->

_Pendiente: se escribe al desarrollar._

## Resultado

<!-- Obligatorio en «implementada». Cómo quedó: las pruebas (cuántas y dónde, y las suites en verde), la puerta
(`harness gate feature`), lo que dijo cada revisor y qué se arregló o se descartó, y lo que queda para después. -->

_Pendiente: se escribe al cerrar._

## Registro del ciclo

<!-- Una fila por paso, con la fase en minúsculas: `análisis`, `especificación`, `ronda 1`, `ronda 2`… (la revisión de la
spec sin contexto), `aprobación` (el OK de la persona, con sus palabras), `desarrollo`, `pruebas`, `puerta`
(obligatoria después del último `desarrollo` y antes de «en revisión»), `revisión 1`, `revisión 2`… (al menos una
antes de «implementada») y `cierre`. -->

| Fecha | Fase | Resultado |
|---|---|---|
| AAAA-MM-DD | análisis | lo que se concluyó |
