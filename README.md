# Averion P2Pool

Run **one** P2Pool node on your main computer and point **all of your other
computers** at it, with one dashboard to start, stop and watch every machine.

- **Self-custodial:** P2Pool pays your own wallet directly. Averion P2Pool never holds coins and takes no fee.
- **Decentralized:** mines on [P2Pool](https://github.com/SChernykh/p2pool) instead of a centralized pool.
- **Verified downloads:** fetches the official Monero, P2Pool and XMRig releases and checks each against its publisher's SHA-256 checksum before running it.
- **Easy pairing:** workers find the host on your home network and join with a short code like `AV-7K3Q-M9TX`.
- **Earnings at a glance:** what P2Pool has paid to your wallet, your share of the next block, and an estimate per day for the whole fleet, read from your own P2Pool (no outside service).
- **Fleet rules:** set once on the host: only mine during off-peak hours, pause laptops on battery, only mine when nobody is using the computer, limit CPU threads. Override them per machine.
- **Free and open source:** MIT licensed.

> Status: early release. The maintainer has run it on the real Monero network
> with a Windows host and Windows, Mac and Raspberry Pi workers, including
> several computers mining together. Use at your own risk.

## How it works

```
  Worker (laptop) ──┐
  Worker (Mac mini) ─┼──► Host: P2Pool stratum :3333 ──► P2Pool network ──► your wallet
  Worker (desktop) ──┘        Fleet API :18991 (check-ins, pause/resume)
                              Dashboard 127.0.0.1:18990 (this computer only)
```

- **Host** runs `monerod` (or uses a node you already run), P2Pool (mini, nano
  or main sidechain) and optionally XMRig on the same computer.
- **Workers** run XMRig pointed at the host's P2Pool and check in every 15
  seconds with their hashrate. The host can pause or resume each one.
- Workers join with a **pairing code** from the host dashboard (valid 10
  minutes), which gives them the fleet's private token.
- **Fleet rules** are enforced on each worker, which re-checks them every few
  seconds, so mining stops quickly when someone sits down at the computer.
  Idle detection works on Windows and macOS; on Linux the idle rule is skipped.

## Quick start

1. On your main computer, install and choose **Host**. The dashboard opens in your browser.
2. Paste your Monero **primary** address (starts with `4`), pick a sidechain, and click **Start mining**.
   The first run downloads the node and syncs the blockchain, which can take a day or more.
3. On the host dashboard click **Create pairing code**. On each other computer, install and
   choose **Worker**; it finds the host on your network. Pick it and type the code.

Workers on other networks should connect through a VPN such as Tailscale or
WireGuard. Don't forward these ports on your router.

### Tray and menu bar

- **Windows:** Averion P2Pool runs in the notification area (system tray), with no
  console window. Right-click the icon for status, the dashboard, start/stop or
  pause/resume, and quit. Left-click opens the dashboard.
- **macOS:** *Averion P2Pool Worker.app* lives in the menu bar and shows the
  hashrate while mining, with Pause/Resume, Start at login and Quit. It is
  ad-hoc signed but not notarized yet, so the first time, right-click it and
  choose **Open**.

### Raspberry Pi (and other 64-bit ARM Linux) workers

XMRig publishes no ready-made build for 64-bit ARM Linux, so on a Pi the
install script builds XMRig from its official source (10-30 minutes), builds
Averion P2Pool, installs a service that starts at boot, and pairs it with your
host. Needs Raspberry Pi OS **64-bit**:

```
curl -fsSLO https://raw.githubusercontent.com/mday440/averion-p2pool/main/scripts/install-pi-worker.sh
bash install-pi-worker.sh
```

A Pi mines slowly (a few hundred H/s at most) and runs hot: use a heatsink or
fan. On a machine without a browser, use `averion-p2pool pair --code AV-XXXX-XXXX`
to join a host and `averion-p2pool status` to check on it.

### Uninstalling

- **Windows:** Settings → Apps → Installed apps → Averion P2Pool → Uninstall.
  This removes the program, its shortcuts and its firewall rules.
- **macOS:** quit the menu bar app, turn off **Start at login** first if you
  turned it on, then drag *Averion P2Pool Worker.app* to the Trash.
- **Your data:** the blockchain, downloaded programs and settings are kept in
  case you reinstall. Delete them by removing `%AppData%\AverionP2Pool` and
  `%LocalAppData%\AverionP2Pool` (Windows), `~/Library/Application Support/AverionP2Pool`
  (macOS) or `~/.config/AverionP2Pool` (Linux).

### Command line

```
averion-p2pool host   [--autostart] [--no-browser]
averion-p2pool worker [--no-browser]
averion-p2pool version
```

Settings live in your user config folder (`%AppData%\AverionP2Pool` on
Windows, `~/Library/Application Support/AverionP2Pool` on macOS,
`~/.config/AverionP2Pool` on Linux). The blockchain and downloaded programs go
in `%LocalAppData%\AverionP2Pool` on Windows and the same folder elsewhere.
`$AVERION_P2POOL_HOME` overrides both.

### Updates

Monero and P2Pool must be updated before network upgrades. The host checks for
new official releases at start and every 12 hours and shows **Updates
available** on the dashboard; **Update now** installs them (checked against
their checksums) and restarts mining. Workers keep XMRig up to date daily.

## Ports

| Port | Where | What |
|---|---|---|
| 18990 | host, 127.0.0.1 only | dashboard |
| 18991 | host, LAN/VPN | worker check-ins (needs fleet token) |
| 3333 | host, LAN/VPN | P2Pool stratum (workers mine here) |
| 18994/udp | host, LAN | answers worker discovery broadcasts |
| 18992 | worker, 127.0.0.1 only | worker status page |

## Download

Get the latest version from [Releases](https://github.com/mday440/averion-p2pool/releases).

**Code signing policy:** Windows builds are being set up for free code signing
by the SignPath Foundation open-source program (application pending), under
this project's [code signing policy](CODE_SIGNING_POLICY.md).

## Antivirus and code signing

Windows Defender and other antivirus tools flag every copy of XMRig (often as
"Trojan:Win32/CoinMiner") because malware bundles it to mine on other people's
computers. Averion P2Pool only installs the official release after checking it
against XMRig's published checksum, and tells you when an antivirus removes it.
To allow it: **Windows Security > Virus & threat protection > Protection
history**, select the item, then **Actions > Allow on device**, and start
mining again. Only do this for a miner you chose to install.

Release builds are not code-signed yet. Windows **Smart App Control** blocks
unsigned programs, so it will block Averion P2Pool until signing is in place.
Signing is planned through the SignPath Foundation open-source program; see the
[code signing policy](CODE_SIGNING_POLICY.md) and [privacy policy](PRIVACY.md).

## Security

See [SECURITY.md](SECURITY.md) and the latest review in [docs/AUDIT.md](docs/AUDIT.md).

## Building

Requires Go 1.22+. No other dependencies.

```
go test ./...
go build -o averion-p2pool ./cmd/averion-p2pool
```

Releases are built by GitHub Actions (`.github/workflows/release.yml`),
including the Windows installer (`installer/averion-p2pool.iss`, Inno Setup).

## Roadmap

- **Milestone 1:** host app, dashboard, fleet check-ins, pairing, fleet rules, Windows installer *(done, needs real-hardware testing)*
- **Milestone 2:** Windows tray icon and macOS menu bar worker app *(in progress)*
- **Milestone 3:** docs, testing on real hardware, 1.0 release

## License

MIT. See [LICENSE](LICENSE). Monero, P2Pool and XMRig keep their own licenses;
see [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
