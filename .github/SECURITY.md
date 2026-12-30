# Security

## Reporting a problem

- **If this repository is public:** use "Report a vulnerability", in the Security tab. Do not open an issue.
- **While it is private:** an issue will do, because only those with access can read it.

Say what you ran, what happened and the version (`trun --version --full`). Take out names, addresses and secrets.

## Versions

Only the latest one is corrected. Machines with different versions do not send each other jobs, so update all of them.

## What to know before using it

- **A linked machine can run commands on the others as your user.** That is what linking means. Only link machines of
  yours, and only a person can do it.
- That only a person can link or delete protects you from a careless agent, not from a malicious program that is already
  running as your user.
- Machines talk over an encrypted channel, and each one checks the key of the other.
- The panel only listens on `127.0.0.1`.
- The output of the jobs is stored in `~/.trun`. Known secrets are covered up in it, but do not take it as a guarantee.
