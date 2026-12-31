# 0013 · Setup offers to tell your agents about trun, and a command line they can use without guessing

**Estado:** en desarrollo
**Asked by:** Joaquín, in the conversation · **Date:** 2026-12-30 · **Branch:** `feat/setup-and-agents-cli`

It changes one rule of [0002](0002-link-machines.md): the installation line may also add the notice for agents, if the
person says yes (R-1 there).

## Análisis

What was asked for, in their words: "in trun we have to improve the CLI so that AIs can interact with it easily, with all
the documentation up to date. Let it work well on Windows too. Analyse all the options the user is given; it would be good
if by default, when it is installed, it asks you whether you want it to install or add to the system's Claude the
instructions to use trun for these things".

**Installing, today.** `trun setup` (`core/install/setup.go`, `Setup`) leaves the configuration, the service and Claude
Code's hook, and ends with "Instructions for agents: copy them from `~/.trun/AGENTS.md` to your CLAUDE.md and your
AGENTS.md". It is up to the person to do it, once per machine, and again when the text changes. The installation line of
another machine (`install`, in `core/install/machine.go`) does not even say it.

- `make install` launches `trun setup` without passing it the keyboard, so today it could not ask anything.
- Claude Code reads the instructions of all the projects from `CLAUDE.md` in its folder (`~/.claude`, or that of
  `CLAUDE_CONFIG_DIR`), and passes them on to general subagents. It removes HTML comments before giving them to the model,
  so two marks cost no context. Codex reads `AGENTS.md` in `~/.codex` (or `CODEX_HOME`).
- Joaquín's two machines already have a section on trun written by hand, with rules of each project. On the Ubuntu, two of
  the Claude Code folders have a `CLAUDE.md` that is a link to that of a third one.

**How agents use it.** In the Claude Code sessions of the Mac between 25 and 30/12/2026, leaving out those that develop
trun: 21 sessions and 702 uses.

| What they launch | Times |
|---|---|
| A job (`trun <command>`) | 488, of them 113 with `--local`, and 26 of those without `--reason` |
| `trun status` | 177 |
| `trun logs` | 15 |
| Any other command of trun | 22 |
| `trun --help` or that of a command | 20 |

- They hardly ever get an option wrong. The hook only stopped 5 commands without trun.
- `trun status` is where they waste effort: it shows the jobs of every project and machine, and they cut it by line number
  (`sed -n 8,26p`) or by the name of their project. In JSON it takes up 42 KB. Only twice did they use it in a loop to wait
  for something.
- The errors they did run into: `trun logs --help` ("--help" is not a job number), twice, and `trun logs machine/number`,
  once. That is how `status` writes the jobs of other machines and how `cancel` takes them, but `logs` and `bump` do not.
- The instructions ask for "15 minutes or more" of timeout. Claude Code allows 10 unless its settings say otherwise. No
  job was found cut off because of it: the long ones go to the background.

**The help.** Trying `--help` on each command, with a trun apart:

| Command | What `--help` does |
|---|---|
| `status`, `stats`, `tasks`, `doctor` | Ignores it and runs the command. |
| `pause`, `resume` | Ignores it too, by the code: **it pauses or resumes the queue**. |
| `drain`, `undrain`, `unlock` | Looks for a machine called "--help". |
| `logs`, `cancel`, `bump` | "--help" is not a job number. |
| `recipe`, `order`, `config`, `prune`, `link`, `setup`, `unlink`, `panel` | An error, some with the usage line. |

Those that ignore `--help` also ignore any misspelt option, and all of them ignore the options written before the name:
`trun --dry-run pause` pauses the queue (tried). `trun --help` does not mention exit codes 75 and 76, which are what an
agent most needs to understand. `tasks` and `order` only give JSON with the option before the name, and without tasks
there is text instead of JSON.

**The documentation.** The commands are written by hand in four places: `helpText` (`core/cli/cli.go`), section 7.1 of
`docs/SPEC.md`, `README.md` and the instructions for agents. Nothing checks that they match.

**Windows.** trun does not compile there: `proc`, `network`, `config`, `mirror` and `environ` already stop it, and with them
everything that uses them. It is milestone H2b, which needs a Windows 11 machine to be tested on.

## Alcance

**In:**

- `trun setup`, `make install` and the installation line ask whether to add the instructions, and `setup` keeps them up to
  date.
- Help for every command, a guide for agents, `trun status --here`, the same JSON wherever the option goes and strict options.
- A single table of commands, and a test that fails if the help, the documentation and the code do not match.
- The review of the options (below, in "Diseño") with what changes in each one.

**Out:**

- Windows: H2b, with a spec of its own when there is a machine (D-3).
- Rewriting instructions the person wrote by hand, or translating the block.
- Folders of Claude Code other than those the notice already reaches (D-8).
- Ideas noted down: D-18 to D-21.

## Reglas

The question:

- **R-1** `trun setup` ends by asking, if there is a person in front, whether to add the instructions. It shows first the
  files it would change and the whole text. Enter is "yes"; what was typed before the question came out does not count. A
  person is in front when there is a real terminal and no known agent, as in `trun link` (0002, R-6).
- **R-2** It offers the `CLAUDE.md` of each Claude Code folder the hook reaches and the `AGENTS.md` of Codex (`CODEX_HOME` or
  `~/.codex`), only of folders that were already there; one that only has what trun left in it does not count. Two paths that
  lead to the same file count once. There is a single question for everything that is missing; if nothing is, there is none.
- **R-3** What is done with each file depends on how it is:

  | The file | `trun setup` | `--instructions`, a person | `--instructions`, with no person in front |
  |---|---|---|---|
  | Says nothing about trun | It goes in the question | Adds the block | Adds the block |
  | Has, without marks, a text trun gives or gave to copy, word for word | It goes in the question | Changes it for the block | Changes it for the block |
  | Has the block, with this program's text or a later version's | Nothing | Nothing | Nothing |
  | Has the block, with the text of an earlier version | Updates it and says so | The same | The same |
  | The person said "no", or deleted the block trun had put | Nothing; one line says so | Adds the block | Nothing: 2 |
  | Has the block, changed by hand | Nothing; names the line | Puts trun's text back | Nothing: 2 |
  | One of the marks is missing or repeated | Nothing; names the line | Nothing: 2 | Nothing: 2 |
  | No block, but it talks about trun: it is the person's own text | Nothing; names the line | Nothing: 2 | Nothing: 2 |

  If two rows fit, the first of these counts: marks missing or repeated, block, copied text, the person's own text, "no" or
  block deleted. "Talks about trun" is having the whole word `trun`. With a block or a copied text, what the person writes
  around it is not looked at. A copied text the person said "no" about is not asked about again (R-4).
- **R-4** "No" is remembered on that machine for everything that was in the question. Later, only what is new is asked about: for
  example, a Codex installed afterwards.
- **R-5** The question comes when everything else is done and said, the notice about the PATH included. Ctrl-C, Esc
  or five minutes without an answer change nothing, are not remembered and do not alter the exit code of the rest of `setup`.
- **R-6** With no person in front and without `--instructions`, nothing is asked or added: it says which files are missing the
  instructions and how to add them. An agent is told to ask the person first.
- **R-7** `--instructions` neither asks nor waits; it is the permission, whoever launches it. It goes file by file, and the rest
  of `setup` is done all the same. `--no-instructions` neither asks nor touches any of these files, and is not remembered. The
  two together are an error.
- **R-8** `make install` asks the same. The installation line does too, with the same rules, through the terminal, since its input
  is the script itself. There the question includes Claude Code's notice if it is missing, which that line did not add: it
  shows its file (`settings.json`) and says that it stops heavy commands launched without trun. If the answer is "no", a later
  `trun setup` does not add the notice either, and says so; `--instructions`, launched by a person, adds both. `--timeouts` works
  all the same.

The block:

- **R-9** The instructions go between two marks, in a block at the end of the file. What is outside them stays byte for byte
  as it was, except for the line break that is added if the file does not end in one. It works on the file as it is at the
  moment of writing, not as it was before the question.
- **R-10** What says whether a block is up to date is its text, not its version: with the same text nothing is written, even if the
  program is newer. The version only serves not to go back to an earlier text.
- **R-11** With a `TRUN_HOME` other than the usual one, which is how trun is tested, none of this is asked or touched, with any
  option; one line says so.
- **R-12** Before changing a file that already has something, it leaves a copy next to it. It keeps its permissions, if it is a
  link it changes the file it leads to, and it does not replace a read-only one, one with a second name (a hard link) or a
  link that leads nowhere. If it cannot write one, it says why and goes on with the others; it ends with 1 only if
  `--instructions` asked for it, even if another one gave 2.
- **R-13** Only `trun setup` and the installation line write these files. The service never does: neither on starting, nor on
  being updated from another machine.
- **R-14** `trun doctor` says, for each file, in which of the states of R-3 it is, and whether Codex does not read it because
  there is an `AGENTS.override.md`. A "no", to the instructions or to the notice, is not a
  warning, and it says how to undo it. None of it makes it return 1.

The command line:

- **R-15** `trun <command> --help`, `-h` and `trun help <command>` print the help of that command on the standard output, with
  exit 0, and do nothing else. It has: what it does, its usage, its options, an example and, if only a person can use
  it, that too.
- **R-16** This only affects trun's own commands: in `trun pytest --help` or in a task of the project, `--help` belongs to the
  command.
- **R-17** Every command rejects an option or an argument it does not know, before or after its name, with exit 2 and its own
  usage line, and without doing anything. `TRUN_FORMAT=json` does not count as an option. The internal commands, which other
  versions of trun call (`daemon`, `executor`, `environ`, `entorno`, `hook`, and `--version --completa`), go on accepting what they
  do today.
- **R-18** `trun help agents` prints a guide for agents: how to launch, what each exit code means and what to do, how to see
  their jobs and their output, what waits for what (0016), what to do if something fails only on the other machine, and what belongs to a person.
- **R-19** `trun --help` includes the exit codes of trun and mentions `trun help <command>` and `trun help agents`.
- **R-20** `trun status --here` shows only the jobs of the project of that folder, in all its worktrees and from all the
  machines: those running, those queued with their reason, and the last five that finished among those launched on this
  machine. It names the machines that do not answer, whose jobs are not known. With `--json`, an object with `project`, `running`,
  `queue`, `recent` and `unseen` (those machines). Every job has `id` (always a text that `cancel` accepts), `from` and `machine` (names),
  `worktree`, `runner`, `command`, `state`, `cores`, `position`, `reason`, `queued_at`, `started_at`, `ended_at`, `exit_code` and `tests`; what
  does not apply is `null`. Outside a project, it says so and returns 2.
- **R-21** `trun logs` and `trun bump` understand `machine/number`. If the machine is this one, they do it; if it is another, they
  say that it has to be done there; if there is none with that name, which ones there are.
- **R-22** The commands that already have JSON (`status`, `stats`, `tasks`, `recipe`, `order` and `prune --dry-run`) take `--json` before
  and after the name, and with it they only write JSON on the standard output, even if there is nothing to list. What exists
  today does not lose or rename any field.
- **R-23** A notice that asks for something only a person can do says so. Today `status` and `doctor` tell an agent to run
  `trun link`, which it is not allowed to.
- **R-24** The installer only says that the terminal cannot find `trun` if a new terminal of the person would not find it. Over
  SSH it says so today even though it is not true. If only logging in again is missing, as on an Ubuntu where that folder
  has just been created, it says that instead.
- **R-25** `--timeouts` does not lower a limit the person already has set higher.

The documentation:

- **R-26** Commands, options, exit codes and error codes are declared once in the code. From there come the dispatch, all the
  help, the suggestion of each error and what the hook knows of trun's options.
- **R-27** A test fails if a command, an option, an exit code or an error code is in the code and not in section 7 of
  `docs/SPEC.md`, or the other way round, except for the internal commands and what is marked there as v2; and if an example
  of `README.md`, the instructions, the guide or the hook's texts would not be accepted by trun.

## Criterios de aceptación

- **CA-1** Given a Claude Code folder with a `CLAUDE.md` of the person's and a terminal, when `trun setup` asks and Enter is
  pressed, then the block is at the end, the rest is identical byte for byte, and there is a copy of the previous one.
- **CA-2** Given the same, when "n" is answered, or the block is deleted by hand after having accepted it, then the next `trun
  setup` neither asks nor adds it; `--instructions` with an agent, or without a terminal, returns 2 and does not add it; with a
  person, it does.
- **CA-3** Given an agent, or an input that is not a terminal, when `trun setup` is run with nothing decided before, then it
  ends without asking and no instructions file changes; with `--instructions`, they are added.
- **CA-4** Given a `CLAUDE.md` with a section of the person's on trun and a Codex without instructions, when it is set up, then the
  first is named with its line and is not in the question, and Enter adds them only to Codex; `--instructions` returns 2 and
  does not touch the first either. A "no" from before does not change it. One that talks
  about `trunk` is not taken for one that talks about trun.
- **CA-5** Given two Claude Code folders whose `CLAUDE.md` is the same file, one of them through a link, when it is added, then
  there is a single block and the link is still a link.
- **CA-6** Given a block with an earlier text and rules of the person's under it that mention trun, when `trun setup` is run
  without a terminal, then it is updated in its place and the rest is the same. With the same text and a newer program, with
  a later block, with a `TRUN_HOME` other than the usual one or with `--no-instructions`, the file is not
  even written.
- **CA-7** Given a block with a line changed by hand, or with one mark missing, when `trun setup` is run, then the file is not
  touched and the line is named; a person with `--instructions` restores the first, and an agent gets a 2; the second is not
  touched by anybody.
- **CA-8** Given a question on the screen, when Ctrl-C or Esc is pressed or its time runs out, then the exit code is that
  of the rest of `setup`, the service is running, no instructions file has changed, and the next `trun setup` asks again. An Enter pressed before the question came
  out does not answer it. What another program writes in the file while it waits is still there afterwards.
- **CA-9** Given a machine without Claude Code or Codex, when it is set up twice, then there is no question either time and no
  instructions file is created; with only one of the two, only that one is offered.
- **CA-10** Given a read-only file, a link that leads nowhere, one with the person's own text and one with nothing, when `--instructions` is launched, then only the last one has the block, the others are as they were, the reasons are given and it ends with 1; without the first
  two, with 2.
- **CA-11** Given `make install` or the installation line in a terminal, when "yes" is answered, then the instructions and Claude
  Code's notice are there; without a terminal, the installation ends well and it says how to add them. With a `CLAUDE.md` of the
  person's own, the line still asks about the notice; if the answer is "no", a later `trun setup` does not add it,
  `trun doctor` does not warn about it, and `--instructions` launched by a person does add it.
- **CA-12** Given a file with a text trun gives or gave to copy and rules of the person's that mention trun under it, when it is
  accepted, then the block takes the place of that text and the rest is the same.
- **CA-13** Given a service that restarts with another version, when it starts, then no instructions file changes.
- **CA-14** Given each command of the table, when it is run with `--help`, `-h` or through `trun help`, then it prints its help
  with exit 0, and the queue, the machines and the configuration are the same. `trun --help` has the exit codes.
- **CA-15** Given a project with a task and a command that prints its arguments, when both are run with `--help`, then they
  receive it.
- **CA-16** Given each command of the table, when it is run with an option that does not exist, or with one of a job before
  its name (`trun --dry-run pause`), then it returns 2 with its usage line and has done nothing; the same with
  `--instructions` and `--no-instructions` together. The internal ones and `--version --completa` answer as today.
- **CA-17** Given jobs of two projects launched from two machines, one project with two worktrees, when `trun status --here` is
  run in one of the latter, then those of both worktrees and both machines come out and none of the other project; in
  JSON, with all the fields of R-20 in each one, and an `id` of another machine cancels its job with
  `trun cancel`. With one machine switched off, it is in `unseen`.
- **CA-18** Given a job launched from another machine, when it is passed to `trun logs` and `trun bump` as `trun status` writes it,
  then they say on which machine it has to be done; with the name of this one they do it, and with one that does not exist they
  say which ones there are.
- **CA-19** Given each command of R-22, when it is run with `--json` before and after its name, then its standard output is
  valid JSON; that of a repo without tasks, too.
- **CA-20** Given a command added to the table, an exit code or an example that does not match the documentation, when the
  tests are run, then they fail and name it.
- **CA-21** Given each state of R-14, when `trun doctor` is run, then it says so and its exit code does not change.
- **CA-22** Given a shell whose start-up puts `~/.local/bin` in the PATH, when it is installed from a session without it, then
  the notice about the terminal does not come out; if the start-up does not put it, it does; if only the login one puts it,
  it asks to log in again.
- **CA-23** Given a limit of two hours in Claude Code's settings, when `trun setup --timeouts` is run, then it is still two
  hours; with a lower one, it is raised.
- **CA-24** Given a linked machine with another version of trun, when an agent runs `trun status` or `trun doctor`, then the
  notice says that a person has to update it.

## Diseño

**The question**, on the screen:

```
Tell your agents to use trun?

  Claude Code   ~/.claude/CLAUDE.md    at the end, between two marks of trun's
  Codex         ~/.codex/AGENTS.md     new file

They will read this in every project:

  ## Heavy jobs: use trun
  …

Add it? [Y/n]
```

With instructions of the person's own, before the question or instead of it: "`~/.claude/CLAUDE.md:5` already has your own
instructions about trun, so it is not touched. To use trun's, delete yours and run `trun setup --instructions`". An agent is told
to follow them and not to delete them.

**The block,** as it was then: 0016 (R-11) says more of `--local`, and today's text is in
`core/install/instructions.go`. The first mark carries the version, to know whether it is an earlier one, and a
fingerprint of the text, to know whether somebody changed it:

```
<!-- trun:start 0.3.0+1798700000 5f2c9a · written by `trun setup`, which keeps it up to date. To remove it, delete from here to trun:end, both lines included -->
## Heavy jobs: use trun

On this machine heavy tests, builds and scripts are launched with `trun` in front, as in
`trun pytest -n auto`, `trun npm test` or `trun next build`. It waits its turn, chooses the
machine and returns the same output and exit code.

- It may have to queue: give it the longest timeout you can, or launch it in the background.
- Do not add `--local` or `--host`. `--local` is only for what needs something on this machine,
  such as a running server, and it has to say what:
  `trun --local --reason "uses localhost:3000" …`.
- In your scripts, put `trun` before each heavy command, not before the whole script.
- Exit 75: it never ran; read why before retrying. Exit 76: it was cut off halfway; check whether
  it finished before repeating it.
- The `[trun] ■` line at the end sums up the result and the failures with their file and line.
- Not for development servers or watch modes.
- `trun status --here` shows the jobs of this project; `trun help agents` explains the rest.
<!-- trun:end -->
```

`~/.trun/AGENTS.md` and "Copy the text", on Settings, go on giving the same text, without marks, for other agents. It is short because it is read in every session; the detail is in `trun help agents`, which is only read when needed.

**Code.**

- `core/install/instructions.go` (new): finds the files (`claudeFolders`, already there, and Codex's), and reads, adds
  and updates the block. The part that decides works on text, without touching the disk. `writeSettings` already makes
  the backup and follows links: what they have in common is shared.
- `core/install/setup.go`: the question as the last step, read key by key like the menu, so that Ctrl-C is one more
  answer and does not cut off `make install`. The notice about the PATH moves here. `core/install/machine.go`: `make install`
  passes the keyboard on, and the line opens the terminal. The "no" and where the block was put are kept in
  `~/.trun/instructions.json`.
- `core/commands` (new): the table of R-26, with name, usage, options, example and who can use it, and the codes. It is a
  package of its own because the hook needs it and `core/cli` already imports the hook. `Main` dispatches, checks the arguments and prints the help from it. The internal ones are marked as such.
- `core/cli/view.go`: `status --here` compares projects with `Project` (`core/repo`), which already gives the same name on
  all the machines, and puts in a single form the jobs of here (`history.Job`) and those of the others
  (`Launched`, in `core/daemon/protocol.go`), which today have fields with different names. The last five need a query of their
  own in `core/history`, because today's are those of all the projects.

**Every option, one by one.** With the times agents used it, out of 702.

| Option | Used | What changes |
|---|---|---|
| `--local`, `--reason` | 113, 87 | Nothing: without a reason, the hook already stops it. |
| `--cores` | 10 | Nothing. |
| `--timeout`, `--max-wait` | 8, 0 | Nothing. The help says which one returns 124 and which one 75. |
| `--dry-run` | 7 | Nothing. |
| `--no-rewrite`, `--alone`, `--host` | 3, 2, 2 | Nothing. The guide says when each one makes sense. |
| `--json`, `--quiet` | 0, 0 | `--json`, the same before and after (R-22). |
| `status` | 177 | `--here` (R-20). |
| `logs`, `cancel`, `bump` | 15, 3, 0 | Help, and what they say about jobs of other machines (R-21). |
| `recipe`, `tasks`, `order` | 6, 0, 2 | Help, and `--json` before and after (R-22). |
| `doctor`, `config` | 3, 1 | Help. JSON is not added: hardly anybody would use it. |
| `stats`, `top`, `panel`, `prune` | 0 | Help. |
| `pause`, `resume`, `drain`, `undrain`, `unlock` | 2 | Help that does not act, which is what matters most in these. |
| `link`, `unlink` | 4 | Help that says that a person has to do it. |
| `setup --no-hook` | 0 | Nothing. |
| `setup --timeouts` | 0 | It never lowers a limit (R-25). |
| `setup --instructions`, `--no-instructions` | new | R-7. |

No option is removed: those that agents do not use are for the person.

## Plan de pruebas

| CA | Test |
|---|---|
| CA-1 | `e2e/instructions_test.go` |
| CA-2 | `e2e/instructions_test.go` |
| CA-3 | `e2e/instructions_test.go` |
| CA-4 | `e2e/instructions_test.go`, `core/install/instructions_test.go` |
| CA-5 | `e2e/instructions_test.go` |
| CA-6 | `e2e/instructions_test.go`, `core/install/instructions_test.go` |
| CA-7 | `e2e/instructions_test.go`, `core/install/instructions_test.go` |
| CA-8 | `e2e/instructions_test.go` |
| CA-9 | `e2e/instructions_test.go` |
| CA-10 | `e2e/instructions_test.go` |
| CA-11 | `e2e/install_test.go` |
| CA-12 | `e2e/instructions_test.go`, `core/install/instructions_test.go` |
| CA-13 | `e2e/instructions_test.go` |
| CA-14 | `e2e/help_test.go` |
| CA-15 | `e2e/help_test.go` |
| CA-16 | `e2e/help_test.go` |
| CA-17 | `e2e/machines_test.go` |
| CA-18 | `e2e/machines_test.go` |
| CA-19 | `e2e/help_test.go` |
| CA-20 | `core/commands/table_test.go` |
| CA-21 | `e2e/instructions_test.go` |
| CA-22 | `e2e/install_test.go` |
| CA-23 | `e2e/e2e_test.go` |
| CA-24 | `e2e/machines_test.go` |

New files: `instructions_test.go` in both folders, `help_test.go` and `table_test.go`. The question is tested with a real
terminal (`pty`), and each test has its own `HOME`, `CLAUDE_CONFIG_DIR` and `CODEX_HOME`. `help_test.go` goes through the
whole table, so a new command is tested without anybody remembering to.

By hand, on closing: that a new Claude Code session and a subagent of it know they have to use trun, on the Mac and on the
Ubuntu, in a separate Claude Code folder.

## Impacto

- **Documentation:** `docs/SPEC.md` (RF-60, RF-61, RF-74, RF-79, a new RF-103 for R-15 to R-27, 7.1, 7.2, 7.5, which lacks
  some codes that already exist, and the table of changes), without going over its budget: what is added has to be made up
  for by shortening. `README.md` gains a section for agents. 0002 gets a note in its R-1. `AGENTS.md` adds `HOME` and `CODEX_HOME` to
  what a test has to set apart.
- **Files of the person:** for the first time trun writes in their `CLAUDE.md` and in Codex's `AGENTS.md`. Always with their
  permission, with a copy, and only between its marks.
- **Compatibility:** what used to be ignored will now receive a 2 (R-17): a misspelt option, or one of a job before a command of
  trun. Nothing changes between machines with different versions.
- **Context of the agents:** the block takes up about the same as today's text.
- **Performance:** none; `trun <command>` does not go through any of this.

## Preguntas abiertas

None: what was left to decide is in "Decisiones".

## Decisiones

- **D-1** (ronda 2, delicada) Can an agent add the instructions to your `CLAUDE.md`? → With `--instructions`, yes, but not where you had
  said "no", deleted or changed the block, or have your own text (R-3). Without that option it adds nothing.
  - Por qué: that way you can ask your Claude to do it, and what you already decided is not undone by an agent.
  - Otras opciones: B) never, only a person in a terminal.
- **D-2** (ronda 1, delicada) What if you already have your own instructions about trun, as on your two machines? → That file is not
  touched, and it tells you; the question is only about the others (R-3).
  - Por qué: yours have rules of each project. With both, your agents would read two texts that may contradict each other.
  - Otras opciones: B) offering to add it as well; C) replacing yours, which would lose those rules.
- **D-3** (al escribirla, delicada) And Windows, which you also asked for? → Not in this delivery: it is milestone H2b.
  - Por qué: today trun does not even compile there, and without a Windows 11 machine it cannot be said that it works.
  - Otras opciones: B) making it compile now, without being able to test it; C) trying it inside WSL2, which is an Ubuntu in
    Windows; that needs the machine too.
- **D-4** (ronda 2, delicada) When trun is updated, does the block change without asking? → Yes, on running `trun setup` or `make install`, if
  its text has changed and you have not touched it (R-3, R-10). If trun is updated from another machine, it waits, and
  `trun doctor` says so (R-13).
  - Por qué: you already gave permission for that block. The service does not do it, nor a trial copy of trun, because they
    could change your real `CLAUDE.md`.
  - Otras opciones: B) asking every time; C) the service updates it on starting.
- **D-5** (ronda 2, delicada) Does the installation line of another machine also add the notice that stops heavy commands without trun?
  → Yes, with the same "yes", and showing it; even if it is the only thing missing (R-8).
  - Por qué: until now it had to be added afterwards from the panel, and the instructions alone are half the job.
  - Otras opciones: B) only the instructions.
- **D-6** (al escribirla) And on the first machine, is that notice asked about? → No: it is still added on installing, as today, and
  `--no-hook` avoids it.
  - Por qué: you asked about the instructions, and two questions in a row are a nuisance.
  - Otras opciones: B) one question for both.
- **D-7** (al escribirla) Only for Claude? → For Codex too, if it is on the machine (R-2).
  - Por qué: trun already recognises both, and the block works the same.
  - Otras opciones: B) only Claude Code.
- **D-8** (al escribirla) To which Claude Code folders? → The same as the notice: `~/.claude` and that of the terminal it is installed
  from (R-2).
  - Por qué: on the Ubuntu there are others, but two of them read the same file and there are also old copies that must not be
    touched. For another one, `trun setup` is run from a terminal that uses it.
  - Otras opciones: B) looking for every `~/.claude*` and letting you choose from a list.
- **D-9** (ronda 1) What if there is neither Claude Code nor Codex? → It does not ask or create anything (R-2).
  - Por qué: a machine that only receives jobs does not need instructions.
  - Otras opciones: B) creating them in case they are installed later.
- **D-10** (ronda 2) How does the question behave? → A single one for everything; Enter is "yes", "no" is remembered for good, and
  after five minutes without an answer it goes on without changing anything (R-1, R-2, R-4, R-5).
  - Por qué: so that it is not a nuisance on each update, nor leaves an installation hanging. What you type while it installs
    does not answer it.
  - Otras opciones: B) file by file; C) asking again with each version; D) waiting without a limit.
- **D-11** (al escribirla) Where is the text put? → In a block with marks inside `CLAUDE.md` and `AGENTS.md` (R-9).
  - Por qué: it works the same for Claude Code and Codex, and Claude Code's documentation says that subagents receive it. Each
    change leaves a copy with the date next to the file, as the notice already does.
  - Otras opciones: B) a file of its own in `~/.claude/rules/`: it does not touch yours, but it does not work for Codex and it is not
    documented that it reaches the subagents.
- **D-12** (al escribirla) How does an agent learn the rest? → With `trun help agents`, which it reads when it needs it (R-18).
  - Por qué: what is in `CLAUDE.md` is read in every session, so it has to be short. This works for any agent.
  - Otras opciones: B) a Claude Code skill, which is planned for v2 (RF-62).
- **D-13** (ronda 2) How do agents see only what is theirs? → With `trun status --here`, which has a short JSON of its own (R-20).
  Of those that finished, only the ones launched on this machine. `trun status` stays the same.
  - Por qué: it is what they do today by cutting its output. Changing what comes out by default would break what already reads it.
  - Otras opciones: B) `status` shows only your project if an agent launches it; C) the same JSON as `status`, which repeats
    everything about each machine.
- **D-14** (ronda 1) Does an option or an argument that makes no sense stop the command? → Yes, with exit 2, whether it goes before or
  after (R-17).
  - Por qué: today `trun pause --help` and `trun --dry-run pause` pause the queue of all your machines.
  - Otras opciones: B) going on, with a notice.
- **D-15** (al escribirla) In which language are the question and the text? → In English, like all of trun (RNF-18).
  - Por qué: it is the rule of the project, and agents follow it the same.
  - Otras opciones: B) in the language of the system, only for these two.
- **D-16** (al escribirla) Does it go on asking for "15 minutes or more" of timeout? → No: for the longest possible, or in the
  background.
  - Por qué: Claude Code does not allow more than 10 minutes unless its settings are changed.
  - Otras opciones: B) having the question also raise that limit, as `--timeouts` does; no job was found that needed it.
- **D-17** (al escribirla) Are two faults of the installer that turned up on the way corrected? → Yes: the false notice over SSH and
  `--timeouts` lowering a limit (R-24, R-25).
  - Por qué: they are in the same steps that are being changed.
  - Otras opciones: B) leaving them for another time.
- **D-18** (idea) Adding and removing the instructions from the panel, on all the machines? → Left out.
  - Por qué: each machine asks when it is installed, and to remove them it is enough to delete the block.
  - Otras opciones: B) adding it now, next to Claude Code's notice.
- **D-19** (idea) A command that waits for a job to finish (`trun wait`)? → Left out.
  - Por qué: in 702 uses it would have been useful twice.
  - Otras opciones: B) adding it now.
- **D-20** (idea) Seeing the output of a job of another machine, or bumping it, from the command line? → Left out: it says where it
  has to be done (R-21), and the panel already does both.
  - Por qué: it was tried once.
  - Otras opciones: B) adding it now, over the panel's channel.
- **D-21** (idea) A `trun uninstall`? → Left out.
  - Por qué: there is none today, and deleting everything deserves its own spec.
  - Otras opciones: B) adding it now, with the notice, the block, the service and `~/.trun`.

## Solución

- **The command line.** `core/commands`: `table.go` (each command with its options, usage and example), `codes.go`, `read.go`
  (understands a line, or says what is wrong with it, without doing anything) and `help.go`. `core/cli` only runs what
  `Read` gives it; `core/client`, `core/plan` and the hook take from there the codes and the options.
- **`status --here`.** `core/cli/here.go`. The project is `Known.ID`, in `core/repo`, which the client uses too when it launches a
  job, so both say the same; the query `status` carries it for the last five.
- **The instructions.** `core/install/instructions.go` reads a text and says in which row of R-3 it is, without the disk;
  `ask.go` has the question and what is said of each file. The texts given to copy before are recognised by their
  fingerprint, in `core/legacy`: that way the Spanish one is not in the repository (RNF-18).
- **What changed on the way.** A block with Windows line breaks keeps them outside its marks. `trun cancel` goes on taking the
  negative number of the trial of an environment, which looks like an option. What only a person can change is said in one
  way to them and in another to an agent. The SPEC no longer repeats the suggestion of each error code. Claude Code's
  `settings.json` has the same protections as the files of R-12, and taking the notice off in the panel is a "no" for the
  next `trun setup` (R-8).
- **What is left.** Between checking that nobody else has written in a file and replacing it there is about half a
  millisecond, in which what another program saved would only be lost if it did so at that very moment.
- **Asked for meanwhile,** outside this spec: `internal/` is called `core/`, and `README.md` is new, with pictures of the panel
  that `TestBrowserReadme` takes.

## Resultado

Programmed, not closed: the harness does not recognise the tests in Go (told in 0002).

The 24 criteria have their test and pass on the Mac and on the Ubuntu. Of the check by hand, one half is missing:
[docs/results/0013-setup-and-agents-cli.md](../results/0013-setup-and-agents-cli.md).

## Registro del ciclo

| Fecha | Fase | Resultado |
|---|---|---|
| 2026-12-30 | análisis | The question cannot be asked today from `make install`, which does not pass the keyboard on. Agents hardly ever get an option wrong, but they cut `trun status` by hand, and `--help` runs several commands instead of explaining them |
| 2026-12-30 | especificación | 28 rules, 23 criteria and 14 decisions, three of them ideas left out |
| 2026-12-30 | ronda 1 | 1 serious, 6 important and 9 minor, all confirmed in the code and accepted. Serious: an agent could undo the person's "no". A machine without agents would have been given a `CLAUDE.md`, the person's own text was only respected in the question, an older or trial trun could change the block, and `trun --dry-run pause` pauses the queue. The panel is left out, as an idea: nobody had asked for it. Because of the serious one there is a second round |
| 2026-12-30 | ronda 2 | 1 serious, 5 important and 8 minor, all confirmed in the code and accepted. Serious: whoever deleted the block by hand, as the block itself explains, could get it back from an agent. An agent over SSH counted as a person, a rule of the person's under the block froze it, an Enter typed while it installs would have answered "yes", and each build would have rewritten `CLAUDE.md` with the same text. What is done with each file is now a table. Because of the serious one there is a third round |
| 2026-12-30 | ronda 3 | No serious ones, 2 important and 5 minor, all accepted; the approach does not change. A "no" to Claude Code's notice left `trun doctor` asking for something that did nothing, and it was not said which row of the table wins when two fit. Left out as unnecessary: new JSON for `doctor` and `config`, and a change in `stats` |
| 2026-12-30 | aprobación | Joaquín: "si dale completo", in answer to "do you give me the OK to spec 0013 to start programming it, or do I change any of the five points?", after a summary with the five delicate decisions (D-1 to D-5). None changes |
| 2026-12-30 | programación | With a test for each criterion |
| 2026-12-30 | revisión 1 | Three reviewers: 4 serious, all of them texts, 27 important and many minor. Corrected with tests, except what was there before and is out of scope |
| 2026-12-30 | revisión 2 | Two reviewers: 1 serious, 4 important and 16 minor, corrected |
| 2026-12-30 | revisión 3 | One reviewer: nothing serious or important, 4 minor, corrected with tests |
| 2026-12-30 | puerta | `harness gate feature`, on the Mac: 16 of 16 green, after correcting three tests that failed with the machine busy |
