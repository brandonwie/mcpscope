#!/bin/bash
# Draws macos/Resources/AppIcon.icns from AppIcon.svg. Run it after you change the SVG and commit
# both files: scripts/build-app.sh only copies the .icns, so a normal build needs neither tool.
# AppIcon-small.svg, when it exists, is the simpler drawing for the 16 and 32 pixel images.
set -euo pipefail

RESOURCES="$(cd "$(dirname "$0")/../macos/Resources" && pwd)"
LARGE="$RESOURCES/AppIcon.svg"
SMALL="$RESOURCES/AppIcon-small.svg"
[ -f "$SMALL" ] || SMALL="$LARGE"

if ! command -v rsvg-convert >/dev/null 2>&1; then
  echo "missing required tool: rsvg-convert (brew install librsvg)" >&2
  exit 1
fi

WORK="$(mktemp -d "${TMPDIR:-/tmp}/mcpscope-icon.XXXXXX")"
trap 'rm -rf "$WORK"' EXIT
ICONSET="$WORK/AppIcon.iconset"
mkdir "$ICONSET"

draw() { # <pixels> <file name>
  local source="$LARGE"
  [ "$1" -gt 32 ] || source="$SMALL"
  # Only the width is set, so iconutil rejects a drawing that is not square.
  rsvg-convert --width "$1" "$source" --output "$ICONSET/$2"
}

for points in 16 32 128 256 512; do
  draw "$points" "icon_${points}x${points}.png"
  draw "$((points * 2))" "icon_${points}x${points}@2x.png"
done

if ! iconutil --convert icns "$ICONSET" --output "$WORK/AppIcon.icns"; then
  echo "iconutil refused the images. Is the viewBox of each SVG square?" >&2
  exit 1
fi
mv "$WORK/AppIcon.icns" "$RESOURCES/AppIcon.icns"
echo "wrote $RESOURCES/AppIcon.icns (16 and 32 px from ${SMALL##*/}, the rest from ${LARGE##*/})"
