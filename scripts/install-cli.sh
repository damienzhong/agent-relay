#!/bin/bash
# AgentRelay 脚本模式安装：不用 AgentRelay.app，只装程序本身和后台的启动定义。
# 给不允许运行 app 的电脑用（例如公司安全软件拦住了 app）。全程只用当前用户
# 的权限，不需要管理员密码。
#
#   bash install-cli.sh [--check] [--keep-data | --fresh] [程序路径]
#
#   --check        只检查，不安装
#   --keep-data    已经装过时不问，升级并保留配置
#   --fresh        已经装过时不问，全新安装：现在的配置挪到旁边的
#                  「AgentRelay-旧配置-日期时间」，不删
#   程序路径       agentrelay 可执行文件。省略时用和本脚本放在同一个文件夹里的
#                  AgentRelay.app/Contents/MacOS/agentrelay（只读取，不打开 app），
#                  或者同一个文件夹里的 agentrelay。
#
# 装到：
#   ~/Library/Application Support/AgentRelay/bin/agentrelay   程序
#   ~/Library/LaunchAgents/com.agentrelay.agent.plist         后台的启动定义
# 后台用这个程序直接运行，不经过 app。app 的登录项、通知等功能不会有；后台、
# 引导页和 agentrelay 命令都照常。
#
# 已经装过（有以前的配置）时，和 install.sh 一样先列出配置里有什么，问一次：
# 升级并保留配置（默认）、全新安装，还是取消。不在终端里运行时按升级并保留配置。
# AGENTRELAY_INSTALL_DRY=1 只给测试用：不停也不启动后台，只换文件。
set -euo pipefail
dry=${AGENTRELAY_INSTALL_DRY:-}
check_only=
mode=
bin_src=
for a in "$@"; do
	case "$a" in
	--check) check_only=1 ;;
	--keep-data) mode=keep ;;
	--fresh) mode=fresh ;;
	-*)
		echo "用法：bash install-cli.sh [--check] [--keep-data | --fresh] [程序路径]" >&2
		exit 2
		;;
	*) bin_src=$a ;;
	esac
done
here=$(cd "$(dirname "$0")" && pwd)
if [ -z "$bin_src" ]; then
	if [ -x "$here/AgentRelay.app/Contents/MacOS/agentrelay" ]; then
		bin_src="$here/AgentRelay.app/Contents/MacOS/agentrelay"
	elif [ -x "$here/agentrelay" ]; then
		bin_src="$here/agentrelay"
	fi
fi
data_dir="$HOME/Library/Application Support/AgentRelay"
bin_dir="$data_dir/bin"
bin="$bin_dir/agentrelay"
agents="$HOME/Library/LaunchAgents"
plist="$agents/com.agentrelay.agent.plist"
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
echo "检查这台 Mac（脚本模式，不用 AgentRelay.app）："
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
version=
if [ -n "$bin_src" ] && [ -x "$bin_src" ]; then
	version=$("$bin_src" version 2>/dev/null || true)
	pass "程序：$bin_src${version:+（${version}）}"
else
	fail "找不到 agentrelay 程序" "把安装包解压完整，或者运行 bash install-cli.sh /路径/agentrelay"
fi
if mkdir -p "$bin_dir" "$agents" 2>/dev/null && [ -w "$bin_dir" ] && [ -w "$agents" ]; then
	pass "能写 $bin_dir 和 ${agents}（都在你自己的用户目录里）"
else
	fail "不能写 $bin_dir 或 $agents" "这些文件夹应该属于你自己；公司的管理软件可能锁住了它们，请联系 IT"
fi
if launchctl print "gui/$uid" >/dev/null 2>&1; then
	pass "在图形登录会话里"
else
	fail "不在图形登录会话里（例如通过 ssh 登录）" "在这台 Mac 的桌面上打开「终端」运行"
fi
if launchctl print-disabled "gui/$uid" 2>/dev/null | grep -q "\"$label\" => disabled"; then
	warn "后台项目 $label 在「登录项」里被关掉了" "打开「系统设置 → 通用 → 登录项」，在「允许在后台」里打开它；这一步不需要管理员"
else
	pass "后台项目没有被关掉"
fi
# A background already registered by the app (same label, another program):
# installing over it would replace it behind the app's back.
if loaded=$(launchctl print "gui/$uid/$label" 2>/dev/null); then
	program=$(awk '$1 == "program" {print $3; exit}' <<<"$loaded" || true)
	if [ "$program" != "$bin" ]; then
		fail "后台已经由别的 AgentRelay 注册（${program}）" "用那份 AgentRelay.app 升级，或者先运行 $program stop 再重新安装"
	fi
fi
if [ -n "$version" ] && [ -x "$bin" ]; then
	warn "已经装过脚本模式的程序" "会覆盖成这次的版本"
fi
git_ok=
clt=$(xcode-select -p 2>/dev/null || true)
if { [ -n "$clt" ] && [ -x "$clt/usr/bin/git" ]; } || [ -x /opt/homebrew/bin/git ] || [ -x /usr/local/bin/git ]; then
	git_ok=1
fi
if [ -n "$git_ok" ]; then pass "有 git"; else warn "没有可用的 git" "git 仓库会按普通文件夹处理，不能代为推送"; fi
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
# The new program, outside the data directory (全新安装 moves that), asked
# what an earlier install left.
stage=$(mktemp -d "${TMPDIR:-/tmp}/agentrelay-install.XXXXXX")
trap 'rm -rf "$stage"' EXIT
cp "$bin_src" "$stage/agentrelay"
chmod 755 "$stage/agentrelay"
xattr -dr com.apple.quarantine "$stage/agentrelay" 2>/dev/null || true
survey=$("$stage/agentrelay" install-survey 2>/dev/null || true)
choice=keep
if [ -n "$survey" ]; then
	echo
	echo "这台 Mac 上已经有 AgentRelay："
	printf '%s\n' "$survey" | sed 's/^/  /'
	backup_hint="$(dirname "$data_dir")/AgentRelay-旧配置-日期时间"
	if [ -n "$mode" ]; then
		choice=$mode
	elif [ -t 0 ]; then
		echo "  1) 升级，保留配置（直接回车）"
		echo "  2) 全新安装：现在的配置挪到「${backup_hint}」，不删；新版从引导页重新开始"
		echo "  3) 取消，什么都不动"
		printf "选 1、2 或 3：" >&2
		read -r answer || answer=3
		case "$answer" in
		"" | 1) choice=keep ;;
		2) choice=fresh ;;
		*) choice=cancel ;;
		esac
	else
		echo "  不在终端里运行，按「升级，保留配置」继续（要全新安装就加 --fresh）"
	fi
fi
if [ "$choice" = cancel ]; then
	echo "没有安装，什么都没动。"
	exit 0
fi
echo
echo "安装到 ${bin}："
# Stop what runs from this location (an older run of the same mode).
if [ -z "$dry" ] && [ -x "$bin" ] && "$bin" status >/dev/null 2>&1; then
	"$bin" stop >/dev/null 2>&1 || true
	sleep 1
fi
if [ "$choice" = fresh ]; then
	if [ -x "$bin" ] && [ -d "$data_dir" ]; then
		"$bin" cleanup 2>&1 | sed 's/^/  /' || true
	fi
	if [ -z "$dry" ]; then
		pkill -f "user-data-dir=$data_dir/wt-chrome" 2>/dev/null || true
	fi
	if backup=$("$stage/agentrelay" install-reset 2>&1); then
		echo "  以前的配置挪到了 ${backup}（想找回时，把新的配置目录挪走，再把它改回原名 AgentRelay）"
	else
		echo "  $backup" >&2
		echo "没有安装：以前的配置没能挪开，什么都没换。确认后台已经停了（$bin status 显示后台没有运行），再运行一次。" >&2
		exit 1
	fi
	mkdir -p "$bin_dir"
	chmod 700 "$data_dir"
fi
tmp="$bin_dir/.agentrelay.installing"
rm -f "$tmp"
cp "$bin_src" "$tmp"
chmod 755 "$tmp"
# Only this copy: a file from the internet carries the quarantine attribute.
xattr -dr com.apple.quarantine "$tmp" 2>/dev/null || true
mv -f "$tmp" "$bin"
echo "  已复制到 $bin"
# The launch definition the app would write, with the program in place of the
# bundle: started at login, restarted unless it exits cleanly (ExitTimeOut
# gives the running tasks time to end).
ptmp="$agents/.com.agentrelay.agent.plist.installing"
cat >"$ptmp" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>$label</string>
	<key>ProgramArguments</key>
	<array>
		<string>$bin</string>
		<string>serve</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<dict>
		<key>SuccessfulExit</key>
		<false/>
	</dict>
	<key>ExitTimeOut</key>
	<integer>60</integer>
</dict>
</plist>
PLIST
plutil -lint "$ptmp" >/dev/null
mv -f "$ptmp" "$plist"
echo "  已写入后台的启动定义：$plist"
if [ -n "$dry" ]; then
	echo "  （测试：本来会启动后台、打开引导页）"
	exit 0
fi
echo "  启动后台……"
if "$bin" start; then
	if "$bin" setup; then
		echo
		echo "装好了。引导页已在浏览器里打开（运行 ${bin} setup --no-open 只打印地址）。"
	else
		echo
		echo "装好了，但引导页没有打开。运行 ${bin} setup 再打开一次。"
	fi
	echo "以后升级：解压新版，再运行一次 bash install-cli.sh。"
	echo "诊断：$bin doctor"
else
	echo "后台没有启动。运行 $bin doctor 看原因。" >&2
	exit 1
fi
