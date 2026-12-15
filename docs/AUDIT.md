# Code and security review: December 15, 2026

A full read-through of the code (about 3,600 lines of Go, the two web pages,
the Windows tray, the macOS app, the installer and the build pipeline), with
fixes and a test for each problem that could be tested. This was an internal
review by the project, not an independent third-party audit.

## Fixed

### Process supervision
| # | Problem | Fix |
|---|---|---|
| 1 | Pressing Stop while a program was launching left it running, unseen | Supervisor ends a program that finishes launching after Stop (test forces the exact timing) |
| 2 | A program printing one very long line froze its output and then hung | Output keeps draining past the log limit (test) |
| 3 | Stop could wait forever if a program left a helper process holding its output | Output wait capped at 2 s after exit (test) |
| 4 | If Averion crashed, XMRig/P2Pool/monerod kept running with no way to stop them | Windows: job object ends them with the app. Linux: kernel parent-death signal. macOS: recorded and ended at next start, only if the program is in Averion's tools folder (tests) |

### Host start and stop
| # | Problem | Fix |
|---|---|---|
| 5 | Stop during first-time downloads was ignored; mining started anyway | Setup checks after each download and stops |
| 6 | Start while already mining silently ignored new settings | Refused with "stop first to apply new settings" |
| 7 | An existing Monero node on port 18081 made Averion's node restart forever | Detected before starting, with instructions to use the existing node |
| 8 | Another program on the stratum port made P2Pool restart forever | Port checked before starting, with a clear message |
| 9 | No disk space check before a 95-230 GB blockchain sync | Checked before the first sync |
| 10 | Windows: blockchain stored in the roaming profile (copied to servers on some networks) | Large data moved to %LocalAppData% |
| 11 | Remote node addresses unchecked; IPv6 addresses built broken URLs | Strict IP/host name check; IPv6-safe URLs; port ranges validated |
| 12 | Dashboard kept showing old pool stats after P2Pool stopped | Stats older than 3 minutes are hidden |

### Network-facing code
| # | Problem | Fix |
|---|---|---|
| 13 | No connection time or size limits (slow-request attacks from the LAN) | Read, write, idle and header limits on every server |
| 14 | Wrong tokens/codes each held a connection open for a delay; floods piled up | At most 8 delayed at once, the rest get "429 too many attempts" (test) |
| 15 | Check-ins could send unlimited text and register unlimited fake machines | Text fields clipped (UTF-8 safe); at most 256 machines tracked (tests) |
| 16 | Discovery answered any sender, so it could reflect traffic at others | Only answers private/VPN addresses, at most 20 replies a second |
| 17 | Local pages didn't check the requesting website's Origin; worker page lacked security headers | Origin and Sec-Fetch-Site checks; strict CSP, no framing, nosniff, no referrer on both pages (tests) |
| 18 | Worker host address accepted URL tricks like `evil.example/x?` that could send the token elsewhere | Only IP addresses and plain host names accepted (test) |
| 19 | Responses from the host and XMRig were read without a size limit | Limited |
| 20 | macOS worker read battery/idle state every 3 s even when no rule used them | Only read when a rule needs them |

### Downloads and keeping up with Monero
| # | Problem | Fix |
|---|---|---|
| 21 | Programs were never updated, so a Monero/P2Pool network upgrade would silently stop mining | Host checks for new official releases at start and every 12 h, shows "Updates available" with Update now; workers keep XMRig current daily |
| 22 | A failed unpack could leave a half-installed program | New versions unpack to a temporary folder and replace the old one only when complete; the old copy is restored on failure (test) |
| 23 | No limit on download size or unpacked size (disk filling) | 512 MB per download, 2 GB unpacked (test) |
| 24 | Downloads followed any redirect | Only HTTPS from the publishers' official sites, redirects included (test) |
| 25 | Archive file permissions copied as-is | setuid/setgid/world-writable bits stripped |

### Build pipeline
| # | Problem | Fix |
|---|---|---|
| 26 | Third-party build actions referenced by movable tags | Pinned to exact commits; Dependabot proposes reviewed updates |
| 27 | Every build job could write to the repository | Read-only by default; only the release job can publish |
| 28 | Built with an old Go release (no security fixes) | Builds use the current stable Go; tests run with the race detector; govulncheck checks for known vulnerabilities |

## Known limitations (not yet fixed)

- **Checksums, not signatures.** Downloads are checked against SHA-256 files from
  the same publisher (GitHub release / getmonero.org). If a publisher's release
  page itself were compromised, both would change. Verifying the publishers'
  GPG signatures is planned.
- **Fleet traffic is plain HTTP.** Fine on a home network; use a VPN across the internet.
- **Anyone on your network can mine into your P2Pool** (stratum port). This only adds hashrate to your wallet.
- **XMRig's local stats token is on its command line,** so other user accounts on the same computer could read your hashrate.
- **Untested on real hardware yet:** the Windows tray, the job-object cleanup, battery/idle detection on Windows and macOS, and the macOS menu bar app. They compile and the logic is tested, but they need a run on real machines (Milestone 1 of the CCS proposal).
