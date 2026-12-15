#!/bin/bash
# AgentRelay 卸载脚本：停掉后台，清掉 AgentRelay 写在别处的东西，把应用、
# 后台的启动定义和数据目录挪进废纸篓（不直接删，想恢复时从废纸篓拖回来）。
# 全程只用当前用户的权限，不需要管理员密码。
#
#   bash uninstall.sh               卸载（先问配置要不要保留，再列出要做的事，问一次再动手）
#   bash uninstall.sh --yes         不再问，直接卸载（配置也挪进废纸篓）
#   bash uninstall.sh --keep-data   保留数据目录（聊天工具的绑定、文件夹、记录、
#                                   工作站点的账号和登录态），以后重装接着用
#
# 不会动：你的文件夹和里面的改动、kiro-cli 和 codex 自己的登录和会话记录、
# ~/.kiro 里你自己的东西、Lark 或钉钉开放平台里建的应用。
#
# 随压缩包分发，和 install.sh 放在同一个文件夹；scripts/package.sh 把它放进
# 包里。AGENTRELAY_SYSTEM_APPS 只给测试用：替换 /Applications。
# AGENTRELAY_UNINSTALL_DRY_LAUNCHD=1 也只给测试用：不碰 launchd、不退出正在
# 运行的 AgentRelay 窗口进程、不改偏好设置，只打印本来会做的事。
set -euo pipefail
yes=
keep_data=
for a in "$@"; do
	case "$a" in
	--yes | -y) yes=1 ;;
	--keep-data) keep_data=1 ;;
	*)
		echo "用法：bash uninstall.sh [--yes] [--keep-data]" >&2
		exit 2
		;;
	esac
done
system_apps=${AGENTRELAY_SYSTEM_APPS:-/Applications}
dry=${AGENTRELAY_UNINSTALL_DRY_LAUNCHD:-}
label=com.agentrelay.agent
bundle_id=com.agentrelay.AgentRelay
uid=$(id -u)
data_dir="$HOME/Library/Application Support/AgentRelay"
plist="$HOME/Library/LaunchAgents/$label.plist"
caches="$HOME/Library/Caches/AgentRelay"

# 装在哪：两个「应用程序」，加上后台的启动定义指向的那一份（例如还在「下载」
# 里运行的）。
apps=()
add_app() {
	local p=$1
	[ -d "$p" ] || return 0
	for x in "${apps[@]+"${apps[@]}"}"; do
		[ "$x" = "$p" ] && return 0
	done
	apps+=("$p")
}
add_app "$system_apps/AgentRelay.app"
add_app "$HOME/Applications/AgentRelay.app"
program=
if [ -f "$plist" ]; then
	program=$(/usr/libexec/PlistBuddy -c 'Print :ProgramArguments:0' "$plist" 2>/dev/null || true)
	case "$program" in
	*/AgentRelay.app/Contents/MacOS/agentrelay) add_app "${program%/Contents/MacOS/agentrelay}" ;;
	esac
fi

# 用哪个 agentrelay 停后台、做清理：启动定义里的，其次装好的应用里的，
# 再次脚本模式装的。
cli=
candidates=("$program")
for a in "${apps[@]+"${apps[@]}"}"; do
	candidates+=("$a/Contents/MacOS/agentrelay")
done
candidates+=("$data_dir/bin/agentrelay")
for c in "${candidates[@]}"; do
	if [ -n "$c" ] && [ -x "$c" ]; then
		cli=$c
		break
	fi
done

# 配置留不留：没说的话先问（默认保留，重装时安装会问接着用还是重新开始）。
if [ -z "$keep_data" ] && [ -z "$yes" ] && [ -d "$data_dir" ] && [ -t 0 ]; then
	echo "配置要保留吗？保留的话，以后重装 AgentRelay 可以接着用（聊天工具的绑定、文件夹、记录、工作站点的账号和登录态）。"
	printf "保留输入 y 或直接回车，不保留（挪进废纸篓）输入 n：" >&2
	read -r answer || answer=
	case "$answer" in
	n | N | no | NO) ;;
	*) keep_data=1 ;;
	esac
fi
echo "要卸载的 AgentRelay："
found=0
for a in "${apps[@]+"${apps[@]}"}"; do
	echo "  应用            $a"
	found=1
done
[ -f "$plist" ] && echo "  后台的启动定义  $plist" && found=1
if [ -d "$data_dir" ]; then
	found=1
	if [ -n "$keep_data" ]; then
		echo "  数据目录        ${data_dir}（保留）"
	else
		echo "  数据目录        $data_dir"
		echo "                  （数据库和记录、聊天工具的应用密钥、工作站点的账号密码和专用 Chrome 的登录态、日志、收到的附件）"
	fi
fi
[ -d "$caches" ] && echo "  缓存            ${caches}（工作站点的截图）" && found=1
if [ "$found" = 0 ]; then
	echo "  没找到：这台 Mac 上没有装 AgentRelay，或者已经卸载过了。"
	exit 0
fi
echo "另外会删掉 AgentRelay 写进你文件夹里的 IDE 钩子文件，和 ~/.kiro/skills/work-platforms（工作站点的 skill）；你改过的不动。"
echo "这些都挪进废纸篓，不直接删。正在运行的任务会先停下（已经做的改动留在文件夹里）。"
if [ -z "$yes" ]; then
	printf "继续卸载？输入 y 回车：" >&2
	read -r answer || answer=
	case "$answer" in
	y | Y | yes | YES) ;;
	*)
		echo "没有卸载。"
		exit 1
		;;
	esac
fi

problems=0
note() { printf '  ! %s\n' "$1"; problems=$((problems + 1)); }
ok() { printf '  ✓ %s\n' "$1"; }

echo "卸载："
if [ -n "$cli" ]; then
	if "$cli" stop >/dev/null 2>&1; then
		ok "后台已停止"
	else
		note "后台没能正常停下，接下来直接卸下后台服务"
	fi
fi
if [ -n "$dry" ]; then
	echo "  （测试：本来会 launchctl bootout gui/$uid/${label}，退出 ${bundle_id}）"
else
	launchctl bootout "gui/$uid/$label" >/dev/null 2>&1 || true
	osascript -e "tell application id \"$bundle_id\" to quit" >/dev/null 2>&1 || true
	for a in "${apps[@]+"${apps[@]}"}"; do
		pkill -f "$a/Contents/MacOS/" 2>/dev/null || true
	done
	pkill -f "user-data-dir=$data_dir/wt-chrome" 2>/dev/null || true
	sleep 1
	if launchctl print "gui/$uid/$label" >/dev/null 2>&1; then
		note "后台服务还在 launchd 里：注销或重启一次 Mac 后会消失"
	else
		ok "后台服务已卸下"
	fi
fi
if [ -n "$cli" ] && [ -d "$data_dir" ]; then
	if out=$("$cli" cleanup 2>&1); then
		while IFS= read -r line; do [ -n "$line" ] && ok "$line"; done <<<"$out"
	else
		while IFS= read -r line; do [ -n "$line" ] && note "$line"; done <<<"$out"
	fi
elif [ -d "$data_dir" ]; then
	note "找不到 agentrelay 程序，没能清理文件夹里的 IDE 钩子文件；需要时自己删各文件夹里的 .kiro/hooks/agentrelay-ide-done.json"
fi

trash="$HOME/.Trash/AgentRelay-卸载-$(date +%Y%m%d-%H%M%S)"
mkdir -p "$trash"
move() {
	local what=$1 name=$2
	if mv "$what" "$trash/$name" 2>/dev/null; then
		ok "已挪进废纸篓：$what"
	else
		note "没能挪走 ${what}（在 Finder 里把它拖到废纸篓）"
	fi
}
i=0
for a in "${apps[@]+"${apps[@]}"}"; do
	i=$((i + 1))
	move "$a" "AgentRelay-$i.app"
done
[ -f "$plist" ] && move "$plist" "$label.plist"
[ -d "$data_dir" ] && [ -z "$keep_data" ] && move "$data_dir" "AgentRelay-数据目录"
[ -d "$caches" ] && move "$caches" "AgentRelay-缓存"
if [ -n "$dry" ]; then
	echo "  （测试：本来会导出并删除偏好设置 ${bundle_id}）"
elif defaults read "$bundle_id" >/dev/null 2>&1; then
	defaults export "$bundle_id" "$trash/$bundle_id.plist" 2>/dev/null || true
	defaults delete "$bundle_id" >/dev/null 2>&1 || true
	ok "已删除偏好设置（备份在废纸篓）"
fi
rmdir "$trash" 2>/dev/null || true

if [ -z "$dry" ] && pgrep -f "AgentRelay.app/Contents/MacOS/" >/dev/null 2>&1; then
	note "还有 AgentRelay 的进程在运行：$(pgrep -fl 'AgentRelay.app/Contents/MacOS/' | head -3 | tr '\n' ' ')"
fi
if security find-generic-password -s agentrelay.lark >/dev/null 2>&1 || security find-generic-password -s agentrelay.dingtalk >/dev/null 2>&1; then
	note "钥匙串里还有以前版本留下的条目：打开「钥匙串访问」，搜索 agentrelay，删除服务名是 agentrelay.lark、agentrelay.dingtalk 的条目"
fi
echo
if [ "$problems" = 0 ]; then
	echo "AgentRelay 已卸载。"
else
	echo "AgentRelay 已卸载，有 $problems 件事要你看一下（上面标 ! 的）。"
fi
[ -d "$trash" ] && echo "挪走的东西在废纸篓的「$(basename "$trash")」里；确定不要了再清空废纸篓。"
[ -n "$keep_data" ] && echo "数据目录保留在 ${data_dir}，重装后接着用。"
echo "Lark 或钉钉开放平台里建的应用和机器人不会自动删除，不用了请在开放平台里停用。"
