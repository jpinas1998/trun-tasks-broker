#!/bin/sh
# Compiles the tests for Linux here and runs them on another machine over SSH, in a temporary
# folder that is deleted at the end. It installs nothing there.
#
#   scripts/test-on.sh user@machine [pattern of -test.run] [package…]
#
# If somebody is using that machine, PARALLEL=2 loads it less.
set -eu
target=$1 pattern=${2:-.}
[ $# -lt 2 ] && shift || shift 2
[ $# -gt 0 ] || set -- $(go list ./... | sed -n 's|^trun/||p')
export GOOS=linux GOARCH="${GOARCH:-amd64}" CGO_ENABLED=0
d=$(mktemp -d)
trap 'rm -rf "$d"' EXIT
go build -o "$d/trun" .
for v in 100 200; do go build -ldflags "-X trun/core/version.Date=$v" -o "$d/trun-$v" .; done
for p in "$@"; do
	mkdir -p "$d/$p"
	go test -c -o "$d/$p/run.test" "./$p" >/dev/null
done
for t in $(find . -name testdata -type d); do mkdir -p "$d/$t" && cp -R "$t/." "$d/$t/"; done
mkdir -p "$d/docs" "$d/core/commands" # some tests compare the code with them
cp docs/cases.md docs/SPEC.md "$d/docs/"
cp README.md "$d/"
cp core/commands/codes.go "$d/core/commands/"
COPYFILE_DISABLE=1 tar --no-xattrs -czf - -C "$d" . | ssh -o BatchMode=yes "$target" "
	d=\$(mktemp -d /var/tmp/trun-tests.XXXXXX); trap 'rm -rf \"\$d\"' EXIT
	tar -xzf - -C \"\$d\"; cd \"\$d\"; export TRUN_E2E_BIN=\"\$d\"; bad=0
	mkdir t; export TMPDIR=\"\$d/t\" TRUN_E2E_TMP=/var/tmp # /tmp may be in memory and with a limit per user
	for t in \$(find . -name run.test | sort); do
		p=\${t%/run.test}
		(cd \"\$p\" && timeout 280 nice ./run.test -test.parallel ${PARALLEL:-4} -test.run '$pattern' > output.log 2>&1) || { bad=1; echo \"✖ \$p\"; tail -80 \$p/output.log; continue; }
		echo \"✔ \$p: \$(tail -1 \$p/output.log)\"
	done
	exit \$bad"
