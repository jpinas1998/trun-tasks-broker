# 0001 · The machines talk over a connection of their own, not over SSH

**State:** accepted · **Date:** 2026-12-25 · **Spec:** [0002](../specs/0002-link-machines.md)

## Context

trun shares jobs out among the machines of one person, with any system, and has to use the local network when both are on
it and Tailscale only when they are not. The first plan was SSH: each system turns it on in its own way, Windows does not
have it on, keys have to be handed out, and Tailscale SSH asks for a confirmation in the browser every so often.

## Decision

A port of its own (7879) with TLS 1.3 from the standard library. Each machine has an Ed25519 key that never leaves it, and
on linking each one pins the other's: there are no authorities and no expiry dates. Tailscale is only used for two things:
knowing whose machine it is on first contact, and getting there when there is no local network.

- The key is checked in `VerifyConnection`, which Go also runs when a session is resumed, and session tickets are off:
  with `VerifyPeerCertificate` a removed machine got in again.
- Each pair has one control connection with heartbeats, and one more per job (with its copy), panel query or program.
- The same port serves the install line, over HTTP and only to whoever arrives over Tailscale from the same account.

## Alternatives discarded

- **SSH:** a different setup on each system, keys to hand out and confirmations every so often.
- **Only Tailscale:** on the same Wi-Fi it may end up going through its relays on the internet, which is what is to be
  avoided.
- **A server of our own:** it would have to be maintained and paid for, and the code would go through it.

## Consequences

- A linked machine can run commands on the others as your user: linking always belongs to a person.
- The encryption and the keys are trun's responsibility: `internal/channel` is only changed with its tests in front.
- Without Tailscale no machine can be linked; once linked, over the local network it works even if it is off.
