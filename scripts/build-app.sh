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

# Type-checks a small view. In the macOS 27 SDK @State is a macro, and its compiler plugin comes
# only with Xcode, so this fails on a Mac that has just the Command Line Tools.
probe_sdk() {
  swiftc -typecheck -target "$(uname -m)-apple-macosx14.0" - 2>&1 <<'SWIFT'
import SwiftUI
struct Probe: View {
  @State private var on = false
  var body: some View { Toggle("", isOn: $on) }
}
SWIFT
}

# Newest first, one line for each name: "MacOSX26.5.sdk<tab>/real/path".
installed_sdks() {
  local tools dir sdk
  tools="$(xcode-select --print-path)"
  for dir in "$tools/SDKs" "$tools/Platforms/MacOSX.platform/Developer/SDKs" /Library/Developer/CommandLineTools/SDKs; do
    for sdk in "$dir"/MacOSX[0-9]*.sdk; do
      [ ! -d "$sdk" ] || printf '%s\t%s\n' "${sdk##*/}" "$(cd "$sdk" && pwd -P)"
    done
  done | sort -rV
}

# Keeps the default SDK when it works. If not, exports SDKROOT for the newest one that does.
choose_sdk() {
  local default error sdk tried
  if [ -n "${SDKROOT:-}" ]; then
    echo "SDK: $SDKROOT (you set SDKROOT)"
    return
  fi
  # The first run on a Mac compiles the SwiftUI interface and can take half a minute.
  echo "looking for a macOS SDK that compiles SwiftUI ..."
  if error="$(probe_sdk)"; then
    echo "SDK: $(xcrun --show-sdk-path) (default)"
    return
  fi
  default="$(cd "$(xcrun --show-sdk-path)" && pwd -P)"
  tried=":$default:"
  while IFS=$'\t' read -r _ sdk; do
    case "$tried" in *":$sdk:"*) continue ;; esac
    tried="$tried$sdk:"
    if SDKROOT="$sdk" probe_sdk >/dev/null; then
      export SDKROOT="$sdk"
      echo "SDK: $sdk (the default ${default##*/} cannot compile SwiftUI's @State here)"
      return
    fi
  done < <(installed_sdks)
  {
    echo "No macOS SDK on this Mac can build the app. The compiler says:"
    grep -m1 'error' <<<"$error" || echo "$error"
    echo "Install Xcode from the App Store, then run: sudo xcode-select --switch /Applications/Xcode.app"
    echo "Or update the Command Line Tools in System Settings > General > Software Update. They also"
    echo "bring the macOS 26 SDK, which needs no Xcode."
  } >&2
  return 1
}

echo "[1/5] preflight checks"
for bin in go swift codesign ditto; do
  if ! command -v "$bin" >/dev/null 2>&1; then
    echo "missing required tool: $bin" >&2
    exit 1
  fi
done
choose_sdk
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
cp "$ROOT/macos/Resources/AppIcon.icns" "$APP/Contents/Resources/AppIcon.icns"

VERSION="$("$ROOT/build/mcpscope" --version | awk 'NR == 1 && $1 == "mcpscope" { print $2 }')"
if [ -z "$VERSION" ]; then
  echo "cannot read the version from: build/mcpscope --version" >&2
  exit 1
fi
# Go records the commit in the binary. Read it there, so the app and its CLI name the same one.
COMMIT="$(go version -m "$ROOT/build/mcpscope" | awk -F= '
  /vcs\.revision=/ { commit = substr($2, 1, 12) }
  /vcs\.modified=true/ { dirty = "-dirty" }
  END { if (commit) print commit dirty }')"
# A source download has no Git history. It keeps the build number 0 of the tracked file.
BUILD=0
if [ "$(git -C "$ROOT" rev-parse --show-toplevel 2>/dev/null)" -ef "$ROOT" ]; then
  BUILD="$(git -C "$ROOT" rev-list --count HEAD 2>/dev/null)" || BUILD=0
fi
PLIST="$APP/Contents/Info.plist"
cp "$ROOT/macos/Resources/Info.plist" "$PLIST"
plutil -replace CFBundleShortVersionString -string "$VERSION" "$PLIST"
plutil -replace CFBundleVersion -string "$BUILD" "$PLIST"
plutil -replace MCPScopeCommit -string "$COMMIT" "$PLIST"
plutil -lint "$PLIST"

codesign --force --sign - "$APP/Contents/Helpers/mcpscope"
codesign --force --sign - "$APP"
codesign --verify --deep --strict "$APP"
"$APP/Contents/Helpers/mcpscope" --version
echo "[4/5] ok (version $VERSION, build $BUILD, commit ${COMMIT:-unknown})"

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
  CLI_DIR="$HOME/.local/bin"
  CLI_LINK="$CLI_DIR/mcpscope"
  CLI_TARGET="$INSTALL_DST/Contents/Helpers/mcpscope"
  mkdir -p "$CLI_DIR"
  if [ ! -e "$CLI_LINK" ] && [ ! -L "$CLI_LINK" ]; then
    ln -s "$CLI_TARGET" "$CLI_LINK"
    echo "linked CLI -> $CLI_LINK"
  elif [ -L "$CLI_LINK" ]; then
    CUR_TARGET="$(readlink "$CLI_LINK" || true)"
    case "$CUR_TARGET" in
      *mcpscope*)
        ln -sf "$CLI_TARGET" "$CLI_LINK"
        echo "updated CLI link -> $CLI_LINK"
        ;;
      *)
        echo "skipped CLI link: $CLI_LINK points to unrelated target ($CUR_TARGET)"
        ;;
    esac
  else
    echo "skipped CLI link: $CLI_LINK already exists as a regular file"
  fi
  case ":${PATH:-}:" in
    *":$CLI_DIR:"*) ;;
    *) echo "note: add '$CLI_DIR' to your PATH to run 'mcpscope' from any shell" ;;
  esac
  echo "[5/5] ok (installed $INSTALL_DST)"
  if "$CLI_TARGET" service status --json 2>/dev/null | grep -q '"loaded": true'; then
    echo "note: the background daemon still runs the old build. When no agent session needs it, run: mcpscope service install"
  fi
  if [ -n "$BACKUP_PATH" ]; then
    echo "rollback command: rm -rf '$INSTALL_DST' && ditto '$BACKUP_PATH' '$INSTALL_DST'"
  fi
else
  echo "[5/5] ok (built at $APP; pass --install to copy to $INSTALL_DST)"
fi
echo "log: $LOG"
