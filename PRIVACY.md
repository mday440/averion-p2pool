# Privacy policy

Averion P2Pool has no accounts, no analytics and no telemetry. The project
does not run any server and receives no data from you.

## Network connections the app makes

| When | To | Why | How to turn it off |
|---|---|---|---|
| First start, or when a tool is missing | `api.github.com`, `github.com` (P2Pool, XMRig releases), `downloads.getmonero.org`, `www.getmonero.org` | Download the official programs and their checksums | Put your own copies of `monerod`, `p2pool` and `xmrig` in the app's `tools` folder; the app then downloads nothing |
| While mining (host) | The Monero and P2Pool peer-to-peer networks | Run the node and the pool, as `monerod` and P2Pool always do | Stop mining, or use "Use a node I already run" to skip running a node |
| Pairing (worker) | A broadcast on your local network, answered only by Averion P2Pool hosts | Find your host | Type the host's address instead of searching |
| While mining (worker) | Your own host computer only | Mine and send hashrate to your dashboard | Pause or quit the worker |

Your wallet address is given to P2Pool on your own computer so it can pay
you. It is public on the P2Pool network, as with any P2Pool miner.

## Changes to your computer

- Settings, logs and downloaded programs are stored in your user config folder.
- The Windows installer can add three Windows Firewall rules (private networks
  only) and a sign-in startup shortcut. Both are optional checkboxes during
  install, and the uninstaller removes them.
- Uninstall with "Add or remove programs" (Windows). The blockchain and
  settings in your config folder are left for you to delete if you want.
