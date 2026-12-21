package kiro

// Result.ErrorCode values the Kiro executor reports. Reason gives the text
// for cards and doctor.
const (
	// Line-level problems, reported with Result.NeedsOwner.
	ErrNotInstalled      = "kiro_missing"           // DependencyMissing
	ErrVersionUnverified = "version_unverified"     // VersionUnverified
	ErrLoginExpired      = "login_expired"          // LoginExpired
	ErrSelfCheck         = "guard_selfcheck_failed" // GuardSelfcheckFailed
	ErrConfigChanged     = "config_changed"         // ConfigCheckFailed: agent or sandbox file changed
	ErrSandboxInactive   = "sandbox_inactive"       // ConfigCheckFailed: sandboxStatus not active seatbelt
	ErrEngine            = "engine_unverified"      // ConfigCheckFailed: runStarted.engine not v3

	// Problems of this round or this workspace: the round is not done.
	ErrConfigInWorkspace = "kiro_config_in_workspace" // .kiro/hooks or .kiro/settings has files
	ErrAgentOverride     = "agent_override"           // .kiro/agents has an agentrelay* agent
	ErrPathUnsupported   = "path_unsupported"         // a path the rules need has glob characters
	ErrBadRequest        = "bad_request"              // model, effort or session ID is not a plain value
	ErrInvalidModel      = "invalid_model"            // runError InvalidModelError
	ErrConnectionReset   = "connection_reset"         // runError ServerConnectionResetError
	ErrQuotaExhausted    = "quota_exhausted"          // runError: the account reached its overage limit
	ErrKiro              = "kiro_error"               // any other runError
	ErrNoResult          = "no_result"                // kiro-cli ended without runFinished or with a failed status
	// ErrResumeFailed: --resume-id names a session kiro-cli cannot load;
	// the scheduler starts a new session in the same workspace.
	ErrResumeFailed = "resume_failed"
	// ErrSessionInIDE: the session is open in the Kiro IDE and running
	// there, or another program holds it (runError SessionHeldElsewhereError,
	// or the takeover could not take it).
	ErrSessionInIDE = "session_in_ide"
	// ErrModelList: Request.ModelCheck could not read the model list (the
	// network or the proxy is down); nothing was started.
	ErrModelList = "model_list_failed"
)

var reasons = map[string]string{
	ErrNotInstalled:      "找不到 kiro-cli，可能被删除或被安全软件隔离",
	ErrVersionUnverified: "kiro-cli 的版本还没有经过 AgentRelay 验证",
	ErrLoginExpired:      "Kiro 的登录已失效",
	ErrSelfCheck:         "Kiro 钩子自检没有通过，拦截可能失效",
	ErrConfigChanged:     "AgentRelay 写给 Kiro 的配置被改动了",
	ErrSandboxInactive:   "Kiro 的本地命令沙箱没有激活",
	ErrEngine:            "kiro-cli 没有使用经过验证的 v3 引擎",
	ErrConfigInWorkspace: "这个文件夹里给 Kiro 配了自动运行的命令，它们不受 AgentRelay 的安全限制，要你先允许，所以 AI 这次没有开始",
	ErrAgentOverride:     "这个文件夹里有和 AgentRelay 专属配置同名的 Kiro agent，会让拦截失效，所以没有运行",
	ErrPathUnsupported:   "工作文件夹或主目录的路径里有 Kiro 规则无法表示的字符（* ? [ ] { } \\），所以没有运行",
	ErrBadRequest:        "模型、effort 或会话标识的写法不对",
	ErrInvalidModel:      "所选模型现在不可用，可以在引导页改回默认模型",
	ErrConnectionReset:   "和 Kiro 服务的连接断了，可以再发一次",
	ErrQuotaExhausted:    "Kiro 账号这个月的额度和超额上限都用完了。到 Kiro 的账号设置里提高超额上限，或者等下个月重置",
	ErrKiro:              "Kiro 运行出错",
	ErrNoResult:          "Kiro 没有给出结果就结束了",
	ErrResumeFailed:      "原会话无法恢复",
	ErrModelList:         "读不到 Kiro 账号的模型列表，可能是网络或代理没连上",
	ErrSessionInIDE:      "这个会话在 Kiro IDE 里正在跑，为了不打断它，这一条没有执行。等它在 IDE 里停下来再发一次；或者发「/new 内容」开一个新任务",
}

// Reason is the everyday text for an ErrorCode, "" for unknown codes.
func Reason(code string) string { return reasons[code] }
