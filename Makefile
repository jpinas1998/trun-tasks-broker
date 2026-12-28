# Compiles trun for every system it works on and installs it on this one.
# `make` leaves the programs in dist/; `make install` puts them in ~/.trun/bin, which is where
# the other machines take them from (docs/specs/0002-vincular-equipos.md, R-2).

SYSTEMS := darwin-arm64 linux-amd64 linux-arm64
# With uncommitted changes the time of now counts: each build is newer than the one before, and
# that is how it is known which machine has to be updated.
DATE := $(shell if [ -z "$$(git status --porcelain 2>/dev/null)" ]; then git log -1 --format=%ct 2>/dev/null; else date +%s; fi)
FLAGS := -trimpath -ldflags "-s -w -X trun/internal/version.Date=$(DATE)"

.PHONY: all install test e2e-remote e2e-machines e2e-panel e2e-rest $(SYSTEMS)

all: $(SYSTEMS)

$(SYSTEMS):
	CGO_ENABLED=0 GOOS=$(word 1,$(subst -, ,$@)) GOARCH=$(word 2,$(subst -, ,$@)) go build $(FLAGS) -o dist/trun-$@ .

install: all
	dist/trun-$$(go env GOOS)-$$(go env GOARCH) install --from dist

# -count=1: without it, go takes the last run as good even if the program has changed, which the
# e2e compile on their own.
test:
	go vet ./...
	go test -count=1 ./internal/...
	@$(MAKE) -s -j4 e2e-remote e2e-machines e2e-panel e2e-rest

# The e2e, in four groups that do not depend on each other. The browser ones are skipped if there
# is no Chrome; TRUN_SCREENSHOTS=folder leaves there an image of each screen.
e2e-remote:
	go test -count=1 -parallel 4 ./e2e -run '^TestRemoto'
e2e-machines:
	go test -count=1 -parallel 4 ./e2e -run '$(MACHINES)'
e2e-panel:
	go test -count=1 -parallel 4 ./e2e -run '$(PANEL)'
e2e-rest:
	go test -count=1 -parallel 4 ./e2e -skip '^TestRemoto|$(MACHINES)|$(PANEL)'

PANEL := ^Test(Panel|Navegador)
MACHINES := ^Test(Actualiza|Ajustes|Aviso|Desvincular|Errata|Instalar|Puerto|Sin|SoloUna|Vincular)
