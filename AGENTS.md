# AGENTS.md — trun

Guide for AI agents and for anyone new. It is an index: one-line rules and pointers; the detail lives in `docs/`
(budget: `harness check agent-context`).

## How we work

- Everything in the repository is in English: code, comments, tests, messages, screens and documents (RNF-18). Only the
  labels the harness reads in the specs stay in Spanish.
- Development cycle (analysis → spec → development → tests → gate → review → documentation → closing):
  `docs/development-cycle.md`. Specs in `docs/specs/`; far-reaching decisions in `docs/adr/`.
- What goes to another machine, what travels and what is not solved yet, by kind of command: `docs/cases.md`. A new case
  is noted down there.
- Quality gate: `harness gate pre-commit` (git hook), `harness gate feature` (the cycle), `harness gate static`. A red
  check is fixed: never `--no-verify`, never raise a baseline.
- Commits by the user, in English, Conventional Commits with a scope, one line, with no attribution to AI; no push and no
  PR unless asked for.

## Testing

- `make test`: everything, with the e2e in groups at once (two minutes). With `go test`, always `-count=1`: the e2e
  build the binary on their own and Go would take the last run as good.
- `scripts/coverage.sh`: the same with the coverage, also of what the e2e go through; it is what each pull request runs.
- `go test ./core/simulate`: a real history through the planner. If the wait changes by more than 5 %, the spec that
  causes it says so and `-store` keeps the new figure (RNF-25). `TRUN_SIMULATE=100` plays the measured day
  100 times, for the figures of 0009 and 0011.
- `go test -count=1 ./core/...`: planner, profiles, hook, parsers and configuration (seconds).
- `go test -count=1 ./e2e -run 'TestRemote'`: acceptance criteria with the real binary; each test uses its own
  `TRUN_HOME`, and `e2e/remote_test.go` plays several machines with different programs.
- `TRUN_SCREENSHOTS=folder go test -count=1 ./e2e -run TestBrowser`: the panel in a real Chrome (`TRUN_CHROME`, or it is
  skipped), with a picture of each screen. With `TRUN_SCREENSHOTS=$PWD/docs/images` and `TestBrowserReadme`, those of
  `README.md`.
- `TRUN_OLD_BIN=binary go test -count=1 ./e2e -run 'TestOldVersion|TestStatsEarlier'`: an earlier version, with its
  program.
- `TRUN_REAL=1 go test -count=1 ./e2e -run TestReal`: preparing environments with the real pip, uv, npm, pytest, Django
  and vitest, from the internet. Whoever touches `core/{remote,recipe,store}` runs it.
- `TRUN_TEST_CLONE=copy` copies instead of cloning (Linux, which cannot); `=no`, as if the disk could not (0012).
- `python3 e2e/ca02.py …`: CPU with 4 suites at once (RNF-01), with `--waiting N` that wait more than half of the time
  (0009, CA-10), with `--long N` that have all the cores a machine gives (0011, CA-13) or with `--scripts N` next to
  them (0016, CA-15); the formal criterion is 30 minutes.
- `scripts/test-on.sh user@machine [pattern] [package…]`: the same tests on a real Linux. The ones of shared suites leave
  a pytest of their own in the cache of the person (`TRUN_PYTEST_VERSION`, another version; `TRUN_PYTEST`, that Python).
- Never test against `~/.trun`, `~/.claude` or `~/.codex`: use `TRUN_HOME`, `HOME`, `CLAUDE_CONFIG_DIR`, `CODEX_HOME` and
  `TRUN_NO_SERVICE=1`.

## Rules that are not broken

- A command, an option or a code of trun is declared once, in `core/commands`, and is in section 7 of the SPEC: a test
  compares them.
- What a program shares, whether it needs its folder whole and whether it only checks are said in
  `core/profile/known.go` (0016), and it has its row in `docs/cases.md`: a test compares them.
- `docs/SPEC.md` is the source of truth: a change of scope is written there (10.6) before it is in the code.
- The output and the exit code of the command are never altered; what trun says goes to stderr
  (`core/client/output.go`). One exception: a shared suite (0015, R-13 and R-15).
- A failure of trun cannot stop anyone from working: with no daemon it runs locally, and the hook lets through if it
  fails.
- Linking, unlinking and deleting belong to a person: no new path leaves them to an agent (0002, R-6).
- `core/plan`, `core/group` and `core/share` have no I/O and no clock of their own: what they decide is tested there.
- Nothing is stored on disk without going through `text.Censor` (RNF-14).
- A process is ended with `proc.Terminate`, which reaches the grandchildren; never with a loose `kill`.
- What an earlier version wrote or says is still understood: its names are in `core/legacy`.
