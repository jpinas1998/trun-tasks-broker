#!/bin/sh
# Compila aquí las pruebas para Linux y las ejecuta en otro equipo por SSH, en una
# carpeta temporal que se borra al acabar. No instala nada allí.
#
#   scripts/probar-en.sh usuario@equipo [patrón de -test.run] [paquete…]
#
# Si alguien está usando ese equipo, PARALELO=2 lo carga menos.
set -eu
destino=$1 patron=${2:-.}
[ $# -lt 2 ] && shift || shift 2
[ $# -gt 0 ] || set -- $(go list ./... | sed -n 's|^trun/||p')
export GOOS=linux GOARCH="${GOARCH:-amd64}" CGO_ENABLED=0
d=$(mktemp -d)
trap 'rm -rf "$d"' EXIT
go build -o "$d/trun" .
for v in 100 200; do go build -ldflags "-X trun/internal/version.Fecha=$v" -o "$d/trun-$v" .; done
for p in "$@"; do
	mkdir -p "$d/$p"
	go test -c -o "$d/$p/prueba.test" "./$p" >/dev/null
done
for t in $(find . -name testdata -type d); do mkdir -p "$d/$t" && cp -R "$t/." "$d/$t/"; done
mkdir -p "$d/docs" && cp docs/casos.md "$d/docs/" # lo lee TestMapaDeCasos
COPYFILE_DISABLE=1 tar --no-xattrs -czf - -C "$d" . | ssh -o BatchMode=yes "$destino" "
	d=\$(mktemp -d /var/tmp/trun-pruebas.XXXXXX); trap 'rm -rf \"\$d\"' EXIT
	tar -xzf - -C \"\$d\"; cd \"\$d\"; export TRUN_E2E_BIN=\"\$d\"; mal=0
	mkdir t; export TMPDIR=\"\$d/t\" TRUN_E2E_TMP=/var/tmp # /tmp puede estar en memoria y con un tope por usuario
	for t in \$(find . -name prueba.test | sort); do
		p=\${t%/prueba.test}
		(cd \"\$p\" && timeout 280 nice ./prueba.test -test.parallel ${PARALELO:-4} -test.run '$patron' > salida.log 2>&1) || { mal=1; echo \"✖ \$p\"; tail -80 \$p/salida.log; continue; }
		echo \"✔ \$p: \$(tail -1 \$p/salida.log)\"
	done
	exit \$mal"
