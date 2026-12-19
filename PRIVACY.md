# Privacy policy

Averion P2Pool has no accounts, no analytics and no telemetry. The project
does not run any server and receives no data from you.

## Network connections the app makes

| When | To | Why | How to turn it off |
|---|---|---|---|
| First start, when a tool is missing, and when you click Update now | `api.github.com`, `github.com` (P2Pool, XMRig releases), `downloads.getmonero.org`, `www.getmonero.org` | Download the official programs and their checksums | Put your own copies of `monerod`, `p2pool` and `xmrig` in the app's `tools` folder; the app then downloads nothing |
| At start and every 12 hours (host), once a day (worker) | `api.github.com`, `downloads.getmonero.org` | Check whether newer official releases exist (no data about you is sent beyond a normal web request) | Add `"no_update_check": true` to `config.json` |
| While mining (host) | The Monero and P2Pool peer-to-peer networks | Run the node and the pool, as `monerod` and P2Pool always do | Stop mining, or use "Use a node I already run" to skip running a node |
| Only if you click the p2pool.observer link on the dashboard | That public site, in your browser | Lets you look up your wallet there yourself; the dashboard's own earnings come from your P2Pool only | Don't click it |
| Pairing (worker) | A broadcast on your local network, answered only by Averion P2Pool hosts | Find your host | Type the host's address instead of searching |
| While mining (worker) | Your own host computer only | Mine and send hashrate to your dashboard | Pause or quit the worker |

Your wallet address is given to P2Pool on your own computer so it can pay
you. It is public on the P2Pool network, as with any P2Pool miner.

## Changes to your computer

- Settings are stored in your user config folder; the blockchain and downloaded
  programs in `%LocalAppData%\AverionP2Pool` on Windows (the same folder on other systems).
- The Windows installer can add three Windows Firewall rules (private networks
  only) and a sign-in startup shortcut. Both are optional checkboxes during
  install, and the uninstaller removes them.
- The macOS app adds a login item only if you turn on **Start at login** in
  its menu.
- How to uninstall, and which folders hold your data, is in the
  [README](README.md#uninstalling). The blockchain and settings are left for you
  to delete if you want.
