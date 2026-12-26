#!/bin/bash
# Builds build/MCPScope.app (Go CLI helper + release Swift menu bar app, ad-hoc signed).
# With --install it also replaces the installed app, with a backup and a rollback.
set -euo pipefail

usage() {
  cat <<'USAGE'
Usage: scripts/build-app.sh [--install] [--install-dir DIR]

  (no option)        only build: the app is build/MCPScope.app
  --install          also install it as /Applications/MCPScope.app, restart the app
                     if it runs from there, and link the CLI at ~/.local/bin/mcpscope
  --install-dir DIR  do the same in DIR, for example ~/Applications if you have no
                     admin rights

Set SDKROOT to choose the macOS SDK yourself.
USAGE
}

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
APP="$ROOT/build/MCPScope.app"
INSTALL=0
# /Applications, not ~/Applications: macOS menu bar managers (e.g. Hidden Bar)
# can hide LSUIElement apps launched from ~/Applications.
INSTALL_DIR="/Applications"

while [ $# -gt 0 ]; do
  case "$1" in
    --install) INSTALL=1 ;;
    --install-dir)
      INSTALL=1
      INSTALL_DIR="${2:-}"
      [ $# -lt 2 ] || shift
      ;;
    --install-dir=*)
      INSTALL=1
      INSTALL_DIR="${1#*=}"
      ;;
    -h | --help)
      usage
      exit 0
      ;;
    *)
      echo "unknown option: $1" >&2
      usage >&2
      exit 2
      ;;
  esac
  shift
done
if [ -z "$INSTALL_DIR" ]; then
  echo "--install-dir needs a folder" >&2
  exit 2
fi
# The shell leaves the ~ of --install-dir=~/Applications alone.
case "$INSTALL_DIR" in
  \~ | \~/*) INSTALL_DIR="$HOME${INSTALL_DIR#\~}" ;;
esac
INSTALL_DST="$INSTALL_DIR/MCPScope.app"

LOG="/tmp/mcpscope-build-$(date +%Y%m%d-%H%M%S).log"
# tee must outlive Ctrl-C, a closed terminal and a closed pipe. Without it the output of a rollback
# is lost, and bash 3.2 then puts the lost text into the next $(...).
exec > >(
  trap '' HUP INT QUIT TERM PIPE
  exec tee -a "$LOG"
) 2>&1

STEP="preflight"
BACKUP_PATH=""
ROLLBACK_ARMED=0
DONE=0
OLD_APP=""  # pids of the installed app when the install began
SERVICES="" # pids of the services of the apps that were asked to quit

# Every end of the script comes here: a failure, an unset variable, a signal and the last line.
# The signal traps call it directly. With an exit in them, a second signal could skip the rollback.
leave() { # <exit code>
  trap '' HUP INT QUIT TERM PIPE # nothing may stop a rollback halfway
  [ "$DONE" -eq 0 ] || return 0
  DONE=1
  set +eu
  local rc=$1
  [ "$rc" -ne 0 ] || rc=1 # bash 3.2 reports 0 after an unset variable
  echo "FAIL exit $rc during step: $STEP (log: $LOG)" >&2
  [ "$ROLLBACK_ARMED" -eq 0 ] || roll_back
  exit "$rc"
}
trap 'leave $?' EXIT
trap 'leave 129' HUP
trap 'leave 130' INT
trap 'leave 131' QUIT
trap 'leave 141' PIPE
trap 'leave 143' TERM

# Puts a path in quotes, so that a printed command can be pasted into a shell. Not printf %q:
# bash 3.2 breaks letters such as Hangul into bytes that a terminal cannot show.
quoted() {
  local q=\'
  echo "$q${1//$q/$q\\$q$q}$q"
}

# env -i: see start_app.
open_command() {
  echo "env -i open $(quoted "$INSTALL_DST")"
}

roll_back() {
  # The new version can be up already, or the old one can still be on its way out.
  [ -z "$OLD_APP" ] || quit_app
  if [ -z "$BACKUP_PATH" ]; then
    rm -rf "$INSTALL_DST"
    echo "Removed the incomplete copy. There was no app at $INSTALL_DST before." >&2
    return
  fi
  echo "Rolling back $INSTALL_DST from $BACKUP_PATH ..." >&2
  if [ -d "$BACKUP_PATH" ] && ! same_app; then
    rm -rf "$INSTALL_DST"
    ditto "$BACKUP_PATH" "$INSTALL_DST"
  fi
  if same_app; then
    codesign --verify "$INSTALL_DST"
    echo "Rollback complete." >&2
  else
    echo "Rollback FAILED. The old version is safe in $BACKUP_PATH" >&2
  fi
  if [ -n "$OLD_APP" ] && [ -z "$(installed_app)" ]; then
    if start_app; then
      echo "Reopened the old version." >&2
    else
      echo "The old version did not start again. Open it yourself: $(open_command)" >&2
    fi
  fi
}

same_app() {
  diff -rq "$BACKUP_PATH" "$INSTALL_DST" >/dev/null 2>&1
}

# Prints the pids of the apps that run from $INSTALL_DST. With "quit" it also asks them to quit.
# It compares folders, not identifiers, so a copy in another folder keeps running. It fails when
# this shell cannot see the running apps.
installed_app() {
  osascript -l JavaScript - "$INSTALL_DST" "${1:-}" <<'JXA'
ObjC.import('AppKit');
const real = (path) => $.NSURL.fileURLWithPath(path).URLByResolvingSymlinksInPath.path.js;
function run([bundle, action]) {
  const pids = [];
  const apps = $.NSWorkspace.sharedWorkspace.runningApplications;
  // In a sandbox the list is empty. Anywhere else it holds at least the Finder or the Dock.
  if (Number(apps.count) === 0) throw new Error('macOS does not tell this shell which apps run');
  for (let i = 0; i < apps.count; i++) {
    const app = apps.objectAtIndex(i);
    if (app.bundleURL.isNil() || real(app.bundleURL.path) !== real(bundle)) continue;
    if (action === 'quit') app.terminate;
    pids.push(app.processIdentifier);
  }
  return pids.join(' ');
}
JXA
}

wait_until_gone() { # <deadline in $SECONDS> <pids>
  local pid
  for pid in $2; do
    while kill -0 "$pid" 2>/dev/null; do
      [ "$SECONDS" -lt "$1" ] || return 1
      sleep 0.2
    done
  done
}

# Fails when the installed app still runs after 10 seconds.
quit_app() {
  local pids deadline=$((SECONDS + 10))
  pids="$(installed_app)" || return 1
  if [ -n "$pids" ]; then
    SERVICES="$SERVICES $(pgrep -P "${pids// /,}" || true)"
    installed_app quit >/dev/null || return 1
    wait_until_gone "$deadline" "$pids" || return 1
  fi
  # The app stops its own service when it quits. Wait for that one too, also after a signal cut an
  # earlier call: a new app that finds the old service alive uses it, and then loses it.
  wait_until_gone "$deadline" "$SERVICES" || true
}

# Opens the installed app as a menu bar icon only, and checks that it stays up. open hands its own
# environment on. With CLAUDE_CONFIG_DIR or MCPSCOPE_STATE_DIR of this shell, the app would work on
# another profile until somebody quits it.
start_app() {
  local pids="" deadline=$((SECONDS + 20))
  env -i /usr/bin/open -g "$INSTALL_DST" --args --background || return 1
  while [ -z "$pids" ]; do
    [ "$SECONDS" -lt "$deadline" ] || return 1
    sleep 0.5
    pids="$(installed_app)" || return 1
  done
  sleep 1
  kill -0 "${pids%% *}"
}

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
    if ! xcrun --show-sdk-version >/dev/null; then
      echo "SDKROOT=$SDKROOT names no SDK on this Mac. Unset it, and the script chooses one." >&2
      return 1
    fi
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

# Links the CLI, but never touches a file or a link that belongs to something else. The app works
# without the link, so a failure here does not undo the install.
link_cli() { # <link> <target>
  local current
  if [ -z "${HOME:-}" ]; then
    echo "HOME is not set, so there is no folder for the CLI link." >&2
    return 1
  fi
  mkdir -p "${1%/*}" || return 1
  if [ ! -e "$1" ] && [ ! -L "$1" ]; then
    ln -s "$2" "$1" || return 1
    echo "linked CLI -> $1"
  elif [ -L "$1" ]; then
    current="$(readlink "$1" || true)"
    case "$current" in
      *mcpscope*)
        # -n: replace a link to a folder too, instead of writing into that folder.
        ln -sfn "$2" "$1" || return 1
        echo "updated CLI link -> $1"
        ;;
      *)
        echo "skipped CLI link: $1 points to unrelated target ($current)"
        ;;
    esac
  else
    echo "skipped CLI link: $1 already exists as a regular file"
  fi
}

# An app inside another app breaks the signature of the outer one, and the outer one stays old.
refuse_app_as_folder() { # <install folder>
  local path="$1/"
  case "$path" in
    *.app/*)
      echo "$1 is an app or lies inside one. Give the folder that holds the app:" >&2
      echo "  scripts/build-app.sh --install-dir $(quoted "$(dirname "${path%%.app/*}")")" >&2
      exit 1
      ;;
  esac
}

echo "[1/5] preflight checks"
for bin in go swift codesign ditto; do
  if ! command -v "$bin" >/dev/null 2>&1; then
    echo "missing required tool: $bin" >&2
    exit 1
  fi
done
if [ "$INSTALL" -eq 1 ]; then
  refuse_app_as_folder "$INSTALL_DIR" # before mkdir, which would make a folder with an app's name
  mkdir -p "$INSTALL_DIR" || true
  if [ ! -w "$INSTALL_DIR" ] || { [ -e "$INSTALL_DST" ] && [ ! -w "$INSTALL_DST" ]; }; then
    echo "You cannot write to $INSTALL_DST. Without admin rights, use a folder of your own:" >&2
    echo "  scripts/build-app.sh --install-dir ~/Applications" >&2
    exit 1
  fi
  if [ "$INSTALL_DIR" -ef "$ROOT/build" ]; then
    echo "$INSTALL_DIR holds the build itself. Choose another folder." >&2
    exit 1
  fi
  INSTALL_DST="$(cd "$INSTALL_DIR" && pwd)/MCPScope.app"
  refuse_app_as_folder "$(cd "$INSTALL_DIR" && pwd -P)" # a link or a relative path can lead there too
fi
choose_sdk
echo "[1/5] ok"

STEP="go build"
echo "[2/5] build Go mcpscope helper"
cd "$ROOT"
mkdir -p "$ROOT/build"
# A source download has no Git history. It keeps the build number 0 of the tracked Info.plist, and
# Go must not record the commit of another repository around it.
BUILD=0
VCS=false
if [ "$(git -C "$ROOT" rev-parse --show-toplevel 2>/dev/null)" -ef "$ROOT" ]; then
  BUILD="$(git -C "$ROOT" rev-list --count HEAD 2>/dev/null)" || BUILD=0
  VCS=auto
fi
nice -n 10 go build -p 2 -o "$ROOT/build/mcpscope" -buildvcs="$VCS" ./cmd/mcpscope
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
# Swift 6.4 does not tell the linker which SDK it used, so the binary names its minimum system
# instead (14.0), and macOS gives the app the look of that old version. Write the real SDK.
SDK_VERSION="$(xcrun --show-sdk-version)"
MIN_SYSTEM="$(vtool -show-build "$SWIFT_BIN" | awk '$1 == "minos" && !seen++ { print $2 }')"
vtool -set-build-version macos "$MIN_SYSTEM" "$SDK_VERSION" -replace \
  -output "$APP/Contents/MacOS/MCPScopeApp" "$SWIFT_BIN"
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

if [ "$INSTALL" -eq 1 ]; then
  echo "[5/5] install to $INSTALL_DST"
  STEP="back up the installed app"
  if [ -d "$INSTALL_DST" ]; then
    BACKUP_PATH="$(mktemp -d "/tmp/MCPScope.app.backup-$(date +%Y%m%d-%H%M%S)-XXXXXX")/MCPScope.app"
    ditto "$INSTALL_DST" "$BACKUP_PATH"
    same_app
    echo "backed up existing app -> $BACKUP_PATH"
  fi

  STEP="replace the installed app"
  ROLLBACK_ARMED=1
  NEXT="start it with: $(open_command)"
  if ! OLD_APP="$(installed_app)"; then
    NEXT="note: this shell cannot see whether MCPScope runs. If it does, it is still the old version. Quit it, then run: $(open_command)"
  elif [ -n "$OLD_APP" ]; then
    echo "MCPScope runs from there, so ask it to quit"
    quit_app || echo "MCPScope did not quit. The install continues, and the old version runs until you quit it."
  fi
  rm -rf "$INSTALL_DST"
  ditto "$APP" "$INSTALL_DST"
  codesign --verify --deep --strict "$INSTALL_DST"
  "$INSTALL_DST/Contents/Helpers/mcpscope" --version

  STEP="start the new version"
  # From here on a signal comes too late. macOS lists a new app only after a moment, and the app
  # starts its service even later, so a rollback in between would miss one of them. What is left
  # takes a few seconds and has its own time limits.
  trap '' HUP INT QUIT TERM PIPE
  if [ -n "$OLD_APP" ]; then
    if [ -n "$(installed_app)" ]; then
      NEXT="note: the old version still runs. Quit MCPScope, then run: $(open_command)"
    elif start_app; then
      NEXT="MCPScope runs again, now version $VERSION"
    else
      echo "MCPScope $VERSION did not start" >&2
      exit 1
    fi
  fi
  ROLLBACK_ARMED=0

  STEP="link the CLI"
  CLI_DIR="${HOME:-}/.local/bin"
  CLI_TARGET="$INSTALL_DST/Contents/Helpers/mcpscope"
  if link_cli "$CLI_DIR/mcpscope" "$CLI_TARGET"; then
    case ":${PATH:-}:" in
      *":$CLI_DIR:"*) ;;
      *) echo "note: add '$CLI_DIR' to your PATH to run 'mcpscope' from any shell" ;;
    esac
  else
    echo "note: the CLI is not linked. MCPScope $VERSION is installed and works without the link."
  fi
  echo "[5/5] ok (installed $INSTALL_DST)"
  echo "$NEXT"
  case "$("$CLI_TARGET" service status --json 2>/dev/null || true)" in
    *'"reason": "'[!\"]*) ;; # This command cannot manage that service.
    *'"loaded": true'*)
      # The link can be missing or a different command can come first in PATH.
      echo "note: the background service still runs the old build. Agents can go on with their work when you run: $(quoted "$CLI_TARGET") service install"
      ;;
  esac
  if [ -n "$BACKUP_PATH" ]; then
    echo "rollback command: rm -rf $(quoted "$INSTALL_DST") && ditto $(quoted "$BACKUP_PATH") $(quoted "$INSTALL_DST")"
  fi
else
  echo "[5/5] ok (built at $APP; pass --install to copy to $INSTALL_DST)"
fi
echo "log: $LOG"
DONE=1
