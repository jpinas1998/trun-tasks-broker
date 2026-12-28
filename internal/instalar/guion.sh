#!/bin/sh
# Installs trun from "@MACHINE@". Everything goes inside a function: if the download is cut off
# halfway, nothing is run.
set -eu

install_trun() {
	base='@BASE@'
	key='@KEY@'
	say() { printf '%s\n' "$*"; }
	fail() { say "trun: $*" >&2; exit 1; }

	[ "$(id -u)" != 0 ] || fail "it is not installed as root: repeat the line with your user, without sudo"
	case "$(uname -s) $(uname -m)" in
		'Darwin arm64') p=darwin-arm64 ;;
		'Linux x86_64' | 'Linux amd64') p=linux-amd64 ;;
		'Linux aarch64' | 'Linux arm64') p=linux-arm64 ;;
		*) fail "it does not work on $(uname -s) $(uname -m) yet: only on a Mac with Apple Silicon and on Linux" ;;
	esac
	if command -v curl >/dev/null 2>&1; then
		fetch() { curl -fsS --connect-timeout 10 -o "$2" "$1"; }
	elif command -v wget >/dev/null 2>&1; then
		fetch() { wget -q -T 20 -O "$2" "$1"; }
	else
		fail "curl or wget is needed"
	fi
	if command -v sha256sum >/dev/null 2>&1; then
		sum() { sha256sum "$1" | cut -d ' ' -f 1; }
	elif command -v shasum >/dev/null 2>&1; then
		sum() { shasum -a 256 "$1" | cut -d ' ' -f 1; }
	else
		fail "sha256sum or shasum is needed to check the download"
	fi

	dir=$(mktemp -d "$HOME/.trun-install.XXXXXX") || fail "$HOME cannot be written to"
	trap 'rm -rf "$dir"' EXIT
	trap 'exit 130' INT
	trap 'exit 143' TERM HUP

	say "Downloading trun from @MACHINE@…"
	fetch "$base/trun-$p.sha256" "$dir/sum" || fail "@MACHINE@ does not have the program for this system"
	fetch "$base/trun-$p" "$dir/trun" || fail "the download was cut off: repeat the line"
	[ "$(sum "$dir/trun")" = "$(cat "$dir/sum")" ] || fail "the download arrived incomplete: repeat the line"
	chmod 755 "$dir/trun"
	"$dir/trun" install --from "$base" --key "$key" </dev/null
}

install_trun
