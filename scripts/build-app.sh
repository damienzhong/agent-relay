#!/bin/bash
# Builds the development package dist/AgentRelay.app:
#   Contents/MacOS/AgentRelayApp   the Swift GUI process (LSUIElement)
#   Contents/MacOS/agentrelay      the Go CLI and background (darwin/arm64,
#                                  CGO_ENABLED=0)
#   Contents/Info.plist
#   Contents/Library/LaunchAgents/com.agentrelay.agent.plist
# signed ad hoc. Developer ID signing, notarization and the ZIP are task 21.
set -euo pipefail

cd "$(dirname "$0")/.."
app=dist/AgentRelay.app
version=${VERSION:-$(git describe --always --dirty 2>/dev/null || echo dev)}

if [ -e "$app" ]; then
	rm -r "$app"
fi
mkdir -p "$app/Contents/MacOS" "$app/Contents/Library/LaunchAgents"

GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=$version" \
	-o "$app/Contents/MacOS/agentrelay" ./cmd/agentrelay
swiftc -O -swift-version 5 -target arm64-apple-macos13.0 \
	-o "$app/Contents/MacOS/AgentRelayApp" macapp/Sources/*.swift
cp macapp/Info.plist "$app/Contents/Info.plist"
cp macapp/LaunchAgents/com.agentrelay.agent.plist "$app/Contents/Library/LaunchAgents/"
plutil -lint "$app/Contents/Info.plist" "$app/Contents/Library/LaunchAgents/com.agentrelay.agent.plist"

# Nested code first, then the bundle (which signs AgentRelayApp and seals
# the rest).
codesign --force --sign - --identifier com.agentrelay.agentrelay "$app/Contents/MacOS/agentrelay"
codesign --force --sign - "$app"
codesign --verify --deep --strict --verbose=2 "$app"
echo "built $app ($version)"
