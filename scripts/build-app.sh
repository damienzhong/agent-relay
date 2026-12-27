#!/bin/bash
# Builds the development package dist/AgentRelay.app:
#   Contents/MacOS/AgentRelayApp   the Swift GUI process (LSUIElement)
#   Contents/MacOS/agentrelay      the Go CLI and background (darwin/arm64,
#                                  CGO_ENABLED=0)
#   Contents/Info.plist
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
# --install then moves it to /Applications/AgentRelay.app and starts it: it
# stops the running background (after the tasks being done, phone tasks and
# AI team tasks, are done; it lists them while it waits), quits the GUI
# process, replaces the installed copy, removes dist/AgentRelay.app, drops
# every other AgentRelay.app from Launch Services (they share the bundle
# identifier, which should resolve to the installed copy only) and opens
# the new copy. That copy keeps the LaunchAgent
# ~/Library/LaunchAgents/com.agentrelay.agent.plist pointing at
# /Applications and starts the background; the script waits until the
# installed agentrelay reports that program and this build's version. The
# copy it replaces is kept in the data directory's generations/ (the
# newest two) for 进化 「回到上一代」.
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
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources/assets"

GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=$version" \
	-o "$app/Contents/MacOS/agentrelay" ./cmd/agentrelay
swiftc -O -swift-version 5 -target arm64-apple-macos13.0 \
	-o "$app/Contents/MacOS/AgentRelayApp" macapp/Sources/*.swift
cp macapp/Info.plist "$app/Contents/Info.plist"
# install.sh reads the version here: running the unpacked program while it
# still has the quarantine attribute would wait on a Gatekeeper prompt.
plutil -replace AgentRelayVersion -string "$version" "$app/Contents/Info.plist"
cp assets/AppIcon.icns "$app/Contents/Resources/AppIcon.icns"
cp assets/agentrelay-240.png assets/agentrelay-preview.png "$app/Contents/Resources/assets/"
mkdir -p "$app/Contents/Resources/assets/dingtalk"
cp assets/dingtalk/* "$app/Contents/Resources/assets/dingtalk/"
plutil -lint "$app/Contents/Info.plist"

# Nested code first, then the bundle (which signs AgentRelayApp and seals
# the rest).
# The local identity of scripts/make-dev-cert.sh when this Mac has it (its
# designated requirement stays the same from build to build), otherwise ad
# hoc (SIGN_IDENTITY=- forces it). Neither the LaunchAgent nor secrets.json
# depends on which.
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
# This build's agentrelay stops the background: it first waits for the
# tasks being done (phone tasks and AI team tasks) and lists them; Ctrl-C
# there (exit 130) leaves everything as it is and installs nothing.
rc=0
"$app/Contents/MacOS/agentrelay" stop || rc=$?
if [ "$rc" = 130 ]; then
	echo "not installed: the background and its tasks were left running" >&2
	exit 1
fi
pkill -f 'AgentRelay\.app/Contents/MacOS/AgentRelayApp' || true
# 自我进化: a next generation on trial (a second background process for
# one team) stops too; the new copy settles the trial when it starts.
pkill -TERM -f 'agentrelay serve --pilot' || true
for _ in $(seq 90); do
	pgrep -f 'agentrelay serve --pilot' >/dev/null || break
	sleep 1
done
pkill -KILL -f 'agentrelay serve --pilot' || true
# open would hand the new copy's launch to a GUI process still quitting.
for _ in $(seq 20); do
	pgrep -f 'AgentRelay\.app/Contents/MacOS/AgentRelayApp' >/dev/null || break
	sleep 0.5
done
if [ -e "$dest" ]; then
	# 自我进化: the copy being replaced is kept as its generation (the
	# newest two), so 「回到上一代」 can put it back.
	data=${AGENTRELAY_DATA_DIR:-"$HOME/Library/Application Support/AgentRelay"}
	old=$(/usr/libexec/PlistBuddy -c 'Print :AgentRelayVersion' "$dest/Contents/Info.plist" 2>/dev/null || true)
	if [ -n "$old" ] && [ "$old" != "$version" ] && [ -d "$data" ]; then
		keep="$data/generations/$(printf '%s' "$old" | tr -c 'A-Za-z0-9._-' '_')"
		rm -rf "$keep"
		mkdir -p "$keep"
		ditto "$dest" "$keep/AgentRelay.app" || echo "could not keep $old" >&2
		ls -1t "$data/generations" | tail -n +3 | while IFS= read -r gone; do rm -rf "$data/generations/$gone"; done
	fi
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
	# Another copy of the app may answer; only the installed one, this build, counts.
	st=$("$dest/Contents/MacOS/agentrelay" status 2>/dev/null || true)
	if grep -qF "程序：$dest/Contents/MacOS/agentrelay" <<<"$st" && grep -qF "版本 ${version}，" <<<"$st"; then
		echo "installed $dest ($version), background running"
		exit 0
	fi
	sleep 1
done
echo "installed $dest ($version); its background did not answer in 90s." >&2
echo "运行 $dest/Contents/MacOS/agentrelay doctor 查看原因" >&2
exit 1
