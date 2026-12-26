#!/bin/sh
# Instala trun desde «@EQUIPO@». Todo va dentro de una función: si la descarga se corta
# a la mitad, no se ejecuta nada.
set -eu

instalar_trun() {
	base='@BASE@'
	clave='@CLAVE@'
	decir() { printf '%s\n' "$*"; }
	mal() { decir "trun: $*" >&2; exit 1; }

	[ "$(id -u)" != 0 ] || mal "no se instala como root: repite la línea con tu usuario, sin sudo"
	case "$(uname -s) $(uname -m)" in
		'Darwin arm64') p=darwin-arm64 ;;
		'Linux x86_64' | 'Linux amd64') p=linux-amd64 ;;
		'Linux aarch64' | 'Linux arm64') p=linux-arm64 ;;
		*) mal "todavía no funciona en $(uname -s) $(uname -m): solo en Mac con Apple Silicon y en Linux" ;;
	esac
	if command -v curl >/dev/null 2>&1; then
		bajar() { curl -fsS --connect-timeout 10 -o "$2" "$1"; }
	elif command -v wget >/dev/null 2>&1; then
		bajar() { wget -q -T 20 -O "$2" "$1"; }
	else
		mal "hace falta curl o wget"
	fi
	if command -v sha256sum >/dev/null 2>&1; then
		suma() { sha256sum "$1" | cut -d ' ' -f 1; }
	elif command -v shasum >/dev/null 2>&1; then
		suma() { shasum -a 256 "$1" | cut -d ' ' -f 1; }
	else
		mal "hace falta sha256sum o shasum para comprobar la descarga"
	fi

	dir=$(mktemp -d "$HOME/.trun-instalar.XXXXXX") || mal "no se puede escribir en $HOME"
	trap 'rm -rf "$dir"' EXIT
	trap 'exit 130' INT
	trap 'exit 143' TERM HUP

	decir "Descargando trun desde @EQUIPO@…"
	bajar "$base/trun-$p.sha256" "$dir/suma" || mal "@EQUIPO@ no tiene el programa para este sistema"
	bajar "$base/trun-$p" "$dir/trun" || mal "la descarga se cortó: repite la línea"
	[ "$(suma "$dir/trun")" = "$(cat "$dir/suma")" ] || mal "la descarga llegó incompleta: repite la línea"
	chmod 755 "$dir/trun"
	"$dir/trun" instalar --desde "$base" --clave "$clave" </dev/null
}

instalar_trun
