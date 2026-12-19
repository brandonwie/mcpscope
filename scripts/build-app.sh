#!/bin/bash
# Builds build/MCPScope.app (Go CLI helper + release Swift menu bar app, ad-hoc signed).
# Usage: scripts/build-app.sh [--install]
#   --install also copies build/MCPScope.app to /Applications/MCPScope.app with backup & rollback.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
APP="$ROOT/build/MCPScope.app"
INSTALL_DST="/Applications/MCPScope.app"
LOG="/tmp/mcpscope-build-$(date +%Y%m%d-%H%M%S).log"
exec > >(tee -a "$LOG") 2>&1

STEP="preflight"
BACKUP_PATH=""
ROLLBACK_ARMED=0

on_err() {
  local rc=$?
  echo "FAIL exit $rc during step: $STEP (log: $LOG)" >&2
  if [ "$ROLLBACK_ARMED" -eq 1 ] && [ -n "$BACKUP_PATH" ] && [ -d "$BACKUP_PATH" ]; then
    echo "Rolling back $INSTALL_DST from $BACKUP_PATH ..." >&2
    rm -rf "$INSTALL_DST"
    ditto "$BACKUP_PATH" "$INSTALL_DST"
    codesign --verify "$INSTALL_DST" || true
    echo "Rollback complete." >&2
  fi
  exit "$rc"
}
trap on_err ERR

echo "[1/5] preflight checks"
for bin in go swift codesign ditto; do
  if ! command -v "$bin" >/dev/null 2>&1; then
    echo "missing required tool: $bin" >&2
    exit 1
  fi
done
echo "[1/5] ok"

STEP="go build"
echo "[2/5] build Go mcpscope helper"
cd "$ROOT"
mkdir -p "$ROOT/build"
nice -n 10 go build -p 2 -o "$ROOT/build/mcpscope" ./cmd/mcpscope
echo "[2/5] ok"

STEP="swift build"
echo "[3/5] swift build (release)"
cd "$ROOT/macos"
nice -n 10 swift build -c release -j 4 --product MCPScopeApp
SWIFT_BIN="$(swift build -c release --show-bin-path)/MCPScopeApp"
echo "[3/5] ok"

STEP="assemble app bundle"
echo "[4/5] assemble $APP"
rm -rf "$APP"
mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Helpers" "$APP/Contents/Resources"
cp "$SWIFT_BIN" "$APP/Contents/MacOS/MCPScopeApp"
cp "$ROOT/build/mcpscope" "$APP/Contents/Helpers/mcpscope"
chmod 0755 "$APP/Contents/MacOS/MCPScopeApp" "$APP/Contents/Helpers/mcpscope"

cat > "$APP/Contents/Info.plist" <<'PLIST'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleIdentifier</key><string>dev.brandonwie.mcpscope</string>
  <key>CFBundleName</key><string>MCPScope</string>
  <key>CFBundleExecutable</key><string>MCPScopeApp</string>
  <key>CFBundlePackageType</key><string>APPL</string>
  <key>CFBundleShortVersionString</key><string>0.2.0</string>
  <key>CFBundleVersion</key><string>2</string>
  <key>LSMinimumSystemVersion</key><string>14.0</string>
  <key>LSUIElement</key><true/>
</dict>
</plist>
PLIST

codesign --force --sign - "$APP/Contents/Helpers/mcpscope"
codesign --force --sign - "$APP"
codesign --verify --deep --strict "$APP"
"$APP/Contents/Helpers/mcpscope" --version
echo "[4/5] ok"

STEP="install"
# /Applications, not ~/Applications: macOS menu bar managers (e.g. Hidden Bar)
# can hide LSUIElement apps launched from ~/Applications.
if [ "${1:-}" = "--install" ]; then
  echo "[5/5] install to $INSTALL_DST"
  if [ -d "$INSTALL_DST" ]; then
    BACKUP_PATH="/tmp/MCPScope.app.backup-$(date +%Y%m%d-%H%M%S)"
    ditto "$INSTALL_DST" "$BACKUP_PATH"
    test -f "$BACKUP_PATH/Contents/Info.plist"
    ROLLBACK_ARMED=1
    echo "backed up existing app -> $BACKUP_PATH"
  fi
  rm -rf "$INSTALL_DST"
  ditto "$APP" "$INSTALL_DST"
  codesign --verify --deep --strict "$INSTALL_DST"
  "$INSTALL_DST/Contents/Helpers/mcpscope" --version
  ROLLBACK_ARMED=0
  echo "[5/5] ok (installed $INSTALL_DST)"
  if [ -n "$BACKUP_PATH" ]; then
    echo "rollback command: rm -rf '$INSTALL_DST' && ditto '$BACKUP_PATH' '$INSTALL_DST'"
  fi
else
  echo "[5/5] ok (built at $APP; pass --install to copy to $INSTALL_DST)"
fi
echo "log: $LOG"
