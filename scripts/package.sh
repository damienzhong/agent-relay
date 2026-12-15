#!/bin/bash
# Packages AgentRelay for Apple Silicon Macs (design「分发和验收」, R8.1).
#
#   scripts/package.sh
#       Development package dist/AgentRelay-macOS-arm64-dev.zip: the .app of
#       scripts/build-app.sh, signed ad hoc, not notarized.
#
#   scripts/package.sh --sign "Developer ID Application: <name> (<Team ID>)" \
#                      --notarize <notarytool keychain profile>
#       Public package dist/AgentRelay-macOS-arm64.zip: the .app signed again
#       with the Developer ID (hardened runtime, secure timestamp), submitted
#       to Apple's notary service, the ticket stapled to the .app, and the ZIP
#       made again from the stapled .app.
#
# The two options go together. The profile is stored once with
#   xcrun notarytool store-credentials <profile> --apple-id <Apple ID> --team-id <Team ID>
# which asks for an app-specific password and keeps it in the login keychain.
# VERSION=<version> sets the version, as for build-app.sh.
#
# Both ZIPs hold one folder, AgentRelay/, with AgentRelay.app, install.sh
# (scripts/install.sh, the install without administrator), uninstall.sh
# (scripts/uninstall.sh) and the notes:
# 先看我.txt (docs/先看我.txt), 使用说明.md (README.md), 详细说明.md
# (docs/user-guide.md), 安全团队放行说明.md (docs/EDR-allowlist.md) and the
# pictures the two guides show, images/ (docs/images). Links between them are
# rewritten to the names in the package; README's link to docs/development.md
# is dropped. The ZIP is unpacked into dist/package/verify and
# checked there: codesign --verify --deep --strict, the files the package must
# hold and, for the public package, xcrun stapler validate. dist/package is
# removed after a successful run and kept after a failed one.
#
# ZIPs are made with ditto -c -k --keepParent plus --norsrc: the build leaves
# com.apple.provenance on every file, which ditto would otherwise store as
# ._ files, and an unzip that does not merge them back puts them inside the
# bundle, where they break the signature. Nothing in the bundle needs an
# extended attribute (the signatures are in the Mach-O files and
# _CodeSignature, the stapled ticket is Contents/CodeResources).
set -euo pipefail

usage() {
	echo "usage: scripts/package.sh [--sign <Developer ID identity> --notarize <notarytool keychain profile>]" >&2
	exit 2
}

identity=
profile=
while [ $# -gt 0 ]; do
	case "$1" in
	--sign)
		[ $# -ge 2 ] || usage
		identity=$2
		shift 2
		;;
	--notarize)
		[ $# -ge 2 ] || usage
		profile=$2
		shift 2
		;;
	*) usage ;;
	esac
done
if [ -n "$identity$profile" ] && { [ -z "$identity" ] || [ -z "$profile" ]; }; then
	echo "--sign and --notarize go together: a public package is signed and notarized, a development package neither" >&2
	exit 2
fi

cd "$(dirname "$0")/.."
app=dist/AgentRelay.app
work=dist/package
if [ -n "$identity" ]; then
	zip=dist/AgentRelay-macOS-arm64.zip
	# Only a Developer ID Application certificate can be notarized for
	# distribution outside the App Store.
	identities=$(security find-identity -v -p codesigning)
	matches=$(grep -F -- "$identity" <<<"$identities" || true)
	if ! grep -q '"Developer ID Application: ' <<<"$matches"; then
		echo "no valid Developer ID Application identity matches \"$identity\" (security find-identity -v -p codesigning)" >&2
		exit 1
	fi
else
	zip=dist/AgentRelay-macOS-arm64-dev.zip
fi

if [ -e "$work" ]; then
	rm -r "$work"
fi
if [ -e "$zip" ]; then
	rm "$zip"
fi
mkdir -p "$work"

# Packages for other Macs: never the local identity of make-dev-cert.sh.
SIGN_IDENTITY=- scripts/build-app.sh

if [ -n "$identity" ]; then
	# Nested code first, then the bundle, as in build-app.sh. No
	# entitlements: see the verification record for what to try on the
	# signed build.
	codesign --force --options runtime --timestamp --sign "$identity" \
		--identifier com.agentrelay.agentrelay "$app/Contents/MacOS/agentrelay"
	codesign --force --options runtime --timestamp --sign "$identity" "$app"
	codesign --verify --deep --strict --verbose=2 "$app"
	codesign -dvv "$app" 2>&1 | grep -E '^(Identifier|Authority|TeamIdentifier|Timestamp|CodeDirectory)'

	ditto -c -k --norsrc --keepParent "$app" "$work/notarize.zip"
	# The status decides, not the exit code; errors go to the terminal.
	xcrun notarytool submit "$work/notarize.zip" --keychain-profile "$profile" --wait \
		--output-format json >"$work/notarize.json" || true
	status=$(plutil -extract status raw -o - "$work/notarize.json" 2>/dev/null || echo "no result")
	id=$(plutil -extract id raw -o - "$work/notarize.json" 2>/dev/null || true)
	echo "notarization ${id:-(no submission id)}: $status"
	if [ "$status" != Accepted ]; then
		cat "$work/notarize.json" >&2
		if [ -n "$id" ]; then
			xcrun notarytool log "$id" --keychain-profile "$profile" >&2 || true
		fi
		exit 1
	fi
	xcrun stapler staple "$app"
	xcrun stapler validate "$app"
fi

stage=$work/stage/AgentRelay
mkdir -p "$stage"
ditto "$app" "$stage/AgentRelay.app"
cp docs/先看我.txt "$stage/先看我.txt"
cp scripts/install.sh "$stage/install.sh"
cp scripts/uninstall.sh "$stage/uninstall.sh"
chmod 755 "$stage/install.sh" "$stage/uninstall.sh"
sed -e 's#(docs/images/#(images/#g; s#"docs/images/#"images/#g' \
	-e 's#(docs/user-guide\.md#(详细说明.md#g; s#(docs/EDR-allowlist\.md)#(安全团队放行说明.md)#g' \
	-e '/(docs\/development\.md)/d' README.md >"$stage/使用说明.md"
sed -e 's#(\.\./README\.md)#(使用说明.md)#g; s#(EDR-allowlist\.md)#(安全团队放行说明.md)#g' \
	docs/user-guide.md >"$stage/详细说明.md"
cp docs/EDR-allowlist.md "$stage/安全团队放行说明.md"
ditto docs/images "$stage/images"
ditto -c -k --norsrc --keepParent "$stage" "$zip"

# Check what a user unpacks.
verify=$work/verify
mkdir -p "$verify"
ditto -x -k "$zip" "$verify"
unpacked=$verify/AgentRelay
codesign --verify --deep --strict --verbose=2 "$unpacked/AgentRelay.app"
if [ -n "$identity" ]; then
	xcrun stapler validate "$unpacked/AgentRelay.app"
fi
missing=
for f in AgentRelay.app/Contents/Info.plist \
	AgentRelay.app/Contents/Resources/AppIcon.icns \
	AgentRelay.app/Contents/Resources/assets/agentrelay-240.png \
	AgentRelay.app/Contents/Resources/assets/agentrelay-preview.png \
	AgentRelay.app/Contents/Resources/assets/dingtalk/agentrelay-card.md \
	AgentRelay.app/Contents/Resources/assets/dingtalk/agentrelay-card.json \
	先看我.txt 使用说明.md 详细说明.md 安全团队放行说明.md images/overview.svg; do
	[ -f "$unpacked/$f" ] || missing="$missing $f"
done
for f in AgentRelay.app/Contents/MacOS/AgentRelayApp AgentRelay.app/Contents/MacOS/agentrelay install.sh uninstall.sh; do
	[ -f "$unpacked/$f" ] && [ -x "$unpacked/$f" ] || missing="$missing $f"
done
for f in $(grep -ohE 'images/[A-Za-z0-9_-]+\.(png|svg)' "$unpacked/使用说明.md" "$unpacked/详细说明.md" | sort -u); do
	[ -f "$unpacked/$f" ] || missing="$missing $f"
done
if grep -n '(docs/\|"docs/\|(\.\./' "$unpacked/使用说明.md" "$unpacked/详细说明.md" >&2; then
	missing="$missing (links into the repository, above)"
fi
if [ -n "$missing" ]; then
	echo "the package lacks:$missing" >&2
	exit 1
fi
echo "unpacked and checked: signature, the two executables, Info.plist, images, notes"
# The script-mode package for Macs where the app is not allowed: the program
# alone (no AgentRelay.app in it), the installer that runs it without the app,
# and a note. Same program as the app's, copied out of the built bundle.
cli_zip=${zip/AgentRelay-macOS/AgentRelay-cli-macOS}
cli_stage=$work/cli/AgentRelay
rm -rf "$work/cli"
mkdir -p "$cli_stage"
cp "$app/Contents/MacOS/agentrelay" "$cli_stage/agentrelay"
chmod 755 "$cli_stage/agentrelay"
cp scripts/install-cli.sh "$cli_stage/install-cli.sh"
cp scripts/uninstall.sh "$cli_stage/uninstall.sh"
chmod 755 "$cli_stage/install-cli.sh" "$cli_stage/uninstall.sh"
cat >"$cli_stage/先看我-脚本模式.txt" <<'NOTE'
AgentRelay 脚本模式（不用 AgentRelay.app）

这个包只有程序本身和一个安装脚本，没有 AgentRelay.app。给不能运行 app 的电脑用。

1. 在这个文件夹里打开「终端」，运行：
     bash install-cli.sh --check      先检查，只看结果，不安装
     bash install-cli.sh              安装，并打开引导页
2. 后台用 ~/Library/LaunchAgents/com.agentrelay.agent.plist 登录时自动运行。
3. 不用管理员密码；程序装在 ~/Library/Application Support/AgentRelay/bin。
4. 诊断：~/Library/Application Support/AgentRelay/bin/agentrelay doctor
5. 升级：不用先卸载，解压新版再运行一次 bash install-cli.sh；它会问保留配置还是全新安装（旧配置挪到旁边，不删）
6. 卸载：bash uninstall.sh（先问配置要不要保留；挪进废纸篓，不直接删）

没有 app 的窗口，所以添加工作区时在引导页里直接输入文件夹的完整路径（例如 /Users/你/项目）。
通知由 macOS 通知中心发出；如果没有弹出来，结果和提醒仍然会发到 Lark。
后台、引导页和 agentrelay 命令都照常。
NOTE
ditto -c -k --norsrc --keepParent "$cli_stage" "$cli_zip"
cli_verify=$work/cli-verify
mkdir -p "$cli_verify"
ditto -x -k "$cli_zip" "$cli_verify"
for f in agentrelay install-cli.sh uninstall.sh 先看我-脚本模式.txt; do
	[ -f "$cli_verify/AgentRelay/$f" ] || { echo "the script-mode package lacks $f" >&2; exit 1; }
done
[ -x "$cli_verify/AgentRelay/agentrelay" ] && [ -x "$cli_verify/AgentRelay/install-cli.sh" ] && [ -x "$cli_verify/AgentRelay/uninstall.sh" ] || { echo "script-mode files are not executable" >&2; exit 1; }
[ -e "$cli_verify/AgentRelay/AgentRelay.app" ] && { echo "the script-mode package holds the app" >&2; exit 1; }
echo "script-mode package: $cli_zip"
shasum -a 256 "$cli_zip"

# The ZIP is the result. A second AgentRelay.app on this Mac has the
# installed one's bundle identifier, which Launch Services may then resolve
# to it, so drop the built and unpacked apps from Launch Services and from
# disk.
lsregister=/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister
for p in "$app" "$stage/AgentRelay.app" "$unpacked/AgentRelay.app"; do
	"$lsregister" -u "$PWD/$p" 2>/dev/null || true
done
rm -r "$work" "$app"
if [ -n "$identity" ]; then
	echo "公开分发包：${zip}（Developer ID 签名，已公证，票据已装订）"
else
	echo "这是开发包，未签名公证：${zip}（ad-hoc 签名，只用于开发联调）"
fi
shasum -a 256 "$zip"
