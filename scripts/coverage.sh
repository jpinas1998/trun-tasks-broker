#!/bin/sh
# The coverage of every test, also of what the e2e go through with the real program (0005, R-17).
#
#   scripts/coverage.sh [folder]     the report goes there too; without it, only to the terminal
#
# It fails if a test does, or if what RNF-22 says stays below 80 %.
set -u
cd "$(dirname "$0")/.."
d=$(mktemp -d)
trap 'rm -rf "$d"' EXIT
mkdir "$d/unit" "$d/e2e"
bad=0
go test -count=1 -cover ./internal/... -args -test.gocoverdir="$d/unit" || bad=1
TRUN_E2E_COVER=1 GOCOVERDIR="$d/e2e" ${MAKE:-make} -s -j"${GROUPS_AT_ONCE:-2}" e2e || bad=1
go tool covdata percent -i="$d/unit,$d/e2e" > "$d/report" || exit 1
sort "$d/report"
[ $# -eq 0 ] || { mkdir -p "$1" && sort "$d/report" > "$1/coverage.txt"; }
# The planner, the hook parser, the rewriting of flags and the output parsers.
for p in plan hook shell profile outcome; do
	awk -v p="trun/internal/$p" '$1 == p { sub("%", "", $3); found = 1; if ($3 < 80) { print "✖ " p " stays at " $3 " %, and it has to be 80 % (RNF-22)"; exit 1 } }
		END { if (!found) { print "✖ nothing is known of " p; exit 1 } }' "$d/report" || bad=1
done
exit $bad
