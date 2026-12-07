#!/bin/bash
# Builds the development package dist/AgentRelay.app:
#   Contents/MacOS/AgentRelayApp   the Swift GUI process (LSUIElement)
#   Contents/MacOS/agentrelay      the Go CLI and background (darwin/arm64,
#                                  CGO_ENABLED=0)
#   Contents/Info.plist
#   Contents/Library/LaunchAgents/com.agentrelay.agent.plist
#   Contents/Resources/AppIcon.icns
#   Contents/Resources/assets/     the DingTalk robot icon and message preview
#   Contents/Resources/assets/dingtalk/  the DingTalk card template (build notes, later its JSON)
#                                  (dingtalksetup.Assets is relative to
#                                  Contents/Resources; drawn by
#                                  scripts/make-assets.sh)
# signed ad hoc. scripts/package.sh wraps it in the ZIP and, with a
# Developer ID, signs it again and has it notarized.
set -euo pipefail

cd "$(dirname "$0")/.."
app=dist/AgentRelay.app
version=${VERSION:-$(git describe --always --dirty 2>/dev/null || echo dev)}

if [ -e "$app" ]; then
	rm -r "$app"
fi
mkdir -p "$app/Contents/MacOS" "$app/Contents/Library/LaunchAgents" "$app/Contents/Resources/assets"

GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=$version" \
	-o "$app/Contents/MacOS/agentrelay" ./cmd/agentrelay
swiftc -O -swift-version 5 -target arm64-apple-macos13.0 \
	-o "$app/Contents/MacOS/AgentRelayApp" macapp/Sources/*.swift
cp macapp/Info.plist "$app/Contents/Info.plist"
cp macapp/LaunchAgents/com.agentrelay.agent.plist "$app/Contents/Library/LaunchAgents/"
cp assets/AppIcon.icns "$app/Contents/Resources/AppIcon.icns"
cp assets/agentrelay-240.png assets/agentrelay-preview.png "$app/Contents/Resources/assets/"
mkdir -p "$app/Contents/Resources/assets/dingtalk"
cp assets/dingtalk/* "$app/Contents/Resources/assets/dingtalk/"
plutil -lint "$app/Contents/Info.plist" "$app/Contents/Library/LaunchAgents/com.agentrelay.agent.plist"

# Nested code first, then the bundle (which signs AgentRelayApp and seals
# the rest).
codesign --force --sign - --identifier com.agentrelay.agentrelay "$app/Contents/MacOS/agentrelay"
codesign --force --sign - "$app"
codesign --verify --deep --strict --verbose=2 "$app"
echo "built $app ($version)"
