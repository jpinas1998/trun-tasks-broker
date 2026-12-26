# 0002 · El código se copia con un almacén git propio, fuera del repositorio

**Estado:** aceptada · **Fecha:** 2026-12-25 · **Spec:** [0003](../specs/0003-trabajos-en-otros-equipos.md)

## Contexto

Un trabajo que corre en otro equipo necesita el proyecto tal como está en el disco: lo guardado sin commitear, los
ficheros nuevos y los bytes exactos. No se puede tocar el repositorio de la persona, que un agente puede estar usando a la
vez, y solo debe viajar lo que cambia.

## Decisión

Un directorio git por carpeta, en `~/.trun/objetos/<huella>.git`, con la carpeta como árbol de trabajo (`--git-dir` y
`--work-tree`). Se conserva entre trabajos para releer solo lo que cambia.

- Su `info/attributes` apaga filtros, finales de línea e `ident` (`* -text -filter -ident -working-tree-encoding`), con
  `core.ignorecase` y `core.autocrlf` en `false`, sin ganchos y con el `info/exclude` del repo. Lo que git sigue aunque lo
  ignore se añade a la fuerza.
- Viaja un commit suelto, sin padre: `git pack-objects --thin` contra la última copia que tenga el destino. Allí,
  `read-tree --reset -u` y un borrado propio de lo que sobra, que respeta dependencias y cachés.
- Antes de cada copia se quitan del índice los nombres que no salen tal cual al listar la carpeta: en Mac, el nombre viejo
  de un fichero renombrado solo en mayúsculas sigue respondiendo.
- Si el proyecto usa git, la copia lleva su propio `.git`, que se rehace en cada trabajo: el índice del almacén, sus objetos
  en solo lectura (`alternates`), lo que aquí se ignora y la rama de aquí, sin ningún commit. `git ls-files` contesta lo
  mismo que aquí. Con un commit inventado, un build guardaría sin avisar un número que no es el suyo; así falla.
- Lee el proyecto y escribe las salidas el comando `trun`, con el permiso de tu terminal, nunca `trund`: macOS protege
  Documentos, Escritorio y Descargas, y un servicio no puede leerlos sin pedir permiso.

## Alternativas descartadas

- **`git stash create` o un índice alternativo del propio repositorio:** escribe objetos en el `.git` de la persona y aplica
  sus filtros, así que no llega byte a byte.
- **rsync:** no viene en todos los sistemas, y recorre el proyecto entero en los dos lados cada vez.
- **Empujar a GitHub:** el código a medias saldría de los equipos.

## Consecuencias

- Una carpeta sin git se copia igual, y vale cualquier versión de git.
- El almacén ocupa disco en el equipo que lanza, y las copias, en los que ejecutan: se limpian solos (0003, R-15).
- Un comando que mira el historial no puede correr en otro equipo (0003, R-8), y allí `git diff` compara con la copia, no con
  el último commit.
