#!/bin/bash
# Builds the development package dist/AgentRelay.app:
#   Contents/MacOS/AgentRelayApp   the Swift GUI process (LSUIElement)
#   Contents/MacOS/agentrelay      the Go CLI and background (darwin/arm64,
#                                  CGO_ENABLED=0)
#   Contents/Info.plist
#   Contents/Library/LaunchAgents/com.agentrelay.agent.plist
#   Contents/Resources/AppIcon.icns
#   Contents/Resources/assets/     the DingTalk robot icon and message preview
#   Contents/Resources/assets/dingtalk/  the DingTalk card template and its import notes
#                                  (dingtalksetup.Assets is relative to
#                                  Contents/Resources; drawn by
#                                  scripts/make-assets.sh)
# signed. scripts/package.sh wraps it in the ZIP and, with a
# Developer ID, signs it again and has it notarized.
#
# Signed with "AgentRelay Local" when scripts/make-dev-cert.sh made it, ad hoc
# otherwise.
#
# --install then moves it to /Applications/AgentRelay.app and starts it. Every
# copy shares the bundle identifier, and launchd starts the login item from
# whichever copy Launch Services resolves, so the install stops the running
# background (its running tasks end), replaces the installed copy, removes
# dist/AgentRelay.app, drops every other AgentRelay.app from Launch Services
# has the installed copy unregister the login item, and opens the new copy,
# which registers it again. Replacing the bundle under a registered login
# item left launchd unable to start it (exit 78) until the owner turned it
# off and on in System Settings, with ad hoc and local signatures alike.
set -euo pipefail
install=
case "${1:-}" in
"") ;;
--install) install=1 ;;
*)
	echo "usage: scripts/build-app.sh [--install]" >&2
	exit 2
	;;
esac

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
# The local identity of scripts/make-dev-cert.sh when this Mac has it:
# its designated requirement survives rebuilds, so launchd keeps starting
# the login item and the keychain keeps handing out the secrets. Otherwise
# ad hoc (SIGN_IDENTITY=- forces it).
identity=${SIGN_IDENTITY:-}
if [ -z "$identity" ]; then
	identity=-
	if security find-identity -v -p codesigning | grep -qF '"AgentRelay Local"'; then
		identity="AgentRelay Local"
	fi
fi
codesign --force --sign "$identity" --identifier com.agentrelay.agentrelay "$app/Contents/MacOS/agentrelay"
codesign --force --sign "$identity" "$app"
codesign --verify --deep --strict --verbose=2 "$app"
echo "built $app ($version, signed: $identity)"
if [ -z "$install" ]; then
	exit 0
fi
dest=/Applications/AgentRelay.app
lsregister=/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister
if [ -x "$dest/Contents/MacOS/agentrelay" ]; then
	"$dest/Contents/MacOS/agentrelay" stop || true
fi
pkill -f 'AgentRelay\.app/Contents/MacOS/AgentRelayApp' || true
# The installed copy unregisters the login item it registered (copies from
# before this flag do not know it); the new copy registers it on open.
if [ "$(/usr/libexec/PlistBuddy -c 'Print :AgentRelayUnregisterLoginItem' "$dest/Contents/Info.plist" 2>/dev/null)" = true ]; then
	"$dest/Contents/MacOS/AgentRelayApp" --unregister-login-item || true
fi
# Registering again before launchd has dropped the old job keeps the old
# registration ("found existing item"), which launchd cannot start.
for _ in $(seq 30); do
	launchctl print "gui/$(id -u)/com.agentrelay.agent" >/dev/null 2>&1 || break
	sleep 1
done
sleep 3
if [ -e "$dest" ]; then
	rm -r "$dest"
fi
ditto "$app" "$dest"
rm -r "$app"
"$lsregister" -dump | sed -n 's/^path: *\(.*\/AgentRelay\.app\) (0x[0-9a-f]*)$/\1/p' | sort -u |
	while IFS= read -r p; do
		if [ "$p" != "$dest" ]; then
			"$lsregister" -u "$p" 2>/dev/null || true
		fi
	done
"$lsregister" -f "$dest"
open "$dest"
for _ in $(seq 90); do
	# Another copy of the app may answer; only the installed one counts.
	if "$dest/Contents/MacOS/agentrelay" status 2>/dev/null | grep -qF "程序：$dest/Contents/MacOS/agentrelay"; then
		echo "installed $dest ($version), background running"
		exit 0
	fi
	sleep 1
done
echo "installed $dest ($version); its background did not answer in 90s." >&2
echo "在「系统设置 → 通用 → 登录项」的「允许在后台」里把 AgentRelay 关掉再打开，然后运行 $dest/Contents/MacOS/agentrelay doctor 确认" >&2
exit 1
