# 0013 · Results

Of [spec 0013](../specs/0013-setup-and-agents-cli.md), on 2026-12-30.

## Tests

- **On the Mac:** `harness gate feature`, 16 of 16 green.
- **On the Ubuntu:** `scripts/test-on.sh` passes, with the e2e in groups, one after the other. Two groups at once choose the
  same ports there, because each one has a temporary folder of its own.
- **With the Mac busy,** `go-e2e` failed several times before that, each time in another test. Three were corrected:
  - `TestStatsReply` took for granted that a job of one second takes one second.
  - `TestRemoteClashCancelled` cancelled a program that sometimes missed the Ctrl-C.
  - `TestRemoteCut` was given a port that a `trund` left by a run that was cut still had.

  `TestLoad` failed once too, with the CPU at 98 %. It has passed since, and why it failed is not known.

## By hand

The plan was to see that a new Claude Code session and a subagent of it know they have to use trun.

- **Checked, on the Mac:** with the text given to it as instructions, a new session puts `trun` before the tests and the
  build, does not put it before the development server, and uses `--local` with its reason for what needs `localhost:3000`.
- **Not checked:** that it reads the text from `CLAUDE.md`, that a subagent does, and none of it on the Ubuntu. There was no
  session signed in to a separate folder, and a session launched by another agent does not read the instructions of its
  folder.

## What the reviews found

- **Round 1:** the serious ones were texts that told an agent how to undo what the person had decided.
- **Round 2:** the README said that Linux shares dependencies, and it does not. What somebody had written next to the last
  mark of the block was lost. The notice taken off in the panel came back with the next `trun setup`.
- **Round 3:** nothing serious or important.
