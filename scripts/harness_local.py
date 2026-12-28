"""trun's own checks for the common harness (`harness gate`): Go, which has no profile in the harness.

The harness loads this file and calls `register(harness)`. Reference: Cosmas-Tech/.github › harness/README.md ›
«Chequeos propios».
"""

# With the version pinned: the result does not depend on the `staticcheck` each machine has installed.
STATICCHECK = 'honnef.co/go/tools/cmd/staticcheck@v0.8.2'
GO = ['main.go', 'internal/', 'e2e/', 'go.mod', 'go.sum']
DOCS = 'AGENTS.md › "Testing"'


def register(harness):
    harness.check(
        'go-format',
        command=['sh', '-c', 'bad=$(gofmt -l main.go internal e2e); [ -z "$bad" ] || { echo "$bad"; exit 1; }'],
        triggers=GO,
        hint='Format the files listed: `gofmt -w main.go internal e2e`.',
        docs_ref=DOCS,
    )
    harness.check(
        'go-vet',
        command=['sh', '-c', 'go vet ./... && GOOS=linux GOARCH=amd64 go vet ./...'],
        triggers=GO,
        hint='Correct what `go vet` points out; it is run for Linux too because some files are per platform.',
        docs_ref=DOCS,
    )
    harness.check(
        'go-staticcheck',
        command=['go', 'run', STATICCHECK, './...'],
        triggers=GO,
        hint='Correct the warning (the codes are explained at staticcheck.dev/docs/checks).',
        docs_ref=DOCS,
        stage='static',
    )
    harness.check(
        'go-test',
        command=['go', 'test', '-race', './internal/...'],
        triggers=GO,
        hint='A test fails: run it alone with `go test ./internal/<package> -run <Name>`.',
        docs_ref=DOCS,
        stage='push',
    )
    harness.check(
        'go-e2e',
        # In groups at once, as in `make test`; the limit is for each one.
        command=['make', '-s', '-j4', 'e2e', 'LIMIT=180s'],
        triggers=GO,
        hint='An acceptance criterion fails with the real binary: `go test ./e2e -run <Name> -v`.',
        docs_ref=DOCS,
        stage='push',
    )
