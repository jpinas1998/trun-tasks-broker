# 0004 · The panel: see and manage all your machines from the browser

**Estado:** en desarrollo
**Asked by:** Joaquín, in the conversation · **Date:** 2026-12-25 · **Branch:** `feat/panel`

It is one of three approved together: [0002](0002-link-machines.md) (linking), [0003](0003-jobs-on-other-machines.md)
(jobs on other machines) and this one.

## Análisis

What was asked for, in their words: "besides having a visual tool"; "The visual one has to go in too. In this block it
has to go in perfectly"; "you have to give me the visual part of a design of how the visual part would look,
beforehand, as part of the approval"; and "make it a bit more minimalist and modern. And you can work on the logo a
little bit more too".

**The design is approved:** [the page "For approval"](https://claude.ai/artifact/RwNqUz4MYHJyUAUVxHtYQZ), 23 mock-ups.
It rules on the form; this spec says what each thing does. It replaces November's mock-up and section 8 of
`docs/SPEC.md` 1.3.

**What there was.** No panel and no HTTP API. The service answered over a local socket
(`internal/daemon/protocol.go:12`) with the state, the queue and the actions, and the history was in SQLite
(`internal/history`). `trun top` already painted the same in the terminal.

## Alcance

**In:** Now, History, a job, Machines, a machine, Settings, the wizard for linking, the notices, the light and dark
versions, windows from 390 px wide and the logo.

**Out:** opening it from the phone (D-7); the processes outside trun and the menu bar icon (H3), and editing profiles
from the browser (that is done in `config.toml` or `.trun.toml`).

## Reglas

Opening it:

- **R-1** `trun panel` opens it in this machine's browser, and only a person can open it: with an agent or without a
  terminal it returns 2. It listens only here (`127.0.0.1`), and without the session that command creates it neither
  shows nor changes anything: it says to open it with that command. The session token is not left in the address or in
  the browser's history, and does not reach other local sites or, with trun stopped, the program that takes its port.
  The session lasts 30 days, survives restarts of trun and is closed in Settings; 20 fit, and the oldest makes room.
  If the port is taken, it says by whom.
- **R-2** Everything it uses, fonts included, is inside trun: it asks the internet for nothing.
- **R-3** Whichever machine it is opened on, it shows and manages what belongs to all the connected ones. A job
  belongs to the machine that launched it, which keeps its output, and is named by machine and number, in the API too:
  the Mac's 12 is not NucBox's 12. The others keep a digest of each finished job, without the output: from an offline
  machine only what came after the cut-off is missing ("What was launched from Mac mini since 15:21 is missing."), and
  seeing its outputs, and it says so.
- **R-23** A machine is recognised by its key, not by its name: when it is renamed, its history is still its own, and
  whoever later uses the free name does not inherit it. What was already in the history belongs to this machine. When
  one is unlinked, the others keep its digests, and it deletes theirs.

Now:

- **R-4** At the top, how many jobs are running and how many cores are free. Below, each machine with a little bar per
  core: in the colour of each project using it, grey if it is free, a dot if it is for you and a dash if it cannot be
  used now. With each one, its network or since when it has not answered. Free is what can take a job now: a machine
  that takes none paints no greys and does not count, and says why: "CPU at 92 %", "Not used", "Another version" or
  "Low on disk".
- **R-5** "Running" and "Queued" show the project, what is run (pytest, build…; the whole command, on hover), machine
  and time; if it waits, the reason (0003 R-7); and if it is copying the code or installing, that instead of the
  machine. It is cancelled with a second click on the same row, and while it stops it says "Cancelling…". Clicking a
  row, anywhere, opens the job.
- **R-6** "Pause" stops the queue of every machine: what is running finishes and nothing else gets in until "Resume".
  It is not on the welcome screen, with a single machine and no jobs.
- **R-7** Without jobs it says that all is free and how to launch one; without other machines, it invites you to link.

A job and the history:

- **R-8** A job shows the result in one sentence; what fails, with its file and line if trun can read that runner and,
  if not, the end of the output; the output (live if it is still running, with search and download); the journey, with
  the time of each phase and why it went to that machine; and the command asked for and the one run. If it was
  relaunched or repeated, it says so too.
- **R-9** "Relaunch" launches it again on its machine of origin, from the same folder, with the code of now, the same
  options and the environment of that machine's terminal (0003 R-17). A script asks for a second click, because it
  would repeat whatever it does. The button is off, and says why, if that machine is not connected, if the folder no
  longer exists, if the system does not let it be read (on Mac, Documents or Desktop without permission for trun, and
  it says where to give it) or if the command carried a secret, which trun stores covered. While the job is running or
  queued, "Cancel" is there instead.
- **R-10** The history shows how many jobs there are today and how many with failures, the timeline per machine (1, 6
  or 24 hours), what uses the most CPU in 7 days and how many each machine did. Below the timeline, the finished jobs,
  newest to oldest, with "Only the ones that fail", as far back as their output is kept. Today starts at this
  machine's 00:00, by end time. With failures are the failed ones, those that ran out of time and the scripts that
  were cut off; not the cancelled ones. What never started does not count as a job. Each one counts once, for the
  machine that finished it. A failure is told by its border, not only by the colour.
- **R-11** Colour only means project; red, that something failed or that a button deletes or cuts something off. Each
  project (0003 R-28) has the same colour on every screen and every machine. There are 8 colours, the 4 of the
  mock-ups and another 4 of the same family, given in order of arrival; the colour is a datum of the group, like the
  order, and if one is repeated when two machines join, the project of the group that already existed keeps it and the
  other takes a free one; the ninth project takes that of the one unused for longest. A folder without git or
  `.trun.toml` is grey, as "no project". Always with the name beside it.

Machines:

- **R-12** The list is ordered with arrows, "In my order" or "To the most idle one" is chosen, and each machine has
  its "Use" switch.
- **R-13** A machine shows, and lets you change, the cores for trun and its name; its CPU over the last hour; both
  networks, which one is used and its time; which projects it can do and, if not, why, with "Try again"; what clashed
  there (0006 R-9); what is installed for others (0007 R-25); version, start-up, memory and disk. It is unlinked
  there (0002 R-16).
- **R-14** Linking in the panel does the same as `trun link`, with the same code: choosing, a single "yes", the
  progress of each machine and what to do with the one that fails or asks to be accepted there (0002 R-26). A machine
  without trun is given the line to install it; on Windows, for now, "Windows comes later".

Settings:

- **R-15** You change the two CPU limits, what goes at once (0006 R-15), the pause between jobs, how much they give way
  and the clean-up. Only those settings hold for all the machines; the ports, the profiles and the cores are each
  one's own. They are applied at once, without restarting. The two CPU limits are a single setting: if they are
  changed on two machines with no connection between them, one's whole pair stays. Each one is saved by itself on
  leaving the field or with Enter, and says so. An impossible value says what the problem is and is not saved; the
  clean-up goes from 1 to 365 days. Lowering those days deletes outputs on all the machines, so it asks for a second
  click that says how many and names the offline machines, which will do it on coming back. The pause of the queue
  stays on even if trun restarts. Which settings remain after linking is said in 0002 (R-9).
- **R-24** `trun config set` and editing `config.toml` by hand count as one more change and also reach everyone, but
  only if the file is valid. With errors, empty or deleted it changes nothing on any machine, not on restarting
  either: trun keeps the last valid configuration apart, the service, the commands and the notice for agents use it,
  and it says what is wrong. A setting missing from the file is not a change: the one there was goes on. Nor is what
  the file already said: if trun has not been able to write it, the group's holds and the old one does not come back
  on restarting, and `trun config get` gives the value in use.
- **R-25** No machine deletes outputs or copies because of a lower clean-up that a person has not confirmed, wherever
  it comes from: the panel, `trun config set`, the file, linking to a group that keeps less or coming back after being
  off. Until then it goes on cleaning with the days it had, also if it restarts, and Settings shows it as pending,
  with how many would be deleted on each machine. Each setting is confirmed apart, and only for the machines that were
  in the group then: one that joins later, leaves and comes back, or loses its data, is asked about again.
- **R-16** "Add to all" installs Claude Code's notice on the connected machines, in each Claude Code folder that
  machine uses (`~/.claude` and the one in its terminal's `CLAUDE_CONFIG_DIR`), with a backup and without touching
  other notices, and says on how many machines and folders it is. A machine without Claude Code is not touched and
  does not count. It is removed from the same place. "Copy the text" gives the one for the other agents.

Always:

- **R-17** What changes is seen in under 1 s without reloading. If trun stops, it says so, tries again every 2 s and
  comes back by itself. It holds with any number of tabs open.
- **R-18** Notices come out at the top, one at a time, the most serious first, and say how many are behind: just
  linked, another machine asks to link, you have been unlinked, `config.toml` has an error, machine down halfway
  through a job, another version, no other one answers, it goes over Tailscale on the same Wi-Fi, and it stops when
  the session closes. Each one with what can be done and with "Close the notice": once closed it does not come back
  for the same fact, and those that depend on a state go by themselves when it is fixed.
- **R-19** Light or dark following the system. It works from 390 px wide, entirely with the keyboard, with 4.5:1
  contrast and without motion if the system asks for it.
- **R-20** The logo is the "t" with the loose piece. In the browser's tab, the piece takes the colour of the project
  that started last, grey if nothing is running and red without a connection.
- **R-21** Linking, accepting, "It wasn't me", unlinking, leaving the group, updating another machine, putting or
  removing Claude Code's notice, deleting copies on another machine, closing notices and confirming that outputs are
  deleted are only accepted with the browser's session (R-1) or from a person in a terminal, never with the local
  token that programs use: with it, 403.
- **R-22** A very long output shows its last 5,000 lines and lets you download it whole; the search looks through all
  of it. To show it, its last 8 MB are read: with huge lines they may be fewer than 5,000. Live, if something is cut
  off it is asked for again by itself: it is never left halfway as if it had finished, not when trun restarts either.
  What is opened with trun stopped is seen as soon as it comes back.

States without a mock-up. Each one is shown to the person, in a screenshot, before closing the spec:

| Screen | State | What it says |
|---|---|---|
| Now | no jobs | "All free." "N cores waiting for work.", and the command to launch one |
| Now | paused | "The queue is paused.", how many wait and "Resume" |
| Now | copying or installing | "Copying the code to NucBox K12" or "Installing dependencies on NucBox K12" |
| History | empty | "There are no jobs yet.", and the command to launch one |
| A job | running | "Running for 1 m 12 s on NucBox K12.", with the output live |
| A job | queued | "Waiting for web-next@prices.", its place in the queue and "It will come out here as soon as it starts." |
| A job | fine | "413 tests pass." |
| A job | build or script fine | "It ended well in 7 m 40 s." |
| A job | failed and trun does not read that runner | "It failed with code 2.", and the end of the output instead of "What fails"; if it is short, only the output |
| A job | ran out of time | "It was stopped after 10 minutes.", and where that maximum comes from |
| A job | cancelled | "Cancelled from MacBook Air." |
| A job | never started | "It never started.", and what it was waiting for |
| A job | its output is not there | "The output is on Mac mini, which is offline." or "The output was deleted by the clean-up." |
| A job | no tests | "No test was run." "Check the filter or the path." |
| A job | cut off or unchecked | what 0003 says (R-25 and R-29) |
| A machine | offline | since when, and the last that is known |
| A machine | this one | without "Unlink"; instead, "Leave the group" |
| A machine | a marked project | "There it fails 3 tests and here it passes" or "It lacks flutter", with "Try again" |
| A machine | unlinking with jobs running | it names them before confirming |
| Settings | lowering the clean-up | "214 outputs will be deleted on 3 machines.", with "Delete" and "No"; if none is that old, "Save" and "No" |
| Settings | clean-up waiting to be confirmed | "Somebody has asked to keep less time: outputs, 1 day. Now it keeps outputs, 7 days. 214 outputs would be deleted.", with "Delete" and "No"; with several machines, each one's on its own line |
| Settings | `config.toml` with errors | the line that is wrong, and that the previous settings still apply |
| A job | running, and its machine goes away | "There is no connection with NucBox K12." "It is not known how this job is going.", without buttons; it comes back by itself |
| A job | opened with trun stopped | "It cannot be seen now." "It will be seen as soon as trun comes back." |
| Link | waiting to be accepted | "Accept it on that machine, because it was not installed from this one" |
| All | no session | "Open the panel from trun.", and the command |
| All | trun is stopped | "There is no connection with trun", and the piece in red; it goes away by itself |
| All | light version | the one of "Now", applied to the rest |

## Criterios de aceptación

- **CA-1** Given the panel open on the Mac, when a job launched on another machine starts, waits or finishes, then it
  is seen in under 1 s without reloading; also with eight tabs open on running jobs, and in the last one it can be
  cancelled.
- **CA-2** Given a request without session or token, then 401 and no data; with the local token, each action of R-21
  gives 403; a code already used or older than 30 s opens no session; another local server open in the same browser
  does not receive the session token, and no request carries it in the address; and from another machine on the
  network, there is no connection to 7878.
- **CA-3** Given the panel without internet, then it looks the same, with its fonts. All that leads outside is two
  links to Tailscale: to download it and to approve a machine in its console.
- **CA-4** Given four machines with jobs of three projects, one of them with its CPU over its limit, then each one's
  little bars add up to its cores, the colours match the rows and are the same on all four, even if two had given them
  out on their own before linking, the held-back one says why and does not count, and the number of free ones is the
  sum of the greys.
- **CA-5** Given a job running on another machine, when I cancel it here, then it ends there in under 12 s and whoever
  launched it receives its code.
- **CA-6** Given "Pause", then no job gets in on any machine and those running finish; `trun status` says so on all of
  them, also after restarting one.
- **CA-7** Given a new order set here, then all of them have it and the next job follows it, wherever it is launched.
- **CA-8** Given a job with two failed tests, then both come out with their file and line, they can be copied and the
  output is downloaded whole.
- **CA-9** Given a job whose folder no longer exists, or whose command carried a secret, then "Relaunch" is off and
  says why; and a script asks for a second click.
- **CA-10** Given two unlinked machines, when I link them from the panel, then they end up as with `trun link`.
- **CA-11** Given an impossible value in Settings, then it says so and does not save it; and a valid one, set in the
  panel, with `trun config set` or by hand in `config.toml`, changes admission on all the connected ones without
  restarting, also if both limits change at once or on two machines with no connection. With a `config.toml` that is
  empty or has a typo, no machine changes or deletes anything, and there is a notice; also if the file is deleted or
  trun restarts with the typo in.
- **CA-12** Given a machine with two Claude Code folders and other notices, when I press "Add to all", then there is a
  single one of trun's in each, the others intact and a backup; on a machine without Claude Code nothing is created;
  and removing it leaves things as they were.
- **CA-13** Given the panel open, when `trund` stops, then it says so; and when it comes back, that goes away by
  itself and the session is still good.
- **CA-14** Given each screen at 390 and at 1280 px, light and dark, then nothing overflows, everything is reached
  with the keyboard, contrast is 4.5:1 or more and it matches its mock-up or the table of states, and the person has
  seen the screenshots of what had no mock-up.
- **CA-15** Given the empty panel (no jobs, no other machines, no history), then each screen says what to do.
- **CA-16** Given an offline machine, then Now, History and Machines say what is missing from it, and the figures from
  before the cut-off do not change.
- **CA-17** Given a project or branch name, or an output, with HTML inside, then it is seen as text and is not run.
- **CA-18** Given a job with number 12 on two machines, when I cancel or open one, then the other is not touched; and
  "today" counts each job once, also those launched on one and run on another.
- **CA-19** Given two notices, when I close the first, then the second comes out, and the first does not come back.
- **CA-20** Given a short test that failed hours ago, then I find it in the history with the keyboard in under five
  steps.
- **CA-21** Given a 200 MB output, then the screen opens in under 2 s and the download is whole.
- **CA-22** Given a machine with jobs done, when I rename it and another takes the old name, then each one keeps its
  own; also those of a history from before this version.
- **CA-23** Given the clean-up at 7 days, when I type 14 passing through 1, then nothing is deleted; and on setting it
  to 3, only after the second click, which says how many outputs. And given a machine with 90-day-old outputs, when it
  joins a group that keeps 7, or an agent lowers the clean-up and trun restarts, then none is deleted until it is
  confirmed.
- **CA-24** Given a `flutter test` and a build that fail, then the job says the code and shows the end of the output.

## Diseño

- `internal/panel`: the API of 7.3 and the panel's files embedded (`embed`), served by `trund`. HTML, CSS and
  JavaScript without dependencies or a build step; one module per screen. Live notices, over SSE.
- The session token: `trun panel` opens the address with a single-use code, after `#`, that expires in 30 s. The page
  swaps it for a token that it keeps in the storage of that address and port and sends in a header, without cookies: a
  cookie of `127.0.0.1` would reach any other local server, on any port. Live changes are read with `fetch`, not with
  `EventSource`, which takes no headers. Each download uses a single-use code that expires in 30 s. All the tabs share
  a single connection (`SharedWorker`), which also brings the live output: the browser opens at most 6 at once to one
  address. Only its fingerprint stays in `~/.trun/sessions.json` (0600). `Host` and `Origin` are checked too, and the
  page can only run its own code (`Content-Security-Policy`).
- Data from other machines arrives over the connection of 0002: each one sends its changes to the others. The digests
  of R-3 are sent when each job finishes, brought up to date when the connection comes back and stored in the history
  with the key of the machine of origin and that of the one that ran it; before there was only a name, so what is
  older is assigned to this machine.
- `config.Load` returned the factory values when the file was broken, and the service cleans as soon as it starts. It
  now keeps the last valid configuration in `~/.trun/config.valid.toml` and starts from it; the clean-up carries the
  days in use and those waiting to be confirmed. `~/.trun/config.seen.json` remembers the common settings the file
  had: only what no longer says the same has been changed by somebody. The CPU limits are validated and sent together.
- A change from the panel and the reading of `config.toml` go one after the other, and two truns writing it at once
  wait for each other. trund answers that it has stored the end of a job; if it does not get to say so, whoever
  launched it notes it.
- "Without being noticed": "Automatic" is `auto`; "Always as discreet as possible", `background` on Mac and the lowest
  CPU weight on Linux; "At full power", `none`. Each system translates it to its own (`mac_policy`, `linux_policy`).
- `internal/install` gives all the Claude Code folders (`claudeFolders`), read from the terminal's environment and not
  the service's.
- `internal/group` (0002) shares out the settings; each machine writes them in its `config.toml` with `config.Set`,
  which already applies them live. The cores for trun belong to each machine and are not shared out.
- Host Grotesk and JetBrains Mono fonts, both under an open licence (OFL), with its text beside them.
- Colours and measures: those of the mock-ups, as CSS variables in a single file.

## Plan de pruebas

The browser ones (`e2e/browser*_test.go`) open the screens in a real Chrome; with none installed, they are skipped.
`TRUN_SCREENSHOTS=folder` leaves an image of each.

| CA | Test |
|---|---|
| CA-1 | `e2e/panel_test.go::TestPanelLive` and `TestBrowserLive`, with eight tabs |
| CA-2 | `e2e/panel_test.go::TestPanelEnter`, `TestBrowserEnter`, `TestBrowserPortTaken`, and `TestSessions` in `internal/panel/panel_test.go` |
| CA-3 | `internal/panel/panel_test.go::TestScreensWithNothingFromOutside`, and `TestBrowserScreens`, which looks at each request |
| CA-4 | `e2e/browser_test.go::TestBrowserScreens`, and `TestColours` in `internal/group` |
| CA-5 | `e2e/panel_test.go::TestPanelLive` |
| CA-6, CA-7 | `e2e/panel_test.go::TestPanelPauseAndOrder` |
| CA-8, CA-24 | `e2e/panel_test.go::TestPanelResult` |
| CA-9 | `e2e/panel_test.go::TestPanelRelaunch`, `TestPanelRestart`, `TestPanelGoesOnAfterRestart`, `TestPanelCutOffOnStopping`, `TestBrowserOutput`, `TestLive`, and the two clicks in `TestBrowserLive` |
| CA-10, CA-19 | `e2e/panel_test.go::TestPanelLink`, `TestBrowserLink`, and manual: with both machines |
| CA-11, CA-23 | `e2e/panel_test.go::TestPanelSettings`, `TestPanelOldConfirmation`, `TestPanelConfigDeleted`, `TestPanelConfigWrittenOtherwise`, `TestConfirm` and `TestConfirmOffline` in `internal/group`, and the clicks in `TestBrowserKeyboard` and `TestBrowserUse`; random, `TestRandomCleanup`, and with a typo, without memory or at once, `TestPanelTypoAndNoMemory` and `TestPanelSettingsAtOnce` |
| CA-12 | `e2e/panel_test.go::TestPanelClaudeNotice` |
| CA-13 | `e2e/panel_test.go::TestPanelComesBack` and `TestBrowserLive` |
| CA-14 | `e2e/browser_test.go::TestBrowserScreens`, `TestBrowserStates`, `TestBrowserMoreStates`, `TestBrowserWithoutItsMachine` and `TestBrowserUse`; the mock-ups and the screenshots, manual |
| CA-15 | `e2e/browser_test.go::TestBrowserKeyboard` |
| CA-16 | `e2e/panel_test.go::TestPanelOffline`, and the screens of a machine that is down in `TestBrowserScreens` |
| CA-17 | `e2e/browser_test.go::TestBrowserScreens` and `TestScreensWithNothingFromOutside` |
| CA-18 | `e2e/panel_test.go::TestPanelLive` |
| CA-20 | `e2e/browser_test.go::TestBrowserKeyboard` |
| CA-21 | `e2e/panel_test.go::TestPanelHugeOutput` |
| CA-22 | `internal/history/history_test.go` and `TestPanelOffline` |

## Impacto

- **The session** tells the person from an absent-minded agent; it does not stop a malicious program already running
  as your user.
- **Who sees what:** the output of a machine's jobs is seen from all the linked ones.
- **Port 7878** on `127.0.0.1`, only for this machine.
- **Weight:** the fonts and the screens add less than 1 MB to the program.
- **Documentation:** `docs/SPEC.md` 1.4 (7.3 and section 8) and `AGENTS.md`.

## Preguntas abiertas

None: the doubts are in "Decisiones", to be seen together in the report.

## Decisiones

- **D-1** (la persona) Console or visual application? → Both in this block, with the same logic.
  - Por qué: "The visual one has to go in too. In this block it has to go in perfectly".
  - Otras opciones: B) the console now and the panel later, which was the proposal and is discarded.
- **D-2** (la persona) What style? → That of the approved mock-ups: no cards, one colour per project, light and dark, and the new logo.
  - Por qué: "a bit more minimalist and modern"; on seeing it, "It looks perfect to me, it looks great to me".
  - Otras opciones: B) November's mock-up.
- **D-3** (al escribirla, delicada) What is seen from each machine? → What belongs to all of them, the output of their jobs too (R-3).
  - Por qué: they are all yours, and that way it does not matter where you open it.
  - Otras opciones: B) each panel, only what is its machine's.
- **D-4** (al escribirla) "Pause" for one or for all? → For all; for one there is "Use" (R-6).
  - Por qué: the order and the settings hold for all of them too.
  - Otras opciones: B) only the machine where it is pressed.
- **D-5** (al escribirla, delicada) Can the panel put Claude Code's notice on other machines? → Yes, only on pressing it, with a backup (R-16).
  - Por qué: that way the agents on all of them ask for a turn. It changes a Claude Code file on each machine.
  - Otras opciones: B) doing it by hand on each one with `trun setup`.
- **D-6** (al escribirla) Browser or desktop application? → Browser.
  - Por qué: it is the same on every system and goes inside the same program.
  - Otras opciones: B) one application per system.
- **D-7** (ronda 1, delicada) Can it be opened from the phone? → Not yet: the narrow mock-ups are for a small window on the computer.
  - Por qué: it listens only on the machine itself, and opening it to the network is another security decision.
  - Otras opciones: B) being able to open it from the phone over Tailscale, with its own permission: it can be added later.
- **D-8** (ronda 1) Where is a finished job found? → In a list in History, with "Only the ones that fail". It adds something to an approved mock-up.
  - Por qué: in 24 hours, a 30-second test is a line that can be neither seen nor clicked.
  - Otras opciones: B) leaving only the timeline.
- **D-9** (ronda 1, delicada) What happens on relaunching? → It runs on its machine of origin with its terminal's environment; a script asks for confirmation (R-9).
  - Por qué: repeating a script may repeat what it did.
  - Otras opciones: B) only copying the command.
- **D-10** (ronda 1, delicada) In which Claude Code folders is the notice put? → In all those each machine uses (R-16).
  - Por qué: this Mac works with `~/.claude-work`; in `~/.claude` it would be of no use.
  - Otras opciones: B) only in the usual folder.
- **D-11** (ronda 2, delicada) Do you have to press "Save" in Settings? → No: it is saved by itself on leaving the field. Except lowering the clean-up days, which deletes outputs and asks for confirmation (R-15).
  - Por qué: it is one step less, and everything else is undone just as easily.
  - Otras opciones: B) a "Save" button.
- **D-12** (ronda 2, delicada) What do the others know about a machine that is off? → A digest of each job it finished: command, project, result and time; not the output (R-3).
  - Por qué: that way the day's figures do not change when one is switched off.
  - Otras opciones: B) storing nothing and saying all of its own is missing.
- **D-13** (ronda 2, delicada) And if `config.toml` has a typo? → Nothing changes on any machine, and there is a notice (R-24).
  - Por qué: today the factory values would come back, and the clean-up would delete outputs on all of them.
  - Otras opciones: B) what is edited by hand holds only on that machine.
- **D-14** (al escribirla) Can an agent change everyone's settings? → Yes, with `trun config set`, except what deletes data (R-21, R-24).
  - Por qué: it is seen in the panel and can be undone.
  - Otras opciones: B) making that only for a person too.
- **D-15** (ronda 3, delicada) Who can cause old outputs to be deleted? → Only a person, and it holds for all the machines of that moment and for that lowering, not for a later one, even if it is to the same days (R-25).
  - Por qué: it is the only thing in Settings that cannot be undone.
  - Otras opciones: B) warning in the "yes" of linking, which does not cover the other ways.
- **D-16** (al programar) Who has asked to keep fewer days? → It is not said: "Somebody has asked to keep…".
  - Por qué: it may come from an agent, the file or another machine, and trun does not know who edited the file.
  - Otras opciones: B) saying "An agent", which would sometimes be false.
- **D-17** (al programar) What does "No" do with a pending clean-up? → It goes back to the days there were, on all the machines.
  - Por qué: otherwise the notice would stay there for ever.
  - Otras opciones: B) hiding the notice and leaving it pending.
- **D-18** (al programar) What does Now show with a single machine and no jobs? → The "First time" mock-up, with its little bars and the command to launch.
  - Por qué: trun is already useful with a single machine, and that way it shows.
  - Otras opciones: B) only the three steps for linking.
- **D-19** (al programar) Where is the browser's session closed? → In Settings, under "This browser".
  - Por qué: the session lasts 30 days, and on a borrowed machine you need to be able to close it.
  - Otras opciones: B) waiting for it to expire.
- **D-20** (al programar) If a machine goes down with several jobs, which link does the notice carry? → The history, and it says which ones are relaunched by themselves.
  - Por qué: with a link to just one, the others are not seen.
  - Otras opciones: B) one notice per job.

- **D-21** (al programar) How is trun installed on another machine if there is already one to link? → With "Install trun on another machine", always in Link machines.
  - Por qué: with the list full there was no way to get to the line you paste.
  - Otras opciones: B) only with the list empty.
- **D-22** (al programar) Does cryptography check that whoever answers is trun before it gets the session token? → No: it looks whether it is its page.
  - Por qué: it avoids giving it to another server that takes the port. One made on purpose could read it from the browser anyway, with any design: it shares the address.
  - Otras opciones: B) a challenge and its answer on each connection.
- **D-23** (al programar) And if `config.toml` is written in a way trun cannot change? → The change holds on all of them and the file stays as it is (R-24).
  - Por qué: rejecting it left that machine unable to go back to a value its file already had.
  - Otras opciones: B) not letting it be changed from the panel; C) rewriting the whole file, and losing its comments.

## Solución

- `internal/daemon` gathers what it knows of all of them: `snapshot.go` (the state seen), `digests.go` (the finished
  jobs the machines send each other), `query.go` (asking another machine for something), `output.go`, `notices.go` and
  `days.go` (the clean-up in use and the pending one).
- `internal/panel` is only the door: `session.go` (who gets in), `api.go` and `machines.go` (the routes), `live.go`
  (the changes, over one connection per browser). `daemon` does not know it: it is hooked in with `daemon.Panel`.
- `internal/panel/web` is the screens, one module each on top of `base.js`, which paints without dependencies and
  never turns a text into HTML. `worker.js` is the connection the tabs share.
- `internal/config` translates the file's errors to "line 15: the value of cpu_high is not valid", without repeating
  the value, which could be a secret, and keeps the last valid configuration.

## Resultado

Programmed, not closed. The gate passes and, on the Ubuntu, the same tests, with Chrome on both. What is left is for
the person to accept the screenshots (CA-14), and the harness matter told in 0002.

## Registro del ciclo

| Fecha | Fase | Resultado |
|---|---|---|
| 2026-12-25 | análisis | No panel or API; the service already has the data through its socket. The approved design changes the whole of section 8 |
| 2026-12-25 | especificación | The person approves the design: "It looks perfect to me, it looks great to me. Yes, all of it, go ahead". 21 rules and 17 criteria, taken from the 23 mock-ups. It comes out of 0002 |
| 2026-12-25 | ronda 1 | 4 serious and 6 important, all accepted, and 5 of the 6 minor ones. Serious: two jobs with the same number on different machines; a newly installed machine could delete the others' settings; an agent could get round "only a person" with the token; and "Relaunch" could run a command with its secret covered or repeat a script. 22 rules and 21 criteria remain. Five mock-ups change: History, Notices, Linking, Install and First time. The serious ones call for another round |
| 2026-12-25 | ronda 2 | 2 serious and 4 important, all accepted, and the two clashes with other documents. Serious: with a machine off, the history lost all of its own and did not say so; and a typo in `config.toml` could delete the settings and the outputs of all the machines. The session stops using cookies. 24 rules and 24 criteria remain. The serious ones call for a third |
| 2026-12-25 | ronda 3 | 2 serious and 2 important, all accepted. Serious: with a typo in `config.toml`, a restart would have deleted outputs; and so would linking to a group that keeps fewer days. 25 rules and 24 criteria remain. It is the last round: no new reviewer has read these fixes |
| 2026-12-25 | aprobación | "yes, you have the ok", in answer to "Do you give me the OK to program these three specifications, and to copy trun to your Ubuntu over SSH and run its tests there?", after seeing the summary with the most delicate decisions |
| 2026-12-25 | desarrollo | Programmed, with D-16 to D-20. Looking at the screens in the browser fixes, among others, overflows in the journey, the `config.toml` errors in English and without their line, machine names with an invented capital and a red with little contrast |
| 2026-12-25 | pruebas | Each criterion with its test, also in a real Chrome: 14 screens and 9 states, wide and narrow, with nothing overflowing, the contrast measured and everything within reach of the Tab key |
| 2026-12-25 | revisión, vuelta 1 | Four reviewers (code, spec, screens and documentation). All fixed and with a test. Serious, 4: an old confirmation let outputs be deleted later; confirming one setting confirmed another that had not been seen; and with `config.toml` deleted, any change gave everyone back the factory settings. Important: the live output got stuck on opening or reloading, blank with a burst and halfway after a cut-off; "Cancel" turned into "Relaunch" under the pointer; what was relaunched died when trund restarted; a job that went through a restart stayed "cancelled" on the others; and a `config.toml` with dotted keys got spoilt. The new tests bring out two more: on linking it did not say it has to be accepted on the other machine, and a false "another version" notice on connecting. Hence D-21 and D-22. Other cases: `grep -rn "ConfirmCleanup(" internal` → 2 uses, both with the days seen; `grep -rn "Default()" internal` → 3 uses, none with the factory ones; `grep -rn "io.Copy(" internal/panel` → 2, 1 more fixed (following over the API); `grep -rn "Setsid: true" internal` → 5, only the relaunch one wrote to trund; `grep -rnE "live\.\w+ = " internal/panel/web` → 6, all in `app.js`, in order; `grep -rn "key: 'yes'" internal/panel/web` → 1, with no other question in its place |
| 2026-12-25 | revisión, vuelta 2 | A new reviewer of the code: 1 serious, 3 important and 5 minor, checked and fixed, each with its test, which fails with the earlier code. Serious: what was confirmed on an offline machine held for another that had joined meanwhile, and deleted its outputs. Important: after restarting trun, the live output was taken as finished; raising the days of one setting confirmed the pending lowering of the other; and a `config.toml` trun cannot change gave everyone back the old settings on restarting. Minor: the clean-up notice did not go with a machine off; a rejected change was saved; a typo could leave the file worse; what ended with trun stopped was recorded as cancelled; and whoever asked for an update at the same time got no answer. Other cases: `grep -rnF 'Confirmed(' internal` → 5, all with the machine asked about; `grep -rnF 'network.Adjust(' internal` → 3, and only one sent what the file had without looking whether it had changed; `grep -rnF 'T: "done"' internal` → 5, 1 after having run, the one that got lost; `grep -rnE "^ +changes(\(|:)" internal/panel/web` → 6, 4 more fixed: History, a machine, Settings and Link, if opened with trun stopped, were not brought up to date when it came back |
| 2026-12-25 | revisión, vuelta 3 | Another new reviewer, only of what changed: 1 serious, 3 important and 6 minor; all fixed but one, with a test. Serious: whoever lost their group's data and linked again could delete outputs without being asked. It was the third time in R-25: now there are random stories (`TestRandomCleanup`), which found another way and fail without each part of the fix. Important: correcting a typo gave everyone back the old settings if trun did not remember what the file said; two changes at once lost one; and a script cut off when trund stopped was recorded as cancelled. Minor: an update asked for twice, the settings lost with a typo and no group, D-23, a field with days not saved and the focus on another question. The new tests bring out three more: a change from the panel could go back, the question about the days came out twice and it said "Saved" when it was not. Not fixed: of two lowerings confirmed on two machines with no connection, one holds and the other is asked about again. Other cases: `grep -rnF 'network.Adjust(' internal` → 3, all three in line now; `grep -rn 'SetSeveral(' internal` → 3, where every write goes through. It is the last one: no new reviewer has read these fixes |
| 2026-12-25 | puerta | `harness gate feature` in green, with the panel's tests in Chrome; the same ones on the Ubuntu, and without data races |
