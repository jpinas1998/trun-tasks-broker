# Compiles trun for every system it works on and installs it on this one.
# `make` leaves the programs in dist/; `make install` puts them in ~/.trun/bin, which is where
# the other machines take them from (docs/specs/0002-link-machines.md, R-2).

SYSTEMS := darwin-arm64 linux-amd64 linux-arm64
# With uncommitted changes the time of now counts: each build is newer than the one before, and
# that is how it is known which machine has to be updated.
DATE := $(shell if [ -z "$$(git status --porcelain 2>/dev/null)" ]; then git log -1 --format=%ct 2>/dev/null; else date +%s; fi)
FLAGS := -trimpath -ldflags "-s -w -X trun/core/version.Date=$(DATE)"

.PHONY: all install test e2e e2e-suite e2e-doubts e2e-remote e2e-machines e2e-panel e2e-stats e2e-load e2e-rest $(SYSTEMS)

all: $(SYSTEMS)

$(SYSTEMS):
	CGO_ENABLED=0 GOOS=$(word 1,$(subst -, ,$@)) GOARCH=$(word 2,$(subst -, ,$@)) go build $(FLAGS) -o dist/trun-$@ .

install: all
	dist/trun-$$(go env GOOS)-$$(go env GOARCH) install --from dist

# -count=1: without it, go takes the last run as good even if the program has changed, which the
# e2e compile on their own.
test:
	go vet ./...
	go test -count=1 ./core/...
	@$(MAKE) -s -j4 e2e

# The e2e, in groups that do not depend on each other. e2e-load launches 50 jobs at once: it takes
# more than a minute and hardly uses the CPU. The browser ones are skipped if there
# is no Chrome; TRUN_SCREENSHOTS=folder leaves there an image of each screen.
e2e: e2e-load e2e-remote e2e-machines e2e-panel e2e-stats e2e-rest e2e-suite e2e-doubts
e2e-remote:
	go test -count=1 -timeout $(LIMIT) -parallel 4 ./e2e -run '^TestRemote'
e2e-suite:
	go test -count=1 -timeout $(LIMIT) -parallel 3 ./e2e -run '^TestSuite' -skip '$(DOUBTS)'
e2e-doubts:
	go test -count=1 -timeout $(LIMIT) -parallel 3 ./e2e -run '$(DOUBTS)'
e2e-machines:
	go test -count=1 -timeout $(LIMIT) -parallel 4 ./e2e -run '$(MACHINES)'
e2e-panel:
	go test -count=1 -timeout $(LIMIT) -parallel 4 ./e2e -run '$(PANEL)'
e2e-stats:
	go test -count=1 -timeout $(LIMIT) -parallel 3 ./e2e -run '^TestStats'
e2e-load:
	go test -count=1 -timeout $(LIMIT) ./e2e -run '^TestLoad'
e2e-rest:
	go test -count=1 -timeout $(LIMIT) -parallel 4 ./e2e -skip '^Test(Remote|Stats|Load|Suite)|$(MACHINES)|$(PANEL)'

LIMIT ?= 10m
PANEL := ^Test(Panel|Browser)
DOUBTS := ^TestSuite(Doubts|Learns)
MACHINES := ^Test(Install|Jobs|Link|Notice|OnlyA|Port|Settings|Typo|Unlink|Update|Without)
