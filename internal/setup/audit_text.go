package setup

import "strings"

// The console's 「记录」 shows an audit target (scheduler.auditTarget:
// a path category, a fixed word of Policy, a Kiro tool or a command with
// maybe ": <category>") in words: Text, then Code (a command, shown as
// code), then Note (what it touched). The raw target stays in the row and
// in the CSV.

// targetWords are Policy's path categories and fixed words.
var targetWords = map[string]string{
	"workspace":        "文件夹里的文件",
	"workspace-config": "文件夹里的 AI 配置和 git 设置",
	"other-workspace":  "别的工作文件夹",
	"inbox":            "收到的附件",
	"cache":            "AgentRelay 的缓存",
	"tmp":              "临时文件",
	"dev":              "系统设备文件",
	"outside":          "文件夹以外的文件",
	"unknown":          "认不出的路径",
	"cwd":              "当前目录",
	"credential":       "凭据",
	"agentrelay:data":  "AgentRelay 的数据",
	"agentrelay:app":   "AgentRelay 程序本身",
	"stdin":            "给正在运行的命令输入内容",
	"no-path":          "没写明路径的文件操作",
	"permission":       "要求关掉沙箱或跳过审批",
	"redirect":         "认不出的输出重定向",
	"dynamic-program":  "要运行的程序是临时拼出来的",
	"deploy-script":    "部署脚本",
	"empty-command":    "空命令",
	"nesting-too-deep": "嵌套太深的命令",
	"command-too-long": "太长的命令",
	"unparsed":         "解析不了的命令",
}

// toolWords are Kiro's tools by name.
var toolWords = map[string]string{
	"execute_bash": "执行命令", "shell": "执行命令", "fs_read": "读文件", "read_file": "读文件", "read": "读文件",
	"fs_write": "写文件", "write": "写文件", "str_replace": "改文件", "grep_search": "搜索文件内容", "grep": "搜索文件内容",
	"file_search": "找文件", "glob": "找文件", "list_directory": "看目录", "job_cancel": "停掉后台命令",
	"web_fetch": "打开网页", "web_search": "搜索网页", "use_aws": "调用 AWS",
}

// TargetText is an audit target in words; all empty for an empty one.
func TargetText(target string) (text, code, note string) {
	t := strings.TrimSpace(target)
	switch {
	case t == "":
		return "", "", ""
	case strings.HasPrefix(t, "tool:"):
		name := strings.TrimPrefix(t, "tool:")
		if w, ok := toolWords[name]; ok {
			return "工具：" + w, "", ""
		}
		return "工具", name, ""
	case strings.HasPrefix(t, "kind:"):
		return "认不出的动作", strings.TrimPrefix(t, "kind:"), ""
	}
	if w := categoryText(t); w != "" {
		return w, "", ""
	}
	cmd, cat, _ := strings.Cut(t, ":")
	cmd, cat = strings.TrimSpace(cmd), strings.TrimSpace(cat)
	if w := categoryText(cmd); w != "" && cat == "" {
		return w, "", ""
	}
	text = "运行"
	if cmd == "其他程序" { // scheduler.otherProgram: a program audit does not name
		text, cmd = "运行其他程序", ""
	}
	if cat != "" {
		if w := categoryText(cat); w != "" {
			note = w
		} else {
			note = cat
		}
	}
	return text, cmd, note
}

// categoryText is a path category or fixed word in words ("credential:ssh"
// is 凭据（ssh）), "" when t is none.
func categoryText(t string) string {
	if w, ok := targetWords[t]; ok {
		return w
	}
	if kind, ok := strings.CutPrefix(t, "credential:"); ok && kind != "" && !strings.ContainsAny(kind, " :") {
		return "凭据（" + kind + "）"
	}
	return ""
}
