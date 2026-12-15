#!/usr/bin/env bash
# Install an Averion P2Pool worker on a Raspberry Pi (or any 64-bit ARM Linux).
#
# XMRig publishes no ready-made build for 64-bit ARM Linux, so this builds
# XMRig from its official source code. It also builds Averion P2Pool from
# source, installs it as a service that starts at boot, and pairs it with your
# host.
#
#   curl -fsSLO https://raw.githubusercontent.com/mday440/averion-p2pool/main/scripts/install-pi-worker.sh
#   bash install-pi-worker.sh            # install (asks for a pairing code at the end)
#   bash install-pi-worker.sh --uninstall
#
# Needs: Raspberry Pi OS 64-bit (or another 64-bit ARM Linux with apt and
# systemd), internet access, and sudo. Takes about 15-30 minutes on a Pi 4.
set -euo pipefail

say()  { printf '\n\033[1;33m== %s\033[0m\n' "$*"; }
fail() { printf '\n\033[1;31mError: %s\033[0m\n' "$*" >&2; exit 1; }

CONF="${XDG_CONFIG_HOME:-$HOME/.config}/AverionP2Pool"
SRC="$HOME/.cache/averion-build"
BIN=/usr/local/bin/averion-p2pool
SERVICE=/etc/systemd/system/averion-worker.service

if [[ "${1:-}" == "--uninstall" ]]; then
  say "Removing the Averion P2Pool worker"
  sudo systemctl disable --now averion-worker 2>/dev/null || true
  sudo rm -f "$SERVICE" "$BIN"
  sudo systemctl daemon-reload
  rm -rf "$SRC"
  echo "Removed the program and service. Your settings and XMRig are in $CONF; delete that folder too if you want."
  exit 0
fi

# ---- checks -----------------------------------------------------------------
[[ "$(uname -m)" == "aarch64" ]] || fail "this needs 64-bit ARM (found $(uname -m)). On a regular PC, use the normal Linux download instead."
[[ "$(getconf LONG_BIT)" == "64" ]] || fail "this needs a 64-bit operating system. Install Raspberry Pi OS (64-bit) first."
command -v apt-get >/dev/null || fail "this script needs apt (Raspberry Pi OS / Debian / Ubuntu)."
command -v systemctl >/dev/null || fail "this script needs systemd."
mem_mb=$(awk '/MemTotal/ {print int($2/1024)}' /proc/meminfo)
if (( mem_mb < 3000 )); then
  echo "Note: this computer has ${mem_mb} MB of memory. Mining works best with 4 GB or more; with less it runs in a slower mode."
fi
echo "Note: mining keeps the CPU busy and hot. Use a heatsink or fan; the Pi slows itself down if it overheats."

# ---- build tools --------------------------------------------------------------
say "Installing build tools (needs sudo)"
sudo apt-get update -qq
sudo apt-get install -y -qq git build-essential cmake libuv1-dev libssl-dev libhwloc-dev curl python3 ca-certificates >/dev/null

# ---- Go (to build Averion P2Pool) ---------------------------------------------
GO=""
if command -v go >/dev/null && go version | grep -Eq 'go1\.(2[2-9]|[3-9][0-9])'; then
  GO=$(command -v go)
else
  say "Downloading Go from go.dev (checked against its published checksum)"
  read -r GOFILE GOSHA < <(curl -fsSL 'https://go.dev/dl/?mode=json' | python3 -c '
import json, sys
for rel in json.load(sys.stdin):
    if not rel.get("stable"): continue
    for f in rel["files"]:
        if f["os"] == "linux" and f["arch"] == "arm64" and f["kind"] == "archive":
            print(f["filename"], f["sha256"]); sys.exit()
')
  [[ -n "${GOFILE:-}" ]] || fail "couldn't find a Go download for linux/arm64."
  mkdir -p "$SRC"
  curl -fsSL -o "$SRC/$GOFILE" "https://go.dev/dl/$GOFILE"
  echo "$GOSHA  $SRC/$GOFILE" | sha256sum -c --quiet - || fail "Go download didn't match its checksum."
  rm -rf "$SRC/go" && tar -C "$SRC" -xzf "$SRC/$GOFILE" && rm -f "$SRC/$GOFILE"
  GO="$SRC/go/bin/go"
fi

# ---- Averion P2Pool -------------------------------------------------------------
say "Building Averion P2Pool"
rm -rf "$SRC/averion-p2pool"
git clone -q --depth 1 https://github.com/mday440/averion-p2pool "$SRC/averion-p2pool"
( cd "$SRC/averion-p2pool" && CGO_ENABLED=0 "$GO" build -trimpath \
    -ldflags "-s -w -X main.version=$(git rev-parse --short HEAD)-pi" -o "$SRC/averion-p2pool.bin" ./cmd/averion-p2pool )
sudo install -m 0755 "$SRC/averion-p2pool.bin" "$BIN"

# ---- XMRig from its official source ----------------------------------------------
TAG=$(curl -fsSL https://api.github.com/repos/xmrig/xmrig/releases/latest | python3 -c 'import json,sys; print(json.load(sys.stdin)["tag_name"])')
say "Building XMRig $TAG from its official source (this is the slow part: 10-30 minutes)"
rm -rf "$SRC/xmrig"
git clone -q --depth 1 --branch "$TAG" https://github.com/xmrig/xmrig "$SRC/xmrig"
jobs=$(nproc); (( mem_mb < 4000 && jobs > 2 )) && jobs=2   # avoid running out of memory while compiling
mkdir -p "$SRC/xmrig/build"
( cd "$SRC/xmrig/build" && cmake .. -DCMAKE_BUILD_TYPE=Release >/dev/null && make -j"$jobs" )
mkdir -p "$CONF/tools/xmrig"
install -m 0755 "$SRC/xmrig/build/xmrig" "$CONF/tools/xmrig/xmrig"
cp "$SRC/xmrig/LICENSE" "$CONF/tools/xmrig/LICENSE" 2>/dev/null || true
echo "XMRig installed at $CONF/tools/xmrig/xmrig"

# ---- service --------------------------------------------------------------------
say "Setting up the worker to start at boot"
sudo tee "$SERVICE" >/dev/null <<EOF
[Unit]
Description=Averion P2Pool worker
After=network-online.target
Wants=network-online.target

[Service]
User=$USER
ExecStart=$BIN worker --no-browser
Restart=on-failure
RestartSec=10
# Lower priority, so the Pi stays responsive for anything else it does
Nice=10

[Install]
WantedBy=multi-user.target
EOF
sudo systemctl daemon-reload

# ---- pair ---------------------------------------------------------------------------
say "Pair with your host"
if [[ -t 0 ]]; then
  echo "On your host computer's dashboard, click \"Create pairing code\"."
  read -r -p "Type the pairing code (like AV-XXXX-XXXX), or press Enter to do it later: " CODE
  if [[ -n "$CODE" ]]; then
    read -r -p "Host address (press Enter to find it automatically): " HOSTADDR
    if [[ -n "$HOSTADDR" ]]; then "$BIN" pair --code "$CODE" --host "$HOSTADDR" || true
    else "$BIN" pair --code "$CODE" || true; fi
  fi
fi
sudo systemctl enable --now averion-worker >/dev/null
sudo systemctl restart averion-worker

say "Done"
cat <<EOF
Check it:        averion-p2pool status
Pair later:      averion-p2pool pair --code AV-XXXX-XXXX   (then: sudo systemctl restart averion-worker)
Live log:        journalctl -u averion-worker -f
Stop / start:    sudo systemctl stop averion-worker   /   sudo systemctl start averion-worker
Uninstall:       bash install-pi-worker.sh --uninstall
EOF
