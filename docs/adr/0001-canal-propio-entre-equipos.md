# 0001 · Los equipos hablan por una conexión propia, no por SSH

**Estado:** aceptada · **Fecha:** 2026-12-25 · **Spec:** [0002](../specs/0002-vincular-equipos.md)

## Contexto

trun reparte trabajos entre equipos de una misma persona, con cualquier sistema, y tiene que usar la red local cuando los
dos están en ella y Tailscale solo cuando no. El plan inicial era SSH: cada sistema lo activa de una forma, Windows no lo
trae activado, hay que repartir claves, y Tailscale SSH pide confirmar en el navegador cada cierto tiempo.

## Decisión

Un puerto propio (7879) con TLS 1.3 de la biblioteca estándar. Cada equipo tiene una clave Ed25519 que no sale de él, y al
vincularse cada uno fija la del otro: no hay autoridades ni caducidades. Tailscale solo se usa para dos cosas: saber de
quién es un equipo en el primer contacto y llegar cuando no hay red local.

- La clave se comprueba en `VerifyConnection`, que Go también ejecuta al reanudar una sesión, y los tiques de sesión están
  desactivados: con `VerifyPeerCertificate` un equipo dado de baja volvía a entrar.
- Por pareja hay una conexión de control con latidos, y una más por trabajo (con su copia), consulta del panel o programa.
- El mismo puerto sirve la línea de instalación, por HTTP y solo a quien llega por Tailscale desde la misma cuenta.

## Alternativas descartadas

- **SSH:** configuración distinta en cada sistema, claves que repartir y confirmaciones periódicas.
- **Solo Tailscale:** en la misma wifi puede acabar pasando por sus repetidores de internet, que es lo que se quiere evitar.
- **Un servidor propio:** habría que mantenerlo y pagarlo, y el código pasaría por él.

## Consecuencias

- Un equipo vinculado puede ejecutar órdenes en los demás con tu usuario: vincular es siempre cosa de una persona.
- El cifrado y las claves son responsabilidad de trun: `internal/channel` se cambia solo con sus pruebas delante.
- Sin Tailscale no se puede vincular; ya vinculados, por la red local funciona aunque esté apagado.
