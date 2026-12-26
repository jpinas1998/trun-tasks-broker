"""Chequeos propios de trun para el arnés común (`harness gate`): Go, que no tiene perfil en el arnés.

El arnés carga este fichero y llama a `register(harness)`. Referencia: Cosmas-Tech/.github › harness/README.md ›
«Chequeos propios».
"""

# Con la versión fijada: el resultado no depende del `staticcheck` que tenga instalado cada máquina.
STATICCHECK = 'honnef.co/go/tools/cmd/staticcheck@v0.8.2'
GO = ['main.go', 'internal/', 'e2e/', 'go.mod', 'go.sum']
DOCS = 'AGENTS.md › «Probar»'


def register(harness):
    harness.check(
        'go-format',
        command=['sh', '-c', 'mal=$(gofmt -l main.go internal e2e); [ -z "$mal" ] || { echo "$mal"; exit 1; }'],
        triggers=GO,
        hint='Formatea los ficheros listados: `gofmt -w main.go internal e2e`.',
        docs_ref=DOCS,
    )
    harness.check(
        'go-vet',
        command=['sh', '-c', 'go vet ./... && GOOS=linux GOARCH=amd64 go vet ./...'],
        triggers=GO,
        hint='Corrige lo que señala `go vet`; se pasa también para Linux porque hay ficheros por plataforma.',
        docs_ref=DOCS,
    )
    harness.check(
        'go-staticcheck',
        command=['go', 'run', STATICCHECK, './...'],
        triggers=GO,
        hint='Corrige el aviso (los códigos se explican en staticcheck.dev/docs/checks).',
        docs_ref=DOCS,
        stage='static',
    )
    harness.check(
        'go-test',
        command=['go', 'test', '-race', './internal/...'],
        triggers=GO,
        hint='Un test falla: córrelo solo con `go test ./internal/<paquete> -run <Nombre>`.',
        docs_ref=DOCS,
        stage='push',
    )
    harness.check(
        'go-e2e',
        command=['go', 'test', './e2e', '-timeout', '120s'],
        triggers=GO,
        hint='Falla un criterio de aceptación con el binario real: `go test ./e2e -run <Nombre> -v`.',
        docs_ref=DOCS,
        stage='push',
    )
