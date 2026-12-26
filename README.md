# trun

trun ejecuta los trabajos pesados de tus agentes de código (tests, builds, scripts) sin saturar el equipo en el que
trabajas, y los reparte entre todos los tuyos.

```
trun pytest -n auto
```

Espera turno si no hay sitio, elige el equipo, y devuelve la misma salida y el mismo código de salida que el comando.

## Instalar

En el primer equipo (hace falta Go):

```
make instalar
```

Deja `trun` en `~/.local/bin`, su servicio en marcha y el aviso para Claude Code. `trun doctor` revisa que todo esté bien.

En los demás no hace falta nada más que [Tailscale](https://tailscale.com/download) con tu cuenta. `trun link` da la línea
que se pega en su terminal y después los vincula:

```
(curl -fsSL http://<tu equipo>:7879/instalar || wget -qO- http://<tu equipo>:7879/instalar) | sh
```

En la misma red van directos por ella; fuera, por Tailscale.

## Usar

- `trun panel` abre el panel en el navegador: todos tus equipos, sus trabajos y los ajustes.
- `trun` abre un menú; `trun top` enseña lo que pasa en vivo.
- `trun --help` lista todo lo demás.
- Los ajustes están en `~/.trun/config.toml` y las tareas de cada proyecto, en su `.trun.toml`.

## Desarrollar

`AGENTS.md` dice cómo se trabaja y `docs/SPEC.md`, qué hace trun y por qué.
