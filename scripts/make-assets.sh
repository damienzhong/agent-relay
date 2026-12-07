#!/bin/bash
# Regenerates the images shipped with AgentRelay from scripts/draw-assets.swift:
#   assets/AppIcon.icns              app icon, Contents/Resources/AppIcon.icns
#   assets/agentrelay-240.png        DingTalk robot icon (240×240, square corners)
#   assets/agentrelay-preview.png    DingTalk robot message preview (1280×800)
# build-app.sh copies the two PNGs to Contents/Resources/assets/, the paths
# dingtalksetup.Assets names. The results are committed; build-app.sh only
# copies them. Run this again after changing the drawing and commit what
# changed.
set -euo pipefail
cd "$(dirname "$0")/.."
work=dist/assets
if [ -e "$work" ]; then
	rm -r "$work"
fi
mkdir -p "$work" assets
swiftc -O -swift-version 5 -target arm64-apple-macos13.0 -o "$work/draw-assets" scripts/draw-assets.swift
"$work/draw-assets" "$work"
iconutil -c icns "$work/AppIcon.iconset" -o assets/AppIcon.icns
cp "$work/agentrelay-240.png" "$work/agentrelay-preview.png" assets/
sips -g pixelWidth -g pixelHeight assets/agentrelay-240.png assets/agentrelay-preview.png
iconutil -c iconset assets/AppIcon.icns -o "$work/check.iconset"
ls "$work/check.iconset"
shasum -a 256 assets/AppIcon.icns assets/agentrelay-240.png assets/agentrelay-preview.png
