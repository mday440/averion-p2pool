# Security policy

## Reporting a vulnerability

Please report security problems privately, not in a public issue:
use **Security → Report a vulnerability** on
https://github.com/mday440/averion-p2pool. You'll get a reply within a week.
Please include the version, your operating system and steps to reproduce.

## Supported versions

Only the latest release gets security fixes during development (before 1.0).

## Design summary

- The host dashboard (port 18990) and the worker page (18992) listen on
  127.0.0.1 only. They refuse requests from other websites and from
  DNS-rebinding tricks, and every change needs a header a web page can't send.
- Workers join with a pairing code (10 minutes, 31^8 possible codes, thrown
  away after 10 wrong guesses) or the fleet token (128-bit random).
  Wrong guesses are slowed down and capped.
- Fleet traffic between workers and the host is plain HTTP. On a home network
  that's acceptable; across the internet, use a VPN such as Tailscale or
  WireGuard. Don't forward the ports on your router.
- Monero, P2Pool and XMRig are downloaded only from their publishers' official
  sites over HTTPS, size-limited, and checked against the SHA-256 checksums
  published with each release before they run.
- Averion P2Pool never holds coins or wallet keys. It only knows your public
  wallet address.

See [docs/AUDIT.md](docs/AUDIT.md) for the latest review and known limitations.
