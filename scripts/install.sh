#!/bin/bash
# AgentRelay 安装脚本（R8.5）：装到「应用程序」或个人的「应用程序」，也用来升级。
# 全程只用当前用户的权限，不需要管理员密码，不弹授权框。
#
#   bash install.sh           检查本机环境，然后安装或升级
#   bash install.sh --check   只检查，不安装
#
# 随压缩包分发，和 AgentRelay.app 放在同一个文件夹。scripts/package.sh 把它
# 放进包里。AGENTRELAY_SYSTEM_APPS 只给测试用：替换 /Applications，用来模拟
# 不能写「应用程序」的账号。
set -euo pipefail

check_only=
case "${1:-}" in
"") ;;
--check) check_only=1 ;;
*)
	echo "用法：bash install.sh [--check]" >&2
	exit 2
	;;
esac

here=$(cd "$(dirname "$0")" && pwd)
src="$here/AgentRelay.app"
system_apps=${AGENTRELAY_SYSTEM_APPS:-/Applications}
user_apps="$HOME/Applications"
agents="$HOME/Library/LaunchAgents"
label=com.agentrelay.agent
uid=$(id -u)

blocked=0
affected=0
pass() { printf '  ✓ %s\n' "$1"; }
warn() {
	printf '  ! %s\n' "$1"
	printf '      怎么办：%s\n' "$2"
	affected=$((affected + 1))
}
fail() {
	printf '  ✗ %s\n' "$1"
	printf '      怎么办：%s\n' "$2"
	blocked=$((blocked + 1))
}

echo "检查这台 Mac："

if [ "$(uname -m)" = arm64 ]; then
	pass "Apple 芯片"
else
	fail "不是 Apple 芯片（$(uname -m)）" "AgentRelay 只支持 Apple 芯片的 Mac"
fi

os=$(sw_vers -productVersion)
if [ "${os%%.*}" -ge 13 ] 2>/dev/null; then
	pass "macOS $os"
else
	fail "macOS $os 太旧" "升级到 macOS 13 或更新版本"
fi

if [ -d "$src" ] && codesign --verify --deep --strict "$src" 2>/dev/null; then
	# Not by running it: the unpacked copy still has the quarantine attribute,
	# and running it would wait on a Gatekeeper prompt.
	new_version=$(/usr/libexec/PlistBuddy -c 'Print :AgentRelayVersion' "$src/Contents/Info.plist" 2>/dev/null || true)
	pass "安装包里的 AgentRelay.app（版本 ${new_version:-未知}）签名完整"
else
	new_version=
	fail "在 $here 里找不到完整的 AgentRelay.app" "重新解压压缩包，在解压出来的文件夹里运行 bash install.sh"
fi

if [ -w "$system_apps" ]; then
	dest_dir=$system_apps
	pass "能写「应用程序」（${system_apps}），装到这里"
else
	dest_dir=$user_apps
	pass "不能写「应用程序」（${system_apps}），装到你个人的「应用程序」（${user_apps}），不需要管理员"
	if [ -e "$user_apps" ] && [ ! -w "$user_apps" ]; then
		fail "不能写 $user_apps" "检查这个文件夹的权限，它应该属于你自己"
	fi
fi
dest="$dest_dir/AgentRelay.app"
if [ -e "$dest" ] && [ ! -w "$dest" ]; then
	fail "已有的 $dest 不能替换" "它可能是管理员装的；请管理员删掉它，或者让它留着、改用另一个位置"
fi
other=
for d in "$system_apps" "$user_apps"; do
	if [ "$d" != "$dest_dir" ] && [ -d "$d/AgentRelay.app" ]; then
		other="$d/AgentRelay.app"
	fi
done
if [ -n "$other" ]; then
	warn "$other 还有一份 AgentRelay" "安装后后台用新装的 ${dest}；不用的那份可以拖到废纸篓（在「应用程序」里的要管理员删，不删也不影响）"
fi

if mkdir -p "$agents" 2>/dev/null && [ -w "$agents" ]; then
	pass "能写 ${agents}（后台的启动定义放在这里）"
else
	fail "不能写 $agents" "这个文件夹应该属于你自己；公司的管理软件可能锁住了它，请联系 IT"
fi

if launchctl print "gui/$uid" >/dev/null 2>&1; then
	pass "在图形登录会话里"
else
	fail "不在图形登录会话里（例如通过 ssh 登录）" "在这台 Mac 的桌面上打开「终端」运行"
fi

if launchctl print-disabled "gui/$uid" 2>/dev/null | grep -q "\"$label\" => disabled"; then
	warn "后台项目 AgentRelay 在「登录项」里被关掉了" "打开「系统设置 → 通用 → 登录项」，在「允许在后台」里打开 AgentRelay；这一步不需要管理员"
else
	pass "后台项目没有被关掉"
fi

# Profiles that manage background items (com.apple.servicemanagement). Reading
# the installed profiles may need more rights; not knowing is not a failure.
if profiles_out=$(profiles show -type configuration 2>/dev/null); then
	if grep -q 'com.apple.servicemanagement' <<<"$profiles_out"; then
		warn "公司的描述文件在管理后台项目" "装完后看后台能不能起来；起不来的话，请 IT 允许 AgentRelay（安全团队放行说明里写了服务名和路径）"
	else
		pass "没有描述文件在管理后台项目"
	fi
else
	pass "读不到公司的描述文件，跳过（装完后会检查后台能不能起来）"
fi

# Never runs /usr/bin/git: without the Command Line Tools it opens their
# installer, which needs an administrator.
clt=$(xcode-select -p 2>/dev/null || true)
if { [ -n "$clt" ] && [ -x "$clt/usr/bin/git" ]; } || [ -x /opt/homebrew/bin/git ] || [ -x /usr/local/bin/git ]; then
	pass "有 git"
else
	warn "没有可用的 git（没装命令行开发者工具）" "git 仓库会按普通文件夹处理，不能代为推送；要用 git 的话，安装命令行开发者工具可能需要管理员，AgentRelay 不会替你触发安装"
fi

kiro=
for p in "$HOME/.local/bin/kiro-cli" /opt/homebrew/bin/kiro-cli /usr/local/bin/kiro-cli; do
	[ -x "$p" ] && kiro=$p && break
done
if [ -n "$kiro" ]; then pass "Kiro CLI：$kiro"; else pass "没有 Kiro CLI（要用 Kiro 的话，按引导页给的官网命令装到 ~/.local/bin，不需要管理员）"; fi
codex=
for p in /opt/homebrew/bin/codex /usr/local/bin/codex "$HOME/.local/bin/codex"; do
	[ -x "$p" ] && codex=$p && break
done
if [ -n "$codex" ]; then pass "Codex：$codex"; else pass "没有 Codex（要用 Codex 的话，引导页可以一键安装到 AgentRelay 自己的目录，不需要管理员）"; fi

echo
if [ "$blocked" -gt 0 ]; then
	echo "有 $blocked 项装不了，按上面的「怎么办」处理后再运行一次。"
	exit 1
fi
if [ "$affected" -gt 0 ]; then
	echo "有 $affected 项会受影响，见上面的「怎么办」；不影响安装。"
else
	echo "全部通过。"
fi
if [ -n "$check_only" ]; then
	exit 0
fi

echo
echo "安装到 ${dest}："

# Stop the background that runs now, wherever it was installed: it ends its
# running tasks and exits; KeepAlive does not restart a clean exit.
# Not loaded yet (a Mac that never ran AgentRelay): launchctl exits 113, and
# with pipefail the assignment would end the script without a word.
running=$(launchctl print "gui/$uid/$label" 2>/dev/null | awk '$1 == "program" {print $3; exit}' || true)
for p in "$running" "$dest/Contents/MacOS/agentrelay"; do
	if [ -n "$p" ] && [ -x "$p" ]; then
		"$p" stop >/dev/null 2>&1 || true
		break
	fi
done
pkill -f 'AgentRelay\.app/Contents/MacOS/AgentRelayApp' 2>/dev/null || true

mkdir -p "$dest_dir"
tmp="$dest_dir/.AgentRelay.app.installing"
rm -rf "$tmp"
ditto "$src" "$tmp"
# Only this copy: no 「仍要打开」 in Privacy & Security, no App Translocation.
xattr -dr com.apple.quarantine "$tmp" 2>/dev/null || true
rm -rf "$dest"
mv "$tmp" "$dest"
codesign --verify --deep --strict "$dest"
echo "  已复制，去掉了「从互联网下载」标记"

open "$dest"
echo "  已打开 AgentRelay，等后台从新装的应用运行……"
for _ in $(seq 90); do
	st=$("$dest/Contents/MacOS/agentrelay" status 2>/dev/null || true)
	if grep -qF "程序：$dest/Contents/MacOS/agentrelay" <<<"$st" && grep -qF "版本 ${new_version}，" <<<"$st"; then
		echo "  后台已运行（版本 ${new_version}）"
		echo
		echo "装好了。浏览器会打开引导页；以后升级，解压新版后再运行一次 bash install.sh。"
		echo "诊断：$dest/Contents/MacOS/agentrelay doctor"
		exit 0
	fi
	sleep 1
done
echo "  90 秒内后台没有从新装的应用运行起来。" >&2
echo "运行 $dest/Contents/MacOS/agentrelay doctor 看原因；公司管理后台项目时，请 IT 允许 AgentRelay。" >&2
exit 1
