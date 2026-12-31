# Feature specifications

One per feature of trun, written and reviewed before it is programmed (`harness specs report <number>` shows its decisions
so that the person can give the OK) and kept up to date while it is built: from the analysis to the result, with a record
of each step of the cycle (the sections, in the template; the cycle, in `docs/development-cycle.md`). To start one, copy
[`_plantilla.md`](_plantilla.md) with the next free number. `harness specs check` (check `specs` of the gate) checks its
format and that this index has them all with their state.

They are written in English. The section titles and a few labels stay in Spanish because that check reads them; the
template says which.

States: `borrador` (draft) → `aprobada` (approved) → `en desarrollo` (being built) → `en revisión` (in review) →
`implementada` (done), or `descartada` (discarded).

| Spec | Feature | Estado |
|---|---|---|
| [0001](0001-harness.md) | Starting with the common harness 1.5.0 | borrador |
| [0002](0002-link-machines.md) | Link your machines with your account and connect them over the Wi-Fi rather than over Tailscale | en desarrollo |
| [0003](0003-jobs-on-other-machines.md) | Run the jobs on any of your machines, in the order you choose | en desarrollo |
| [0004](0004-panel.md) | The panel: see and manage all your machines from the browser | en desarrollo |
| [0005](0005-measure-the-split.md) | Measure how jobs are shared out: how long they wait, why, and whether it gets better | en desarrollo |
| [0006](0006-lock-by-resource.md) | Several jobs of one project running at once if they do not get in each other's way | en desarrollo |
| [0007](0007-ready-environments.md) | Ready environments on the other machines | en desarrollo |
| [0008](0008-known-commands.md) | Recognise the commands that today count as unknown scripts | en desarrollo |
| [0009](0009-reserve-what-is-used.md) | Reserve the cores each job really uses | en desarrollo |
| [0010](0010-own-ports.md) | A free port for each job, and what is only of its folder | descartada |
| [0011](0011-more-cores-for-long-suites.md) | More cores for the test suites that use them up | en desarrollo |
| [0012](0012-shared-dependencies.md) | Dependencies installed once and reused by every copy | en desarrollo |
| [0013](0013-setup-and-agents-cli.md) | Setup offers to tell your agents about trun, and a command line they can use without guessing | en desarrollo |
| [0014](0014-go-tests.md) | Go tests count as tests, and repeating a job alone waits less | en desarrollo |
| [0015](0015-share-a-suite.md) | A long pytest suite is run by several machines at once | en desarrollo |
| [0016](0016-wait-only-for-cores.md) | A job waits only for cores, and trun knows more commands | en desarrollo |
