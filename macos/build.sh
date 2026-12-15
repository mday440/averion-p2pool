#!/bin/bash
# Builds "Averion P2Pool Worker.app" (universal: Apple Silicon + Intel).
# Run on macOS with Go and the Xcode command-line tools installed.
#   macos/build.sh 0.3.0
set -euo pipefail
VERSION="${1:-0.0.0-dev}"
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
OUT="$ROOT/dist/macos"
APP="$OUT/Averion P2Pool Worker.app"
rm -rf "$OUT" && mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources"

# Go program (both architectures, joined into one file)
for arch in arm64 amd64; do
  (cd "$ROOT" && CGO_ENABLED=0 GOOS=darwin GOARCH=$arch go build -trimpath \
    -ldflags "-s -w -X main.version=$VERSION" -o "$OUT/averion-p2pool-$arch" ./cmd/averion-p2pool)
done
lipo -create -output "$APP/Contents/Resources/averion-p2pool" "$OUT/averion-p2pool-arm64" "$OUT/averion-p2pool-amd64"

# Menu bar app
for t in arm64-apple-macos13.0 x86_64-apple-macos13.0; do
  swiftc -parse-as-library -O -target "$t" "$ROOT/macos/AverionWorker.swift" -o "$OUT/AverionWorker-${t%%-*}"
done
lipo -create -output "$APP/Contents/MacOS/AverionWorker" "$OUT/AverionWorker-arm64" "$OUT/AverionWorker-x86_64"

iconutil -c icns "$ROOT/assets/AppIcon.iconset" -o "$APP/Contents/Resources/AppIcon.icns"

cat > "$APP/Contents/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleName</key><string>Averion P2Pool Worker</string>
  <key>CFBundleDisplayName</key><string>Averion P2Pool Worker</string>
  <key>CFBundleIdentifier</key><string>io.github.mday440.averion-p2pool.worker</string>
  <key>CFBundleExecutable</key><string>AverionWorker</string>
  <key>CFBundleIconFile</key><string>AppIcon</string>
  <key>CFBundlePackageType</key><string>APPL</string>
  <key>CFBundleShortVersionString</key><string>${VERSION%%-*}</string>
  <key>CFBundleVersion</key><string>${VERSION}</string>
  <key>LSMinimumSystemVersion</key><string>13.0</string>
  <key>LSUIElement</key><true/>
  <key>NSHumanReadableCopyright</key><string>MIT License</string>
</dict>
</plist>
PLIST

# Ad-hoc signature so it runs on Apple Silicon. Not notarized yet: the first
# time, right-click the app and choose Open.
codesign --force --deep --sign - "$APP"
(cd "$OUT" && ditto -c -k --keepParent "Averion P2Pool Worker.app" "AverionP2Pool-Worker-macOS-$VERSION.zip")
echo "Built $OUT/AverionP2Pool-Worker-macOS-$VERSION.zip"
