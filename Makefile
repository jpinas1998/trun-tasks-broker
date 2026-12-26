# Compila trun para todos los sistemas en los que funciona y lo instala en este.
# `make` deja los programas en dist/; `make instalar` los pone en ~/.trun/bin, que es de
# donde los toman los demás equipos (docs/specs/0002-vincular-equipos.md, R-2).

SISTEMAS := darwin-arm64 linux-amd64 linux-arm64
# Con cambios sin commitear vale la hora de ahora: cada compilación es más nueva que la
# anterior, y así se sabe a qué equipo hay que actualizar.
FECHA := $(shell if [ -z "$$(git status --porcelain 2>/dev/null)" ]; then git log -1 --format=%ct 2>/dev/null; else date +%s; fi)
FLAGS := -trimpath -ldflags "-s -w -X trun/internal/version.Fecha=$(FECHA)"

.PHONY: todo instalar probar e2e-remoto e2e-equipos e2e-panel e2e-resto $(SISTEMAS)

todo: $(SISTEMAS)

$(SISTEMAS):
	CGO_ENABLED=0 GOOS=$(word 1,$(subst -, ,$@)) GOARCH=$(word 2,$(subst -, ,$@)) go build $(FLAGS) -o dist/trun-$@ .

instalar: todo
	dist/trun-$$(go env GOOS)-$$(go env GOARCH) instalar --desde dist

# -count=1: sin él, go da por buena la última vez aunque haya cambiado el programa, que las
# e2e compilan por su cuenta.
probar:
	go vet ./...
	go test -count=1 ./internal/...
	@$(MAKE) -s -j4 e2e-remoto e2e-equipos e2e-panel e2e-resto

# Las e2e, en cuatro grupos que no dependen entre sí. Las del navegador se saltan si no hay
# ningún Chrome; TRUN_CAPTURAS=carpeta deja allí una imagen de cada pantalla.
e2e-remoto:
	go test -count=1 -parallel 4 ./e2e -run '^TestRemoto'
e2e-equipos:
	go test -count=1 -parallel 4 ./e2e -run '$(EQUIPOS)'
e2e-panel:
	go test -count=1 -parallel 4 ./e2e -run '$(PANEL)'
e2e-resto:
	go test -count=1 -parallel 4 ./e2e -skip '^TestRemoto|$(EQUIPOS)|$(PANEL)'

PANEL := ^Test(Panel|Navegador)
EQUIPOS := ^Test(Actualiza|Ajustes|Aviso|Desvincular|Errata|Instalar|Puerto|Sin|SoloUna|Vincular)
