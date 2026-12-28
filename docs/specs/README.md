# Especificaciones de funcionalidades

Una por funcionalidad de trun, escrita y revisada antes de programarla (`harness specs report <número>` enseña
sus decisiones para dar el OK) y mantenida mientras se hace: del análisis al
resultado, con el registro de cada vuelta del ciclo (las secciones, en la plantilla; el ciclo, en
`docs/ciclo-de-desarrollo.md`). Se empieza copiando [`_plantilla.md`](_plantilla.md) con el siguiente número libre.
`harness specs check` (chequeo `specs` de la puerta) comprueba su formato y que este índice las tenga todas con su
estado.

Estados: `borrador` → `aprobada` → `en desarrollo` → `en revisión` → `implementada` (o `descartada`).

| Spec | Funcionalidad | Estado |
|---|---|---|
| [0001](0001-arnes.md) | Arranque del arnés común 1.5.0 | borrador |
| [0002](0002-vincular-equipos.md) | Vincular tus equipos con tu cuenta y conectarlos por la wifi antes que por Tailscale | en desarrollo |
| [0003](0003-trabajos-en-otros-equipos.md) | Ejecutar los trabajos en cualquiera de tus equipos, en el orden que elijas | en desarrollo |
| [0004](0004-panel.md) | El panel: ver y manejar todos tus equipos desde el navegador | en desarrollo |
| [0005](0005-medir-el-reparto.md) | Medir el reparto: cuánto se espera, por qué y si va a mejor | en desarrollo |
| [0006](0006-candado-por-recurso.md) | Que varios trabajos del mismo proyecto corran a la vez si no se estorban | borrador |
| [0007](0007-entornos-preparados.md) | Entornos preparados en los demás equipos | borrador |
