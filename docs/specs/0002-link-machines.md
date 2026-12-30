# 0002 · Link your machines with your account and connect them over the Wi-Fi rather than over Tailscale

**Estado:** en desarrollo
**Asked by:** Joaquín, in the conversation · **Date:** 2026-12-25 · **Branch:** `feat/link-devices`

It is one of three that are approved together: this one, [0003](0003-jobs-on-other-machines.md) (the jobs run on the
other machines) and [0004](0004-panel.md) (the panel).

## Análisis

What was asked, in their words: "have it use tailscale in case the local connection is not there […] but if we are
both connected to the same Wi-Fi, have it use the connection of the local Wi-Fi to transfer things, to avoid data
going out"; "I think it would be great to have a CLI of our own too"; "I have the application here, I have the
application there, with my account, I connect them and that's it"; and, on seeing the first design, "the application
has to abstract itself from the operating system […] the idea would be to be able to link 2, 3, 4 devices, Mac,
Windows, everything".

**What there is today.** The local core (H1) works on a single machine. There is nothing about networks: neither a
connection between machines nor accounts. The list of machines is read from `config.toml`
(`internal/config/config.go:49`) and only `trun doctor` uses it, to test SSH (`internal/install/doctor.go:65`). trun
has never been run on Linux, nor really registered as a service (`docs/results/h1.md`).

**Checked on 2026-12-25:**

- The Mac and the Ubuntu are on the same Wi-Fi and in the same Tailscale account. On each one,
  `tailscale status --json` gives the list of the others, with their owner, their system and whether they are online;
  `tailscale whois <ip>` says whose an incoming connection is. That is enough to know which machines are yours, with
  no server of our own.
- On the same Wi-Fi, Tailscale usually goes direct over it; if it does not manage to, it goes through its relays on
  the internet. That is the case to avoid, and it is why trun connects over the Wi-Fi by itself.
- With SSH, which was the earlier plan, each system turns it on in its own way, Windows does not have it on, and on
  the Ubuntu Tailscale SSH asks for a confirmation in the browser every so often. With a connection of our own none of
  that comes up.
- The service of the Ubuntu stops when the session is closed (`Linger=no`).
- Port 7879 is free on the Mac, and its firewall is off.

## Alcance

**In:** installing trun on another machine with one line, `trun link` and `trun unlink` for as many machines as
wanted, the connection of their own between them, the choice of network, updating a machine that has another version,
and `trun` on its own as a menu.

**Out:** which job goes to each machine and how the code is copied (0003); the screens (0004); machines without
Tailscale or belonging to someone else; Windows, which is programmed right afterwards (D-9).

## Reglas

Installing on another machine:

- **R-1** A machine with trun gives a line to install it on another one, which works with `curl` or with `wget`:
  `(curl -fsSL U || wget -qO- U) | sh`, with U = `http://<its Tailscale address>:7879/install`. It only serves it over
  Tailscale and to machines of the same account. It leaves `trun` in `~/.local/bin` and its service starting by
  itself, without the notice for agents and without an administrator; it refuses to run as root. If it is cut off, it
  leaves nothing half done. It does not replace a newer version or touch any configuration already there. If that
  folder is not in the PATH, it gives the line that is missing. Since [0013](0013-setup-and-agents-cli.md) (R-8) it ends by
  asking whether to add the notice for agents and the instructions.
- **R-2** The installed machine can in turn install others: each one keeps the program for every system trun supports.
  The build leaves them on the first one, R-1 on the rest, and R-13 renews them. On a system it does not support
  (today, Windows), the line says so and leaves nothing.
- **R-3** On Linux, the service is set to stay alive with no session open. If the system asks for an administrator for
  that, the installation ends all the same, gives the command, and `trun doctor` and the panel keep reminding of it.

Linking:

- **R-4** `trun link` shows the machines of your Tailscale account with their state: on your same Wi-Fi, over
  Tailscale, has no trun yet, off, already linked, does not answer, has a trun that is too old, or does not accept and
  has to be linked from there. The person ticks the ones they want and confirms once. Machines of another owner,
  tagged ones (they have no owner) and phones do not come out.
- **R-5** If Tailscale is missing or not signed in, the missing step is said and nothing is changed.
- **R-6** Before the "yes" it is said what is being allowed: running jobs and copying the code from each other. Only a
  person links and unlinks, in a terminal or in the panel; with an agent or without a terminal, trun returns 2 and
  says that the person has to do it.
- **R-7** The first contact with a machine from outside the group is always over Tailscale. The one that receives asks
  its own Tailscale whose the connection is and rejects any that is not of its same account; that is when the keys are
  exchanged. Nobody gets into a group over the Wi-Fi without being introduced by a machine that is already in it
  (R-9).
- **R-26** The one that receives accepts without asking only the machine it was installed from, as long as it has not
  been linked with anyone. Any other one of the account needs a "yes" from a person on the one that receives: in its
  panel or in its next `trun` in a terminal. The one that asks says so ("Accept it on that machine") and waits for 5
  minutes.
- **R-8** On being installed, each machine creates a key of its own for trun, which never leaves it and only its owner
  can read. Once they are linked, everything is encrypted and both check the other's key on every connection, over any
  network. With an unknown key the handshake is cut off without giving it any data of trun's; one that has been
  removed is only told that it is no longer in the group. Apart from that, the port only serves R-1 and R-7.
- **R-9** Linking is done once and they all know each other: the new one gets into the group with all the ones that
  were already there, and they accept it on the word of the one they already knew, over any network. One that is off
  finds out when it comes back. If the new one already had others linked, they get in too. The settings and the order
  of the group that already exists win. If neither had a group, those of the one that has changed any; if both or
  neither, those of the machine it is linked from. The ones that get in go behind, in their own order. Before the
  "yes", all the ones that get in are named, and whose settings stay. When two groups are joined, whoever is unlinked
  on one of the two sides does not get in, and that is said. Each machine keeps the order and the settings it had
  before getting in.
- **R-10** Every machine that gets into a group without having started it says, in its panel and in the next `trun` in
  a terminal, who linked it, with "It wasn't me". That button separates the two sides that link had joined, whether or
  not there were others before or after: each machine stays with the ones on its side and with the ones that side has
  linked later, without the ones unlinked since then, and the ones on the other side are removed from it. Only the
  ones that got in through that link get back the order and the settings they had before. The one where it is pressed
  accepts no more links until somebody links from it, and whoever tries is told so. The notice stays until a person
  closes it.
- **R-11** Each machine is linked on its own: if one fails, the others stay, and the one that fails leaves nothing
  half done. It is said why and what to do: it has no trun, it is off, it does not answer (firewall or Tailscale
  policy) or its version is too old. Cancelling leaves linked the ones that had already finished.
- **R-12** At the end, the service of each machine (not the console) tests the connection for real and shows which
  network it goes over and how long it takes. If they are on the same Wi-Fi and it still goes over Tailscale, that is
  a notice with the likely cause: the "Local Network" permission of macOS, the firewall of the other one or a Wi-Fi
  that isolates its devices. The same Wi-Fi means the same address range and the same router; if that is not known,
  nothing is claimed and there is no notice.
- **R-13** If two machines have different versions of trun, no jobs are sent between them and there is a notice; the
  group (joins, removals, order and settings) is still kept up to date. "Update it" in the panel, or repeating
  `trun link`, updates the older one from the newer one, with the programs of R-2, when it finishes what it has
  running. Never the other way round, and never by itself.
- **R-14** Each machine comes out with its Tailscale name, which can be changed; the name holds on all of them. It is
  not repeated: one that gets in with a name already used gets a number added ("PC 2"), and when it is changed by hand
  to a used one, that is said and it is not saved. `--host` accepts it without telling capitals from small letters.
- **R-15** If a machine is reinstalled and loses its key, linking it again replaces the earlier one and keeps its name
  and its place in the order.

Unlinking:

- **R-16** `trun unlink <machine>` removes it from all of them, with a confirmation. If it has jobs running, it names
  them; on confirming, they are cut off and 0003 applies (R-24 and R-25). It offers to delete the copies of your code
  that it has; if that is not ticked, they stay. With the name of this same machine it is "Leave the group": it stays
  on its own, with its settings, and remembers just enough about the others to tell them when it sees them.
- **R-17** An unlinked machine is rejected over any network, also if it tries to resume an earlier connection, and the
  ones it had open are cut off on unlinking it. The removal wins over any other change of that machine made somewhere
  else; only a later link, confirmed by a person, overrides it, and that one always works. A machine of the group that
  has not found out yet goes on accepting it until it talks to another one that has.
- **R-28** If a machine of the group does not recognise this one (it lost its list, or a link was undone while it was
  away), it is not retried for ever and nothing is deleted: "it does not know this machine" comes out, and that it has
  to be linked again.
- **R-27** On coming back, one that was off finds out what happened and does by itself only what is called for: if it
  has been unlinked, it empties its list, deletes the copies if that was asked for and says so; if a link was undone,
  it stays with the ones on its side (R-10); if another one left, it removes only that one.

Choosing the network:

- **R-18** trun listens on a single port, 7879 (`[network] port`, the same on all of them). With nothing linked, only
  on the Tailscale address; if Tailscale is not ready yet, it waits and listens when it appears. With machines linked,
  on all networks. If it is taken, `trun doctor` and the panel say by whom.
- **R-19** Addresses are discovered by themselves: each machine announces its own and its `.local` name is added.
  Nobody types an IP, and nothing breaks when it changes.
- **R-20** The Wi-Fi and Tailscale are tried at the same time. If the Wi-Fi opens at most 500 ms later, it is given up
  to 2 s to check the key, and it is used. Tailscale, only if the Wi-Fi does not answer.
- **R-21** While going over Tailscale, the Wi-Fi is tried again every 30 s and when the network changes, and it
  switches to it as soon as it answers. A running job does not change network.
- **R-22** It is enough for one of the two to be able to open the connection for it to work both ways.
- **R-23** The machines greet each other every 5 s. After 15 s of silence, the machine is left as "Offline since
  hh:mm"; it comes back by itself.
- **R-24** `trun status`, `trun top` and the summary of each job say which network it goes over: `local Wi-Fi` or
  `Tailscale`. The detail of the machine also says whether Tailscale goes direct or over the internet.

Menu:

- **R-25** `trun` on its own, in a terminal and without an agent, shows the state and a menu: watch live, link
  machines, change the order, pause or resume, open the panel and leave. With an agent or without a terminal, the help
  and 2, as until now.

## Criterios de aceptación

- **CA-1** Given the Mac with trun and the Ubuntu without it, when I paste the line on the Ubuntu, run `trun link` on
  the Mac and confirm, then in less than 5 minutes they are linked and the test of R-12 says network and time, without
  having typed any IP or password or confirmed anything else on the Ubuntu. With 0003, `trun --host <ubuntu> hostname`
  from a project answers with its name.
- **CA-2** Given both on the same Wi-Fi, when 50 MB are copied, then they go over the local address and the counters
  of the Tailscale interface go up by no more than 1 MB.
- **CA-3** Given a linked machine, when the Wi-Fi stops answering, then the next connection goes over Tailscale
  without touching anything; and when it comes back, it is used again within 40 s.
- **CA-4** Given an impostor at the local address of a machine, with another key, then it is rejected and receives
  nothing; and a stranger that calls over the Wi-Fi receives no data of trun's: neither name, nor version, nor
  machines.
- **CA-5** Given a request to link that arrives over the Wi-Fi, from another account or from a tagged machine, then it
  is rejected and no trace is left in the list.
- **CA-6** Given three machines A, B and C, when from A I link B and then C, then B and C know each other without
  doing anything on them; and if B was off, it knows in less than 15 s after it comes back.
- **CA-7** Given two groups of two machines with different settings and a repeated name, when I link one of each, then
  the screen names the four of them and says whose the settings are before the "yes"; and the four are left together,
  with those settings, the order of R-9 and different names.
- **CA-8** Given a machine that has just been linked, when I press "It wasn't me", then it disappears from all of
  them, the others stay together and it rejects another link until it is done from it. With two groups of two, also if
  one is off, each group goes back to how it was, with its settings, and nobody keeps access to the other; and one
  unlinked in the meantime does not get back in. And if B linked D afterwards, when on B I undo the link of A, then B
  and D stay together, A does not get into either of the two and keeps the ones it already had.
- **CA-9** Given three ticked machines and one that does not answer, when I link, then two are left working, the third
  one says what to do and is not left in any list.
- **CA-10** Given `trun` without arguments, in a terminal it opens the menu; without a terminal, or with an agent, it
  returns 2 with the help. In those two cases `trun link` and `trun unlink` return 2 without changing anything; and
  through the API, with the local token and without the panel's session, 403.
- **CA-11** Given a machine without Tailscale or not signed in, when I run `trun link`, then it says the missing step
  and changes nothing.
- **CA-12** Given two machines on the same Wi-Fi and the service of one without permission to go out to the local
  network, then they connect over the Wi-Fi with the other one opening; and if neither can, they go over Tailscale and
  the summary says the likely cause. With the same range and another router, it is not said that they are on the same
  Wi-Fi.
- **CA-13** Given two different versions, then no jobs are sent and there is a notice; and on updating, the old one is
  left with the new version without cutting off what it had running.
- **CA-14** Given a machine that is off, when I unlink it, then it disappears from the others; and on being switched
  on it is rejected, also if it kept an earlier encrypted session, empties its list and says so. A connection it had
  open is cut off. Afterwards it can be linked again.
- **CA-15** Given the linked Ubuntu, when I restart it and nobody signs in, then it comes out connected again by
  itself.
- **CA-16** Given a machine with trun, when `/install` is requested over the Wi-Fi or from another account, then it is
  not served; and as root, on a system without a program or when the download is cut off halfway, it says so and
  leaves no files.
- **CA-17** Given a machine that is reinstalled, when I link it again, then it does not come out twice and keeps its
  name and order.
- **CA-18** Given a machine with nothing linked, then port 7879 only listens on the Tailscale address.
- **CA-19** Given a linked machine, when I launch one job over the Wi-Fi and another over Tailscale, then
  `trun status` and the summary say the network of each one.
- **CA-20** Given a machine of the account that is not the one it was installed from, when it asks to link, then it
  does not get in until somebody accepts it on the one that receives; and with no answer in 5 minutes, nothing is
  left.
- **CA-21** Given two machines with an hour of difference in their clocks and no connection between them, when I
  change the order on one and link a third one on the other, then on coming back both changes are kept on all of them.
- **CA-22** Given a machine with jobs running and copies of code, when I unlink it, then they are named beforehand;
  and the copies are deleted only if I ticked it.
- **CA-23** Given a machine that stops answering, then after 15 s "Offline since hh:mm" comes out; and when it comes
  back, it disappears by itself.
- **CA-24** Given port 7879 taken by another program, then `trun doctor` says which one, and the jobs of this machine
  go on working.
- **CA-25** Given three machines and two of them with no connection to each other, when one unlinks the third and the
  other renames it twice, then on coming back the third one is still out on all of them. And an old removal does not
  throw out a machine that is linked again.
- **CA-26** Given a machine that leaves the group with the others off, then on coming back they remove it and stay
  together.
- **CA-27** Given a machine just installed with the factory settings and another one with its own changed, when I link
  from the new one, then those of the other one stay.

## Diseño

- `internal/network`: machines of the account (`tailscale status` and `whois`, with `--json`), local addresses and
  choice of network. The choice is a pure function over connection attempts, like `internal/plan`.
- `internal/channel`: the connection of our own. TLS 1.3 from the standard library with an Ed25519 certificate per
  machine and the other's key pinned; no authorities. The key is checked in `VerifyConnection`, which Go also runs on
  resuming, and session tickets are off: with `VerifyPeerCertificate` a removed machine could get in again (checked).
  Each pair has one control connection, with JSON messages one per line, and one per job (with its copy). If one
  cannot dial, it asks over the control connection for the other one to dial (R-22). The first byte tells TLS from the
  installer (HTTP), which is only served if `whois` says it is of the account.
- `internal/group`: `~/.trun/group.json` (0600) with the machines, their keys, their names, the order and the settings
  they share. It is merged datum by datum (each machine, the order, the pause, the colour of each project, each
  setting, and the two CPU limits as a single one) with a counter that goes up with every change, not with the time;
  in a tie, the key of the machine decides. Whether a machine is in the group or not is a datum apart from its name
  and from "Use": a removal wins over another change and only a join confirmed later overrides it. When two groups are
  joined, everything the confirmation screen shows is written down as a new change, above the counters of both, which
  cannot be compared. The answer to a removed key carries the reason: unlinked, link undone or left (R-27). Each link
  is remembered as the union of two machines: undoing one removes that union and leaves two sides, without restoring
  any snapshot; when one is removed, the ones it joined stay joined to each other. The order and the settings from
  before getting in are kept in `~/.trun/group.before.json`.
- `internal/link`: the steps of R-4 to R-17, without a terminal or HTTP. The CLI and the panel use them.
- `internal/install`: the script of `/install`. `internal/programs`: the programs per system in `~/.trun/bin/`, with
  the version of each one. A new `Makefile` compiles for Mac (arm64) and Linux (amd64 and arm64), with the version
  number and the date of the commit (or the time, if there are uncommitted changes), and `make install` leaves them
  there. The script carries the public key of the machine that serves it: that is how the new one knows whom to accept
  without asking (R-26).
- `internal/cli/menu.go`: arrows and ticks on top of `golang.org/x/term`, which is already used. No new dependency.
- The router is recognised by its hardware address: `scutil` on Mac and `/proc/net/arp` on Linux (both checked). The
  machines tell it to each other, also on first contact; if it is not known, "on your same Wi-Fi" is only claimed when
  Tailscale already goes direct over a local address.
- `tailscale` is looked for in the PATH and, on Mac, also inside the application.
- `config.toml` loses the list of machines and gains `[network] port`; `trun doctor` no longer tests SSH and rsync.
  `trun peer` never comes to exist.

## Plan de pruebas

CA-2, CA-3, CA-13 and CA-19 are tested here with the connection test of R-12 and are closed with real jobs in 0003.

| CA | Test |
|---|---|
| CA-1 | manual: the real Mac and the real Ubuntu, timed |
| CA-2 | manual: counters of the Tailscale interface before and after |
| CA-3 | `internal/network/network_test.go` and `e2e/machines_test.go`; and manual: switch off the Wi-Fi of the Ubuntu |
| CA-4 | `internal/channel/channel_test.go` |
| CA-5 | `internal/link/link_test.go`, with a test `whois` |
| CA-6 | `internal/link/link_test.go` and `e2e/machines_test.go`, with three `trund` on different ports; and `internal/group/random_test.go`, with random changes among several |
| CA-7 | `internal/group/group_test.go` |
| CA-8 | `internal/link/link_test.go`, `internal/link/removals_test.go`, `internal/group/group_test.go` and `e2e/machines_test.go` |
| CA-9 | `internal/link/link_test.go` and `internal/link/removals_test.go` |
| CA-10 | `e2e/machines_test.go` and `e2e/removals_test.go`; the part of the API, in 0004 |
| CA-11 | `internal/link/link_test.go` |
| CA-12 | `internal/link/removals_test.go`, `internal/network/network_test.go`, `e2e/machines_test.go` and manual: with both machines |
| CA-13 | `e2e/machines_test.go` and `e2e/removals_test.go` |
| CA-14 | `internal/link/removals_test.go` and `internal/channel/channel_test.go` |
| CA-15 | manual: restart the Ubuntu, giving notice first |
| CA-16 | `e2e/install_test.go` |
| CA-17 | `internal/group/group_test.go` |
| CA-18 | `e2e/machines_test.go` |
| CA-19 | `e2e/machines_test.go`, `e2e/remote_test.go` and manual: with both machines |
| CA-20 | `internal/link/link_test.go`, `internal/link/removals_test.go` and `e2e/removals_test.go` |
| CA-21 | `internal/group/group_test.go` |
| CA-22 | `e2e/removals_test.go` |
| CA-23 | `e2e/machines_test.go` |
| CA-24 | `e2e/machines_test.go` |
| CA-25 | `internal/group/group_test.go` |
| CA-26 | `internal/link/link_test.go` and `internal/link/removals_test.go` |
| CA-27 | `internal/group/group_test.go` |

## Impacto

- **Security:** a linked machine can run commands on the others as your user; that is what it takes to send it jobs. A
  new port is opened on each machine, which without a linked key gives nothing (R-8).
- **What R-6 cannot prevent:** that only a person does it is a brake against an agent's carelessness, not a barrier
  against a malicious program already running as your user.
- **Service:** `trund` is left installed and starting by itself on all the machines.
- **Agents of the other machines:** they are not obliged to use trun until "Add to all" is pressed (0004) or
  `trun setup` is run there.
- **Documentation:** `docs/SPEC.md` 1.4, an ADR for the channel of our own, `AGENTS.md`, `CLAUDE.md` (today it says
  "over SSH") and a README with the installation.

## Preguntas abiertas

None: the doubts are in "Decisiones", to see them together in the report.

## Decisiones

- **D-1** (al escribirla, delicada) What is "my account"? → The Tailscale one, which you already have on both machines (R-4, R-7).
  - Por qué: it identifies your machines without creating another account, without a server and at no cost.
  - Otras opciones: B) an account of trun's own, which means setting up and maintaining a server; C) a single-use code, without an account.
- **D-2** (la persona, delicada) How do the machines talk? → Over a connection of trun's own, encrypted, with one key per machine and a new port; no longer over SSH (R-8, R-18).
  - Por qué: that way the system does not matter, and passwords, lines of keys and confirmations disappear. Approved: "It looks perfect to me, it looks great to me. Yes, all of it, go ahead".
  - Otras opciones: B) stay with SSH, which has to be turned on by hand on each system.
- **D-3** (ronda 4, delicada) Does it have to be accepted on the other machine too? → No, if it was installed from the one that links, which is the usual case; any other one, yes (R-26).
  - Por qué: "with my account, I connect them and that's it", without any program on any machine of your account being able to get into the others with nobody seeing it.
  - Otras opciones: B) always accept without asking, with only the notice; C) always ask.
- **D-4** (la persona) How many machines? → As many as you like; they are linked once and they all know each other (R-9). It is tested with up to 8 (RNF-23).
  - Por qué: "the limit being whatever I can link".
  - Otras opciones: B) in pairs, repeating the linking on each one.
- **D-5** (al escribirla) How does trun get to the other machine? → With a line you paste there, given by one of yours over Tailscale (R-1). Tailscale has to be there first.
  - Por qué: without SSH nobody can copy it from outside, and this way it does not have to be published on the internet.
  - Otras opciones: B) publish it on GitHub or on a website and download it from there.
- **D-6** (al escribirla, delicada) Who can link? → Only a person, in a terminal or in the panel, never an agent (R-6).
  - Por qué: linking opens access between your machines.
  - Otras opciones: B) allow an agent to do it with an option.
- **D-7** (al escribirla, delicada) What is left on an unlinked machine? → It always loses access; the copies of your code are deleted only if you tick it (R-16).
  - Por qué: files on another machine are not deleted without asking.
  - Otras opciones: B) always delete them.
- **D-8** (al escribirla) What if they have different versions of trun? → No jobs are sent and there is a notice; it is updated with one click (R-13).
  - Por qué: it avoids strange failures between versions, and nothing installs itself.
  - Otras opciones: B) update without asking; C) a button to update them all at once.
- **D-9** (al escribirla) When does Windows arrive? → It is programmed right after Mac and Linux, when there is a Windows to test it on. The connection and the screens already allow for it.
  - Por qué: starting, limiting and terminating processes there is different code, which cannot be taken as good without running it.
  - Otras opciones: B) all three at once; C) on Windows, only inside WSL.
- **D-10** (al escribirla) What about a machine without Tailscale? → It cannot be linked; once linked, it works over the Wi-Fi even if Tailscale is off.
  - Por qué: it is what proves that the machine is yours.
  - Otras opciones: B) a single-use code for those machines, which can be added later.
- **D-11** (ronda 4, delicada) What does "It wasn't me" undo? → The whole link, also if it joined two groups (R-10).
  - Por qué: otherwise, a machine of yours would stay linked with someone it should not.
  - Otras opciones: B) not allow groups to be joined.
- **D-12** (ronda 4) What if things are changed on two machines with no connection between them? → Both changes are kept; if it is the same setting, the one that has been changed more times, without looking at the clock (design of `internal/group`).
  - Por qué: the clocks of two machines never match, and a join cannot be lost.
  - Otras opciones: B) look at the time and give a notice if they differ.
- **D-13** (ronda 5, delicada) On linking, which settings stay? → Those of the group that already exists; if there is no group, those of the machine that has changed any; in doubt, those of the machine you link from. It is said beforehand (R-9).
  - Por qué: so that a machine just installed does not wipe the settings of the others.
  - Otras opciones: B) ask about each difference.
- **D-14** (al escribirla, delicada) On which networks does it listen? → On all of them, once something is linked; whoever has no key is told nothing (R-8, R-18).
  - Por qué: that way it works at home, at the office or over a cable without setting anything up.
  - Otras opciones: B) only on the networks where there is another machine of yours.
- **D-15** (al escribirla, delicada) Who can remove whom? → Any of your machines, any other one (R-16).
  - Por qué: it serves to throw out a lost or stolen one from whichever you have at hand.
  - Otras opciones: B) that it also has to be confirmed there.
- **D-16** (ronda 5, delicada) What wins if one unlinks a machine and another one, with no connection, changes something of it? → The removal, always (R-17).
  - Por qué: otherwise, a stolen machine could get its access back by itself.
  - Otras opciones: B) that the machine needs a new key to come back.
- **D-17** (al escribirla) Does a job that started over Tailscale switch to the Wi-Fi if it comes back? → No: it ends the way it started; the next one already goes over the Wi-Fi (R-21).
  - Por qué: changing halfway can cut the job off.
  - Otras opciones: B) switch the output to the Wi-Fi while it runs.
- **D-18** (al programar) What if `config.toml` is changed with trun stopped? → It counts as a change made on that machine at start-up, and it reaches the others.
  - Por qué: otherwise, on talking to the group again, what you have just written would be lost in silence.
  - Otras opciones: B) that those of the group always win.
- **D-19** (al programar, delicada) What if two groups are joined and one had unlinked a machine of the other? → That one does not get in, and it is said before the "yes" (R-9).
  - Por qué: joining groups cannot give access back to someone you threw out.
  - Otras opciones: B) that it gets in, because it is in the other group.
- **D-20** (al programar) What happens with a machine that has lost its list and that the others go on calling? → "It does not know this machine" is said and it is linked again by hand (R-28).
  - Por qué: accepting it automatically would mean letting in anyone who loses the list.
  - Otras opciones: B) introduce it again without asking.

## Solución

As in "Diseño". What cannot be seen there:

- The control connection lives in `internal/link/control.go`: each machine dials the others and, if two connections
  cross, both keep the same one (the Wi-Fi before Tailscale and, if not, the one dialled by the machine with the lower
  key).
- On linking, the one that starts it stores the union and waits for the other's "ok"; if it does not arrive, it undoes
  it. If the other one had stored it, it finds out on talking to it: nothing is left half done, with no need for a
  third one.
- `trund` reads the group before serving anyone and talks to Tailscale afterwards: starting still takes the same time.
- The mark "a person asks for it" is set by the console after checking that there is a terminal and no agent; without
  it, `trund` refuses to link, answer, undo, unlink, update and whatever deletes or changes something on others
  (`onlyPerson`).
- `scripts/test-on.sh` compiles the tests here and runs them on another machine over SSH, without installing anything
  on it.

- The one that leaves first tells what it knows about the group, and on first contact the whole document is sent: that
  way a removal does not depend on whoever made it still being on.
- On Linux, the program does not resolve `.local` names (it is built without cgo): there, the addresses the other
  machine announces are what counts.
- **Known limit:** an unlinked machine whose program has been modified on purpose could talk again to another one of
  the group that has not found out about the removal yet, until it does (R-17). With the normal program it does not
  happen.

Testing on Linux for the first time brought out a failure of H1: recent versions of `systemd` change the `$` of the
command. Fixed in `internal/system/system.go`, with its test (`TestCommandUntouched`).

## Resultado

Programmed, not closed. The automatic tests and `harness gate feature` pass on the Mac, and the same tests on the
Ubuntu. Between the two real machines, in temporary folders, it has been checked that it installs with one line, that
they link and that the data goes over the Wi-Fi (CA-2).

Still missing, by hand and with trun installed on both: CA-1 timed with the service in place, CA-3 (switching off the
Wi-Fi of the Ubuntu), CA-12 with the "Local Network" permission of macOS and CA-15 (restarting the Ubuntu). The
harness also has to recognise Go tests (`_test.go`): until then, `specs check` does not let it go past "en
desarrollo".

## Registro del ciclo

| Fecha | Fase | Resultado |
|---|---|---|
| 2026-12-25 | análisis | Both machines already share Wi-Fi and Tailscale account; both accept SSH over the Wi-Fi; an authorised key is missing |
| 2026-12-25 | especificación | 19 rules and 11 criteria; 5 decisions made while writing it |
| 2026-12-25 | ronda 1 | 3 serious, 6 important and 1 minor, all accepted: first entry, Tailscale's confirmation, PATH of the Ubuntu, local network permission, switching from Wi-Fi to Tailscale, order with remote execution, undoing, versions and requirements affected. 22 rules and 14 criteria stay |
| 2026-12-25 | ronda 2 | 1 serious (no way out if the other machine does not let you in) and 7 important, all accepted. 22 rules and 21 criteria stay. Another round is needed because the serious one changed R-4 and the first entry |
| 2026-12-25 | ronda 3 | 2 serious (jobs on the other machine without the code; pasted line useless with Tailscale SSH) and 3 important, all accepted. 24 rules and 24 criteria stay. It is the last round: no new reviewer has read these fixes |
| 2026-12-25 | especificación | The person approves the decisions ("Now it looks perfect to me"; they saw 10 of the 15 in the chat) and changes D-4: "The visual part has to go in too. It has to go in this block perfectly". The panel goes in here. 29 rules and 30 criteria stay |
| 2026-12-25 | especificación | Their OK to the design of the screens is needed before programming: "you have to give me the visual part, a design of how it would look […] beforehand as part of the approval" |
| 2026-12-25 | especificación | Design of the screens drawn and delivered: [page "To approve"](https://claude.ai/artifact/RwNqUz4MYHJyUAUVxHtYQZ). 20 mock-ups: panel, job, machine, settings, linking step by step and its failures, console and mobile. Their OK is missing; what changes with respect to section 8 of the SPEC is written there on approval |
| 2026-12-25 | especificación | Change of scope asked for by the person on seeing the first design: several equal machines, chosen order, any system and tests on the other machines (D-17 to D-20). Also, "a bit more minimalist and modern" and a more elaborate logo. Redesign delivered on the same page: 23 mock-ups. The rules, the criteria and `docs/SPEC.md` are rewritten, and reviewed again, when they confirm the design and D-18 and D-20; until then these decisions win over the rules above |
| 2026-12-25 | especificación | The person approves the design of the screens and the connection of our own: "It looks perfect to me, it looks great to me. Yes, all of it, go ahead". They had been told that with that OK the specification would be rewritten and they would be shown a summary before programming. Rewritten whole and split into three (0002, 0003 and 0004): rounds 1 to 3 read the earlier version, over SSH, so another one is needed. 25 rules and 19 criteria stay here |
| 2026-12-25 | ronda 4 | First reading of the new version: 4 serious and 6 important, all accepted. Serious: a removed machine could come back by resuming its session; "It wasn't me" did not undo the joining of two groups; with different clocks, joins were lost; and any program of the account could link itself with nobody seeing it. 26 rules and 24 criteria stay. Another round is needed, because the serious ones changed R-7 to R-10 |
| 2026-12-25 | ronda 5 | 2 serious and 3 important, all accepted. Serious: a removal could lose against another change, and the machine thrown out got in again; and on undoing a link, a machine could be left without its own. 27 rules and 27 criteria stay |
| 2026-12-25 | ronda 6 | 1 serious, accepted: with other links before or after, "It wasn't me" left the wrong machine inside or separated a legitimate one. 27 rules and 27 criteria stay. It is the third of this version and the last: no new reviewer has read this fix |
| 2026-12-25 | aprobación | "yes, you have the ok", in answer to "Do you give me the OK to program these three specifications, and to copy trun to your Ubuntu over SSH and run its tests there?", after seeing the summary with the most delicate decisions |
| 2026-12-25 | desarrollo | Programmed. While programming: the router is read with `scutil` and `/proc/net/arp` (the "Local Network" permission of macOS leaves `arp` without data), D-18, and the unlinked notice does not say who did it, because it may arrive through another machine. Tests in green on the Mac and on the real Ubuntu; installed with the line and linked between the two in temporary folders: 7 s and 0.7 s, over the local Wi-Fi |
| 2026-12-25 | revisión | Two reviews, of security and of reliability, of the code already written. Fixed, each with its test: a change read before another one overwrote it; a typo in `config.toml` gave everyone the old settings back on restarting; an update sent by a machine already unlinked was installed; removals that were lost on leaving with the others off; and two groups that were joined with an unlinked one inside (D-19, D-20, R-28) |
| 2026-12-25 | pruebas | CA-2 measured between the two machines: on copying 55 MB, they go out over the Wi-Fi and 2 KB over Tailscale |
| 2026-12-25 | puerta | `harness gate feature` in green with the final code; the same tests, on the Ubuntu |
