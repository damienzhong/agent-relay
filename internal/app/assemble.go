package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"agentrelay/internal/attachments"
	"agentrelay/internal/card"
	"agentrelay/internal/confchange"
	"agentrelay/internal/control"
	"agentrelay/internal/custommodel"
	"agentrelay/internal/doctor"
	"agentrelay/internal/evolve"
	"agentrelay/internal/executor"
	"agentrelay/internal/executor/custom"
	"agentrelay/internal/idesessions"
	"agentrelay/internal/im"
	"agentrelay/internal/im/devchat"
	"agentrelay/internal/kiroauth"
	"agentrelay/internal/kiroconf"
	"agentrelay/internal/kirousage"
	"agentrelay/internal/launchd"
	"agentrelay/internal/machine"
	"agentrelay/internal/memory"
	"agentrelay/internal/netproxy"
	"agentrelay/internal/ops"
	"agentrelay/internal/policy"
	"agentrelay/internal/pushproxy"
	"agentrelay/internal/redact"
	"agentrelay/internal/scheduler"
	"agentrelay/internal/secret"
	"agentrelay/internal/setup"
	"agentrelay/internal/setup/runcheck"
	"agentrelay/internal/skills"
	"agentrelay/internal/task"
	"agentrelay/internal/team"
	"agentrelay/internal/teamrun"
	"agentrelay/internal/wt"
)

// SecretStore is the secret store the channels and the setup page use:
// the secret file (secret.File) of the data directory.
type SecretStore = secret.Store

// Assembly builds the real components: Options.Build is Assembly.Build.
// The zero value is the product: the channels of the channel list, the
// executors per executor_profile, the secret file of the data directory,
// and at the start the move of earlier secrets out of the login keychain.
type Assembly struct {
	// Home and User are the owner's; empty takes the process's.
	Home, User string
	// Dev enables the local simulated channel (serve --foreground --dev):
	// devchat takes the place of the real channels and answers the setup
	// page's GUI requests. DevAddr is its address, empty 127.0.0.1 with a
	// port the system picks.
	Dev     bool
	DevAddr string
	// PageAddr is where the setup page listens with Dev (a walkthrough on
	// the ports it was given); "" lets the system pick.
	PageAddr string
	// Secrets replaces the secret file (tests).
	Secrets SecretStore
	// Keychain is where secrets of an earlier version are moved from at
	// the start (migrateSecrets). Nil is the login keychain when Secrets
	// is nil, and no move otherwise: tests never touch the login keychain.
	Keychain secret.Source
	// Executors replace the executors of executor_profile (tests: the
	// executortest fixtures, one per ID).
	Executors []executor.Executor
	// Verifier replaces the setup page's real-run verification (tests).
	Verifier setup.RunVerifier
	// CodexEffort is passed to Codex's turn/start (the real-executor tests
	// use "low"); empty keeps the owner's configured effort.
	CodexEffort string
	// Git is the git of AgentRelay's own calls; empty detects it the way
	// the setup page does.
	Git string
	// TickInterval is the scheduler's; 0 is its default (tests shorten it).
	TickInterval time.Duration
	// Built, when set, gets the system once it is built (tests).
	Built func(*System)
}

// System is everything Build made, for tests and the components.
type System struct {
	Models    *custommodel.Store // the custom models
	Monitor   *custommodel.Monitor
	Conf      *confchange.Service // 写回项目文件
	Evolve    *evolve.Service     // 进化
	DataDir   string              // the real path of the application data directory
	Home      string
	DB        *sql.DB
	Store     *task.Store
	Scheduler *scheduler.Scheduler
	Notifier  *card.Notifier
	// WT is 工作站点 (internal/wt): the work sites through the dedicated
	// Chrome, for `agentrelay wt`.
	WT       *wt.Service
	Memory   *memory.Worker // 从对话里自动记
	Setup    *setup.Service
	Page     *setup.Server
	Sessions *idesessions.Service
	Ops      *ops.Ops
	// TeamRun starts AI team collaboration tasks (P2.2).
	TeamRun  *teamrun.Runner
	Channels []*Channel
	Registry *im.Registry
	Dev      *devchat.Server // nil without --dev
	Recovery scheduler.Recovery
	Git      string

	deps Deps
	// postProduct sends a product version's files to the owner's verified
	// private chat, then posts its card and a 重新发送原件 card per file that
	// did not arrive (P2.3.3).
	postProduct func(ctx context.Context, c team.Card)
	// fullAccess reports the owner's 完全权限 (directHosts).
	fullAccess func() bool
	logf       func(format string, args ...any)
	closers    []func()
}

// Build implements Options.Build.
func (a Assembly) Build(d Deps) (Components, error) {
	sys, err := a.build(d)
	if err != nil {
		return Components{}, err
	}
	if a.Built != nil {
		a.Built(sys)
	}
	return sys.components(), nil
}

func (a Assembly) build(d Deps) (sys *System, err error) {
	logf := d.Log.Printf
	sys = &System{deps: d, logf: logf, DB: d.DB}
	defer func() {
		if err != nil {
			sys.close()
			sys = nil
		}
	}()
	if sys.DataDir, err = filepath.EvalSymlinks(d.DataDir); err != nil {
		return nil, fmt.Errorf("app: data directory: %w", err)
	}
	appData := sys.DataDir
	home, userName, tmp, err := a.owner()
	if err != nil {
		return nil, err
	}
	sys.Home = home
	sys.Store = task.New(d.DB, time.Now)
	store := sys.Store
	secrets, legacy := a.Secrets, a.Keychain
	if secrets == nil {
		secrets = secret.NewFile(appData)
		if legacy == nil {
			legacy = secret.Keychain{}
		}
	}
	if legacy != nil {
		// Before the channels and the setup page read any secret.
		migrateSecrets(context.Background(), d.DB, secrets, legacy, logf)
	}
	if _, err := executor.WriteGitConfig(appData, home); err != nil {
		logf("app: git config: %v", err)
	}

	// The setup page's settings are read by components built before it.
	var svcRef atomic.Pointer[setup.Service]
	settings := func() setup.Settings {
		if s := svcRef.Load(); s != nil {
			return s.Settings()
		}
		return setup.Settings{}
	}
	// proxy is the proxy every AI helper and route check gets: the one
	// typed in 「网络代理」, else the system proxy.
	proxy := func(ctx context.Context) netproxy.Settings { return setup.ProxyFor(ctx, settings(), netproxy.System) }

	// The custom models (第 6 版): their keys are screened out of
	// everything sent, their names shown on cards.
	sys.Models = custommodel.NewStore(appData, secrets)
	team.SetModelNames(sys.Models.Name)
	modelHTTP := custommodel.NewHTTPClient(func() netproxy.Settings { return proxy(context.Background()) })
	// Model lists every minute, DeepSeek's balance every 10 minutes, for
	// /status, the daily status and the console.
	sys.Monitor = &custommodel.Monitor{Store: sys.Models, HTTP: modelHTTP, Logf: logf}
	monCtx, monStop := context.WithCancel(context.Background())
	go sys.Monitor.Run(monCtx)
	sys.closers = append(sys.closers, monStop)

	sys.Registry = im.NewRegistry()
	reg := sys.Registry
	sys.fullAccess = func() bool { return settings().FullAccess }
	ask := &wtAsk{sys: sys, logf: logf, full: sys.fullAccess}
	if _, inBundle := AppBundle(d.Executable); inBundle && !a.Dev {
		ask.queue = d.GUI
	}
	sys.WT, err = wt.New(wt.Options{DataDir: appData, Home: home, Executable: d.Executable, Secrets: secrets,
		Proxy: proxy, Logf: logf, Confirm: ask.confirm, AskPhone: ask.askPhone, TellPhone: ask.tellPhone, AllowWrite: ask.allowWrite,
		Notify: sys.wtNotify, CheckEvery: 4 * time.Hour,
		AskCode: func(ctx context.Context, text string) {
			if sys.Ops != nil {
				sys.Ops.Notice(ctx, scheduler.NoticeWorkSiteCode, text)
			}
		},
		Audit: func(ctx context.Context, target, decision, from string) {
			if err := store.AppendAudit(ctx, task.AuditEvent{Type: "wt_access", Target: target, Decision: decision, DecisionSource: from}); err != nil {
				logf("wt: audit: %v", err)
			}
		}})
	if err != nil {
		return nil, err
	}
	sys.closers = append(sys.closers, sys.WT.Close)
	if err := sys.WT.RefreshSkill(); err != nil {
		logf("wt: skill: %v", err)
	}
	att, err := attachments.New(attachments.Config{Store: store, AppData: appData, Shots: sys.WT.ShotsDir(),
		Files: func(ch im.ID) im.Files {
			if ad, ok := reg.Get(ch); ok {
				if f, ok := ad.(im.Files); ok {
					return f
				}
			}
			return nil
		},
		Screen: func(text string) bool { return redact.Screen(text, sys.secrets()...) != text },
		Logf:   logf})
	if err != nil {
		return nil, err
	}
	sys.Notifier, err = card.New(card.Config{DB: d.DB, Store: store,
		Outbound: func(id im.ID) im.Outbound {
			if ad, ok := reg.Get(id); ok {
				return ad
			}
			return nil
		},
		Secrets: sys.secrets, Logf: logf, ModelName: sys.Models.Name,
		// The sessions are wired below; a card drawn before that shows the
		// task's first message instead.
		SessionTitle: func(ctx context.Context, exec task.Executor, id string) string {
			if sys.Sessions == nil {
				return ""
			}
			return sys.Sessions.SessionTitle(ctx, exec, id)
		}})
	if err != nil {
		return nil, err
	}

	if a.Dev {
		if sys.Dev, err = devchat.New(devchat.Config{DB: d.DB, Cards: sys.Notifier, Addr: a.DevAddr,
			StateFile: filepath.Join(appData, "devchat.json"), Logf: logf}); err != nil {
			return nil, err
		}
		sys.closers = append(sys.closers, sys.Dev.Close)
		logf("app: devchat (the local simulated channel) at %s", sys.Dev.URL())
	}
	env := ChannelEnv{DB: d.DB, DataDir: appData, Home: home, Secrets: secrets, Cards: sys.Notifier, Settings: settings, Logf: logf}
	for _, f := range channelList(sys.Dev) {
		ch, err := f.New(env)
		if err != nil {
			return nil, fmt.Errorf("app: channel %s: %w", f.ID(), err)
		}
		if ch.Close != nil {
			sys.closers = append(sys.closers, ch.Close)
		}
		if err := reg.Register(ch.Adapter); err != nil {
			return nil, err
		}
		sys.Channels = append(sys.Channels, ch)
	}

	sys.Git = a.Git
	if sys.Git == "" {
		sys.Git = findGit(settings().LoginPath)
	}
	execs := executor.NewRegistry()
	var kiroEx *profileKiro
	var codexEx *profileCodex
	var claudeEx *profileClaude
	// One syncer for every use, so syncs never overlap: before each Kiro
	// run, before each quota read, and the setup page's check.
	syncer := &kiroauth.Syncer{Paths: kiroauth.DefaultPaths(home, appData)}
	if a.Executors != nil {
		for _, e := range a.Executors {
			if err := execs.Register(e); err != nil {
				return nil, err
			}
		}
	} else {
		kiroEx = &profileKiro{db: d.DB, home: filepath.Join(appData, "kiro-home"), ideHome: filepath.Join(appData, "kiro-home-ide"), guard: d.Guard, logf: logf,
			authSync: func(ctx context.Context) error {
				if !settings().KiroIDELogin {
					return nil
				}
				_, err := syncer.Sync(ctx)
				return err
			}}
		codexEx = &profileCodex{db: d.DB, home: home, effort: a.CodexEffort, logf: logf}
		if err := execs.Register(kiroEx); err != nil {
			return nil, err
		}
		if err := execs.Register(codexEx); err != nil {
			return nil, err
		}
		claudeEx = &profileClaude{db: d.DB, logf: logf}
		if err := execs.Register(claudeEx); err != nil {
			return nil, err
		}
		// No API key leaves this process: the custom executor talks to the
		// model itself, through AgentRelay's proxy settings.
		if err := execs.Register(&custom.Executor{Models: sys.Models, Sessions: filepath.Join(appData, "custom-sessions"),
			HTTP: modelHTTP, Logf: logf}); err != nil {
			return nil, err
		}
	}

	// The Kiro account's credits, for the console, the daily status and
	// the footers of result cards and IDE pushes.
	usage := &kirousage.Cache{Client: kirousage.Client{Database: kiroauth.DefaultPaths(home, appData).Database}, Logf: logf,
		Before: func(ctx context.Context) {
			if settings().KiroIDELogin {
				if _, err := syncer.Sync(ctx); err != nil {
					logf("kiro ide login sync: %v", err)
				}
			}
		}}
	quota := func() string { u, _ := usage.Get(); return u.Text() }
	// 进化: the month's credits (used, limit; 0 when unknown).
	credits := func() (float64, float64) {
		if u, err := usage.Get(); err == nil && u != nil {
			return u.Used, u.Limit
		}
		return 0, 0
	}

	threads := &codexThreads{db: d.DB, home: home, user: userName, tmp: tmp, dir: filepath.Join(appData, "ide-import"), settings: settings,
		proxy: proxy}
	sys.Sessions, err = idesessions.New(idesessions.Config{DB: d.DB, Store: store, Notifier: sys.Notifier,
		Settings: func() idesessions.Settings {
			st := settings()
			return idesessions.Settings{NotifyBinding: st.NotifyBinding, IDEPush: st.IDEPush, Shared: !st.Strict || st.FullAccess,
				PushTo: st.IDEPushTo, PushGroupChat: st.IDEPushGroup}
		},
		Quota:   quota,
		AppData: appData, KiroSessions: filepath.Join(home, ".kiro", "sessions"),
		KiroIDE: filepath.Join(home, "Library", "Application Support", "Kiro", "User", "workspaceStorage"), Codex: threads, Logf: logf})
	if err != nil {
		return nil, err
	}
	sys.closers = append(sys.closers, sys.Sessions.Close)
	bundle, _ := AppBundle(d.Executable)
	// The proxy Kiro reaches its model service through: down, Kiro runs on
	// the owner's stand-in model without it, and the owner hears of it.
	proxyWatch := &netproxy.Watch{Host: doctor.ModelHosts["kiro"].Host, CacheFor: 20 * time.Second, Settings: proxy}
	sys.Scheduler, err = scheduler.New(scheduler.Config{Store: store, Executors: execs, Notifier: sys.Notifier,
		WorkSiteWrite: func(_ context.Context, id int64, approve bool) string {
			if sys.WT == nil {
				return "这个确认已经处理过了。"
			}
			return sys.WT.DecideWrite(id, approve, "phone")
		},
		// The buttons of an AI team result card: local reads and one
		// event, never an AI.
		TeamTask: func(ctx context.Context, id int64, option, request string, binding int64) (string, string, bool) {
			s := svcRef.Load()
			if s == nil {
				return "", "AgentRelay 还在启动，请稍后再点。", false
			}
			var rcpt *team.Recipient
			var why string
			if _, _, ok := team.ParseResendOption(option); ok || team.EvidenceOption(option) || team.IsReleaseOption(option) {
				// A release card's buttons (P3) act only for the project's
				// owner: the tap must come from the verified private chat.
				// 重新发送原件, and 看证据 of a test loop's card (P2.3.4): to
				// the private chat this tap came from, confirmed again now
				// (not verified, another binding or a group: nothing sent).
				rcpt, why = ownerRecipient(ctx, d.DB, reg, settings().NotifyBinding, binding)
			}
			post := func(ctx context.Context, c team.Card) {
				if sys.TeamRun != nil {
					sys.TeamRun.Post(ctx, c)
				}
			}
			if strings.HasPrefix(option, "evo-") {
				// 进化: only the owner, from the verified private chat.
				if rcpt, why := ownerRecipient(ctx, d.DB, reg, settings().NotifyBinding, binding); rcpt == nil {
					return "进化", "没有处理：" + why + "。请回到电脑「进化」里处理。", false
				}
				text, err := evoTap(ctx, d.DB, s, sys.Evolve, id, option, credits)
				var refused evolve.Invalid
				if errors.As(err, &refused) {
					return "进化", string(refused), false
				}
				if err != nil {
					logf("evolve %d %s: %v", id, option, err)
					return "进化", "没能处理，请回到电脑「进化」里看。", false
				}
				s.WakeTeam()
				return "进化", text, false
			}
			if option == "br-look" {
				return "管家", "好，回到电脑在团队的「工作台」里看，完整的表能复制 Markdown 或 CSV。", false
			}
			if option == "br-ok" || option == "br-pc" || strings.HasPrefix(option, "bn-") {
				// 团队管家: only the owner, from the verified private chat
				// (就这么办 hires and hands work over).
				if rcpt, why := ownerRecipient(ctx, d.DB, reg, settings().NotifyBinding, binding); rcpt == nil {
					return "管家", "没有处理：" + why + "。请回到电脑在团队的工作台里处理。", false
				}
				if strings.HasPrefix(option, "bn-") {
					n, _ := strconv.Atoi(strings.TrimPrefix(option, "bn-"))
					title, text := s.PhoneNote(ctx, id, n, request)
					return title, text, false
				}
				title, text := s.PhoneRec(ctx, id, option, request)
				return title, text, false
			}
			if option == "mem-ok" || option == "mem-no" {
				// 分工提议: only the owner, from the verified private chat.
				if rcpt, why := ownerRecipient(ctx, d.DB, reg, settings().NotifyBinding, binding); rcpt == nil {
					return "分工提议", "没有处理：" + why + "。请回到电脑「技能与记忆 → 成员表现」里处理。", false
				}
				action := map[string]string{"mem-ok": "accept", "mem-no": "decline"}[option]
				text, err := team.DecideMember(ctx, d.DB, id, action, "phone", time.Now())
				if err != nil {
					logf("member proposal %d %s: %v", id, option, err)
					return "分工提议", "没能处理，请回到电脑「技能与记忆 → 成员表现」里看。", false
				}
				s.WakeTeam()
				return map[string]string{"accept": "换好了", "decline": "不换"}[action], text, false
			}
			if strings.HasPrefix(option, "dlg-") {
				// 交给它定的事: only the owner, from the verified private chat.
				if rcpt, why := ownerRecipient(ctx, d.DB, reg, settings().NotifyBinding, binding); rcpt == nil {
					return "交给它定的事", "没有处理：" + why + "。请回到电脑「技能与记忆 → 交给它定的事」里处理。", false
				}
				text, err := delegateTap(ctx, d.DB, s, id, option)
				if err != nil {
					logf("delegate %d %s: %v", id, option, err)
					return "交给它定的事", "没能处理，请回到电脑「技能与记忆 → 交给它定的事」里看。", false
				}
				s.WakeTeam()
				return "交给它定的事", text, false
			}
			if strings.HasPrefix(option, "cfg-") {
				// 写回项目文件: merging into main acts only for the owner,
				// from the verified private chat.
				if rcpt, why := ownerRecipient(ctx, d.DB, reg, settings().NotifyBinding, binding); rcpt == nil {
					return "配置改动", "没有处理：" + why + "。请回到电脑「技能与记忆 → 配置」里处理。", false
				}
				var c confchange.Change
				var text string
				var err error
				switch option {
				case "cfg-ok", "cfg-no":
					c, text, err = sys.Conf.Decide(ctx, id, option == "cfg-ok", "phone")
				case "cfg-redo":
					c, text, err = sys.Conf.Redo(ctx, id, "phone")
				default:
					c, text, err = sys.Conf.Undo(ctx, id, "phone")
				}
				if err != nil {
					logf("config change %d %s: %v", id, option, err)
					return "配置改动", "没能处理，请回到电脑「技能与记忆 → 配置」里看。", false
				}
				return "配置改动 · " + c.Code, text, false
			}
			if option == "retro-ok" || option == "retro-no" {
				// 复盘: the proposals still waiting, all at once.
				title, text, err := team.RetroDecide(ctx, d.DB, id, option == "retro-ok", time.Now())
				if err != nil {
					logf("team retro %d %s: %v", id, option, err)
					return "", "没能处理，请回到电脑「技能与记忆」里看。", false
				}
				return title, text, false
			}
			if option == team.CheckEvidence {
				// 证据 ▾: read only, local.
				title, text, err := team.CheckProof(ctx, d.DB, id)
				if err != nil {
					logf("team check %d evidence: %v", id, err)
					return "", "没能读出证据，请回到电脑在团队页里看。", false
				}
				return title, text, false
			}
			if option == team.CheckToDev || option == team.CheckSkip {
				// 长期团队的汇报: 交给研发 makes a need for the project's
				// dev team (its product member starts), 先不管 notes it.
				title, text, err := team.CheckDecide(ctx, d.DB, id, option, request, s.TeamEnv)
				if err != nil {
					logf("team check %d %s: %v", id, option, err)
					return "", "没能处理，请回到电脑在团队页里看。", false
				}
				s.WakeTeam()
				return title, text, false
			}
			if o, _, ok := team.ParseDesignOption(option); ok && o == team.PhonePick && sys.Ops != nil {
				// 选做法 (17a ⑫→⑪): the butler's ask with the ways to go on.
				if tid, err := team.TeamOf(ctx, d.DB, id); err == nil {
					if env, err := s.TeamEnv(ctx, tid); err == nil {
						if n, err := team.ReadAskOf(ctx, d.DB, env, id); err != nil {
							logf("read ask %s: %v", team.Code(id), err)
						} else if n != nil && n.State == "open" {
							var name string
							_ = d.DB.QueryRowContext(ctx, "SELECT name FROM ai_team WHERE id=?", tid).Scan(&name)
							sys.Ops.Choices(ctx, scheduler.NoticeTeamButler, "管家 · 下一步怎么做", name+"\n"+n.Text, n.ID, scheduler.ButlerAsk, n.Options)
							return "管家", "做法发给你了：点一种，我再推荐谁来做。", false
						}
					}
				}
			}
			return teamPhone(ctx, d.DB, s, id, option, request, rcpt, why, post, logf)
		},
		Menu: func(ctx context.Context, key string) string {
			if key == "quota" {
				u, err := usage.Get()
				switch {
				case u != nil:
					return "**Kiro 额度**：" + u.Text() + "\n（本机直接查的，没有调用 AI）"
				case err != nil:
					return "Kiro 额度现在查不到：kiro-cli 可能没登录。"
				}
				return "Kiro 额度还在读取，请稍后再点。"
			}
			s := svcRef.Load()
			if s == nil {
				return "AgentRelay 还在启动，请稍后再点。"
			}
			text, err := s.PhoneMenu(ctx, key)
			if err != nil {
				logf("menu %s: %v", key, err)
				return ""
			}
			return text
		},
		TeamCard: func(ctx context.Context, platformID string) int64 {
			id, err := team.CardTask(ctx, d.DB, platformID)
			if err != nil {
				logf("team card: %v", err)
			}
			return id
		},
		// 暂停、继续、取消、先做、进度 replying to a team card: local, no AI.
		TeamWord: func(ctx context.Context, id int64, word, request, text string) (string, string, bool) {
			s := svcRef.Load()
			if s == nil {
				return "", "AgentRelay 还在启动，请稍后再说。", false
			}
			if rec := team.RecOfCard(id); rec > 0 {
				// A reply quoting a butler's recommendation: 「按新功能做」
				// does it in that flow.
				title, out := s.PhoneRec(ctx, rec, word, request)
				return title, out, false
			}
			if member := team.MemberOfCard(id); member > 0 {
				// A reply quoting a member's session card (手机 ⑳): a fixed
				// word acts on the task it works on, anything else is said
				// to it (插一句话). Local, no model.
				title, out := memberWord(ctx, d.DB, s, member, word, request, text, logf)
				return title, out, false
			}
			if id < 0 {
				// A reply quoting a long-term team's report: a key result
				// to add, or 撤回.
				title, out, err := team.CheckWord(ctx, d.DB, -id, text)
				if err != nil {
					logf("team check %d word: %v", -id, err)
					return "", "", false
				}
				s.WakeTeam()
				return title, out, false
			}
			var tid int64
			if err := d.DB.QueryRowContext(ctx, "SELECT team_id FROM team_task WHERE id=?", id).Scan(&tid); err != nil {
				return "", "找不到这个协作任务了。", false
			}
			env, err := s.TeamEnv(ctx, tid)
			if err != nil {
				return "", "读不到这个团队的配置，请回到电脑处理。", false
			}
			title, out, err := team.DoWord(ctx, d.DB, env, id, word, request, text)
			if err != nil {
				logf("team word %s %s: %v", team.Code(id), word, err)
				return "", "", false
			}
			if word != team.WordProgress && word != team.WordChange {
				s.WakeTeam()
			}
			return title, out, word == team.WordChange && team.ChangeCard(out)
		},
		// 进会话看、看看 App 在干嘛 (手机 ⑲㉒): a member's session card.
		TeamMember: func(ctx context.Context, id int64, option, request, said string) (string, string, int64, []string) {
			s := svcRef.Load()
			if s == nil {
				return "", "AgentRelay 还在启动，请稍后再看。", 0, nil
			}
			return memberCard(ctx, d.DB, s, id, option, said, logf)
		},
		// 技能与记忆: a new conversation session carries the global rules,
		// and those of the team whose project holds the workspace.
		Memory: func(ctx context.Context, workspace string, round int64) string {
			var tid int64
			_ = d.DB.QueryRowContext(ctx, `SELECT id FROM ai_team WHERE ?=project OR ? LIKE project || '/%' ORDER BY length(project) DESC, id LIMIT 1`, workspace, workspace).Scan(&tid)
			var parts []string
			ms, err := team.CarriedMemories(ctx, d.DB, tid, team.MemoryBudget)
			if err != nil {
				logf("memory: %v", err)
			}
			if len(ms) > 0 {
				if err := team.Receipt(ctx, d.DB, "round", round, ms); err != nil {
					logf("memory receipt: %v", err)
				}
				parts = append(parts, "以下是用户在 AgentRelay「技能与记忆」里定下、确认过的，照着做："+team.MemoryPrompt(ms))
			}
			// What earlier conversations in this folder left behind, after
			// what the owner confirmed.
			if !settings().NoAutoMemory {
				auto, err := memory.For(ctx, d.DB, workspace)
				if err != nil {
					logf("memory: %v", err)
				}
				if p := memory.Prompt(auto); p != "" {
					parts = append(parts, p)
				}
			}
			return strings.Join(parts, "\n\n")
		},
		Skill: func(ctx context.Context, word string) bool {
			projects, err := setup.SkillProjects(ctx, d.DB)
			if err != nil {
				logf("skill %s: %v", word, err)
				return false
			}
			return skills.Named(ctx, d.DB, home, projects, word)
		},
		Remember: func(ctx context.Context, text, quote string) string {
			out, err := team.Remember(ctx, d.DB, text, quote, time.Now())
			if err != nil {
				logf("remember: %v", err)
				return ""
			}
			return out
		},
		// 跟管家说一句 (v26 16a-phone): 「团队名：…」.
		Butler: func(ctx context.Context, text, request string) (string, string, bool) {
			s := svcRef.Load()
			if s == nil {
				return "", "", false
			}
			return s.PhoneSay(ctx, text, request)
		},
		WorkSiteCodeWanted: func(text string) bool { return sys.WT != nil && sys.WT.CodeWanted(text) },
		WorkSiteCode:       func(_ context.Context, text string) string { return sys.WT.AnswerCode(text) },
		PushProxy:          &pushproxy.Proxy{Store: store}, Sessions: sys.Sessions, Attachments: att,
		AppData: appData, KiroHome: filepath.Join(appData, "kiro-home"), KiroIDEHome: filepath.Join(appData, "kiro-home-ide"), AppBundle: bundle, Home: home, User: userName, TmpDir: tmp, Lang: settings().Lang, Git: sys.Git,
		Proxy:      proxy,
		ProxyState: proxyWatch.State,
		WorkSites:  func() *policy.WorkSites { return sys.workSitesPolicy(appData, home, bundle) },
		Egress:     sys.wtEgress,
		// /status shows the daily status's facts (ops is built after the
		// scheduler, before anything runs).
		ModelName: sys.Models.Name,
		StatusLines: func(ctx context.Context) string {
			if sys.Ops == nil {
				return ""
			}
			return sys.Ops.StatusLines(ctx)
		},
		SetProxyFallback: func(ctx context.Context, model string) error {
			s := svcRef.Load()
			if s == nil {
				return errors.New("app: setup service not ready")
			}
			return s.SetProxyFallback(ctx, model)
		},
		Quota: quota,
		AddWorkspace: func(ctx context.Context, exec task.Executor, query string) (int64, error) {
			s := svcRef.Load()
			if s == nil {
				return 0, errors.New("app: setup service not ready")
			}
			return s.FolderForChat(ctx, string(exec), query)
		},
		TickInterval: a.TickInterval,
		Options: func() scheduler.Options {
			st := settings()
			return scheduler.Options{NoHandoff: st.NoHandoff, AutoModel: !st.NoAutoModel, AllowedModels: st.ModelsAllowed, MaxRuns: st.Parallel(), FullAccess: st.FullAccess, Loose: !st.Strict, LooseAllow: st.Allow,
				ProxyFallback: st.ProxyFallback}
		},
		Logf: logf})
	if err != nil {
		return nil, err
	}
	sched := sys.Scheduler
	if kiroEx != nil {
		codexEx.unjudged = sched.Unjudged
	}
	// 从对话里自动记: read by the conversation's own assistant.
	asker := &memoryAsk{kiro: kiroEx, codex: codexEx, claude: claudeEx, settings: settings, dataDir: appData,
		env: func(ctx context.Context) executor.Env {
			env := threads.env(ctx)
			env.DataDir = appData
			return env
		}}
	sys.Memory = &memory.Worker{DB: d.DB, Ask: asker.ask,
		Folder: func(ctx context.Context, id int64) (string, string, error) {
			w, err := store.Workspace(ctx, id)
			return w.RealPath, w.LoginPath, err
		},
		On: func() bool { return !settings().NoAutoMemory }, Secrets: sys.secrets, Logf: logf}

	var gui setup.GUI = &guiBridge{q: d.GUI}
	if _, inBundle := AppBundle(d.Executable); !inBundle {
		// Script mode: no window process will ever answer, so the setup page
		// takes folders typed in and uses the LaunchAgent the script wrote.
		gui = scriptGUI()
	}
	if sys.Dev != nil {
		gui = sys.Dev.GUI()
	}
	verifier := a.Verifier
	if verifier == nil {
		v := &runcheck.Verifier{Guard: d.Guard, Logf: logf}
		if ex, ok := execs.Get(custom.ID); ok {
			v.Custom = ex
		}
		verifier = v
	}
	var providers []setup.ChannelProvider
	for _, ch := range sys.Channels {
		if ch.Setup != nil {
			providers = append(providers, ch.Setup)
		}
	}
	// 写回项目文件: AgentRelay commits a project's configuration itself and
	// merges it through a pull request (gh), by the team's gate.
	sys.Conf = &confchange.Service{DB: d.DB, Git: sys.Git, LoginPath: func() string { return settings().LoginPath },
		Proxy: func() []string { return proxy(context.Background()).Vars() }, Logf: logf,
		Notify: func(ctx context.Context, c confchange.Change) {
			if sys.Ops == nil {
				return
			}
			title, body, n := configCard(c)
			sys.Ops.Titled(ctx, scheduler.NoticeConfig, title, body, body, c.ID, n)
		}}
	sys.Conf.Recover(context.Background())
	// 进化: the generations of AgentRelay itself; upgrading and going back
	// run in a detached script.
	sys.Evolve = &evolve.Service{DB: d.DB, DataDir: appData, Version: d.Version, Logf: logf,
		Path: func() string { return settings().LoginPath },
		Repo: func(ctx context.Context) string {
			if t, _, err := team.EvoTeam(ctx, d.DB); err == nil && t != nil {
				return t.Project
			}
			return ""
		},
		Notify: func(ctx context.Context, e evolve.Event) {
			if sys.Ops == nil {
				return
			}
			title, body := evolve.EventText(e)
			n := 1
			if e.State == "failed" {
				n = 2
			} else if e.Kind == "auto_rollback" {
				n = 3
			}
			sys.Ops.Titled(ctx, scheduler.NoticeEvoEvent, title, body, body, e.ID, n)
		},
		NotifyCandidate: func(ctx context.Context, c evolve.Candidate) {
			if sys.Ops == nil {
				return
			}
			title, body, n := evolve.CandidateText(c)
			sys.Ops.Titled(ctx, scheduler.NoticeEvoUpgrade, title, body, body, c.ID, n)
		}}

	sys.Setup, err = setup.New(setup.Config{DB: d.DB, Tasks: store, DataDir: appData, Home: home, User: userName, TmpDir: tmp,
		Models: &setup.Models{Store: sys.Models, HTTP: modelHTTP, Monitor: sys.Monitor},
		Conf:   sys.Conf, Evolve: sys.Evolve, Quota: credits,
		PlanNow: func() string {
			if sys.TeamRun == nil {
				return "AgentRelay 还在启动，请稍后再点。"
			}
			return sys.TeamRun.PlanNow()
		},
		Version: d.Version, Executable: d.Executable, Who: ownerAndComputer,
		Proxy: netproxy.System,
		GUI:   gui, Secrets: secrets, Channels: providers, Verifier: verifier,
		ListModels: threads.toolModels,
		IDELogin:   setup.KiroIDELogin(syncer),
		Usage:      usage.Get,
		Hooks:      hookFiles{idesessions.Hooks{DB: d.DB, Executable: d.Executable, Global: ideHook(home)}},
		WT:         sys.WT,
		LineResumed: func(_ context.Context, r task.Resumed) {
			sys.Memory.Reset()
			sched.StartRuns(r.Runs)
		},
		MemoryPaused: sys.Memory.Paused,
		Logf:         logf})
	if err != nil {
		return nil, err
	}
	svcRef.Store(sys.Setup)
	sys.closers = append(sys.closers, func() { sys.Setup.Close() })
	// 需求 84: the global rules go to ~/.kiro/steering too, after each change.
	syncRules := func(ctx context.Context) {
		if st, err := setup.SyncGlobalRules(ctx, d.DB, home); err != nil {
			logf("app: write global rules: %v", err)
		} else if st == kiroconf.SyncTaken {
			logf("app: global rules: ~/.kiro/steering/%s is the owner's own file; left alone", kiroconf.RulesFile)
		}
	}
	team.OnMemoryChange(syncRules)
	// 交给它定的事: a decision made for the owner, or a proposal: a card.
	team.OnDelegate(func(ctx context.Context, c team.DelegateCard) {
		if sys.Ops == nil {
			return
		}
		title, body, number, count := delegateCard(c)
		sys.Ops.Titled(ctx, scheduler.NoticeDelegate, title, body, body, number, count)
	})
	sys.closers = append(sys.closers, func() { team.OnDelegate(nil) })
	// 分工提议: a card with 换成 <tool> and 不换.
	team.OnMemberProposal(func(ctx context.Context, p team.MemberProposal) {
		if sys.Ops == nil {
			return
		}
		body := team.ProposalText(p)
		sys.Ops.Titled(ctx, scheduler.NoticeMember, "分工提议", body, body, p.ID, map[string]int{"kiro": 1, "codex": 2, "claude": 3}[p.To])
	})
	sys.closers = append(sys.closers, func() { team.OnMemberProposal(nil) })
	sys.closers = append(sys.closers, func() { team.OnMemoryChange(nil) })
	syncRules(context.Background())
	pageOpt := setup.ServerOptions{}
	if a.Dev {
		pageOpt.Addr = a.PageAddr
	}
	if sys.Page, err = setup.Listen(sys.Setup, pageOpt); err != nil {
		return nil, err
	}
	sys.closers = append(sys.closers, func() { sys.Page.Close() })

	// Restart recovery before any event is received (design「重启恢复」).
	ctx := context.Background()
	if sys.Recovery, err = sched.Recover(ctx); err != nil {
		return nil, fmt.Errorf("app: recovery: %w", err)
	}
	logf("app: recovered: %d requeued, %d not done, %d reaped, %d started", sys.Recovery.Requeued, sys.Recovery.NotDone,
		sys.Recovery.Reaped, sys.Recovery.Started)
	if settings().IDEPush {
		// The app may have moved: rewrite hook commands that are not right.
		// Folder files from before become the one in ~/.kiro/hooks.
		if err := (idesessions.Hooks{DB: d.DB, Executable: d.Executable, Global: ideHook(home)}).Refresh(ctx); err != nil {
			logf("app: refresh hook files: %v", err)
		}
	}
	sys.Ops, err = ops.New(ops.Config{DB: d.DB, Store: store, Lines: sched, Notifier: sys.Notifier,
		Settings: func() ops.Settings {
			st := settings()
			return ops.Settings{NotifyBinding: st.NotifyBinding, DailyStatus: st.DailyStatus, DailyHour: st.Daily(), Quiet: st.Quiet}
		},
		Usage: usage.Get,
		Facts: func(ctx context.Context) ops.Facts {
			f := statusFacts(ctx, d.DB, settings())
			f.WorkSites = sys.WT.StatusLine()
			for _, st := range sys.Monitor.States() {
				f.Models = append(f.Models, st.Name+" · "+st.Text())
			}
			return f
		},
		Probe:         ops.Prober{GitPath: sys.Git, Path: settings().LoginPath, Home: home},
		ProxyState:    proxyWatch.State,
		ProxyFallback: func() string { return settings().ProxyFallback },
		FallbackModels: func(ctx context.Context) []string {
			if s := svcRef.Load(); s != nil {
				return s.DirectModels(ctx)
			}
			return nil
		},
		Requeued: sys.Recovery.Requeued, Logf: logf})
	if err != nil {
		return nil, err
	}
	sys.Setup.SetConsole(console{Scheduler: sched, ops: sys.Ops, checkup: &checkup{sys: sys, home: home}})
	if sys.Sessions != nil {
		sys.Setup.SetIDE(sys.Sessions)
	}
	sched.SetTeams(sys.Setup) // 对话 proposes big jobs to these teams

	// The AI team's own runner: the team's permissions, model and budget,
	// never the owner's 完全权限 or the automatic model choice.
	setupSvc := sys.Setup
	sys.postProduct = func(ctx context.Context, c team.Card) {
		for _, c := range shareProduct(ctx, d.DB, setupSvc, reg, settings().NotifyBinding, c, logf) {
			n := c.Version * scheduler.TeamDesignStep
			if c.Kind == "resend" {
				sys.Ops.Titled(ctx, scheduler.NoticeTeamResend, c.Title, c.Plain, c.Body, c.Task, n+c.File)
				continue
			}
			if c.Manual {
				n |= scheduler.TeamManual
			}
			if c.NoPass {
				n |= scheduler.TeamNoPass
			}
			if c.Solo {
				n |= scheduler.TeamSolo
			}
			if c.Read {
				n |= scheduler.TeamRead
			}
			if sys.Ops.Titled(ctx, scheduler.NoticeTeamProduct, c.Title, c.Plain, c.Body, c.Task, n) && c.Step != 0 {
				// Posted: a restart does not post it again.
				_ = team.CardPosted(context.WithoutCancel(ctx), d.DB, c.Step, "product")
			}
		}
	}
	// The folders' PATH follows the owner's shell (~/.zshrc too) from this
	// start on; it runs in the background, the first runs may still use
	// the PATH recorded before.
	go setupSvc.RefreshLoginShell(context.WithoutCancel(ctx))
	evoCtx, evoStop := context.WithCancel(context.Background())
	sys.closers = append(sys.closers, evoStop)
	trc := teamrun.Config{DB: d.DB, Executors: execs, Env: setupSvc.TeamEnv, KiroSession: setupSvc.KiroSession, OwnFolder: setupSvc.OwnFolder, Models: setupSvc.ButlerModels,
		ModelReady: func(id string) (string, bool) {
			st, err := sys.Models.Load()
			if err != nil {
				return "", false
			}
			m, ok := st.Model(id)
			if !ok {
				return "", false
			}
			return m.Name, sys.Models.Complete(m)
		},
		Home: home, User: userName, TmpDir: tmp, Lang: settings().Lang, AppData: appData, AppBundle: bundle, Proxy: proxy,
		Notice:   func(ctx context.Context, text string) { sys.Ops.Notice(ctx, scheduler.NoticeTeam, text) },
		Progress: func(ctx context.Context, text string) { sys.Ops.Notice(ctx, scheduler.NoticeTeamProgress, text) },
		// 插一句话 read (手机 ㉑): a member's card, a reply says more to it.
		AsideRead: func(ctx context.Context, member int64, title, text string) {
			sys.Ops.Titled(ctx, scheduler.NoticeTeamMember, title, text, text, member, 0)
		},
		// 长期团队的汇报: a card at once when it is over the line (at night
		// too when the team says so); at night the others wait for the
		// morning as progress text.
		Quota: credits,
		// 进化: the week's improvement plan.
		Evo: func(ctx context.Context, p team.EvoPlan) {
			waiting := 0
			for _, it := range p.Items {
				if it.State == "proposed" {
					waiting = 1
				}
			}
			body := team.EvoPlanText(p)
			sys.Ops.Titled(ctx, scheduler.NoticeEvoPlan, "下一代要改的 · 本周", body, body, p.ID, waiting)
		},
		Retro: func(ctx context.Context, r team.Retro) {
			waiting := 0
			for _, m := range r.Proposed {
				if m.State == "proposed" {
					waiting++
				}
			}
			body := team.RetroText(r)
			if waiting > 0 {
				body += "\n「全部采纳」只认这次复盘的提议；要一条条挑，回电脑「技能与记忆」。"
			}
			sys.Ops.Titled(ctx, scheduler.NoticeTeamRetro, "复盘 · "+r.Title, body, body, r.ID, waiting)
		},
		Check: func(ctx context.Context, c team.CheckCard) {
			if sys.Ops.Quiet() && !(c.Over && c.Night) {
				sys.Ops.Notice(ctx, scheduler.NoticeTeamProgress, c.Title+"\n"+c.Text)
				return
			}
			n := 0
			if c.Over {
				n |= scheduler.TeamCheckOver
			}
			if c.Advice {
				n |= scheduler.TeamCheckAdvice
			}
			if c.Decided {
				n |= scheduler.TeamCheckDecided
			}
			body := c.Text + "\n长按这张卡片回复，可以让它多盯一个数，比如「支付失败率超过 1% 就告诉我」。"
			sys.Ops.Titled(ctx, scheduler.NoticeTeamCheck, c.Title, body, body, c.ID, n)
		},
		Result: func(ctx context.Context, c team.Card) {
			if c.Kind == "design" {
				n := c.Version * scheduler.TeamDesignStep
				if c.Manual {
					n |= scheduler.TeamManual
				}
				if c.Question {
					n |= scheduler.TeamQuestion
				}
				if c.Plan {
					n |= scheduler.TeamPlan
				}
				sys.Ops.Titled(ctx, scheduler.NoticeTeamDesign, c.Title, c.Plain, c.Body, c.Task, n)
				return
			}
			if c.Kind == "release" {
				// A release card: release << 32 | digest's first 7 hex
				// digits << 4 | blocked 8 | variant. Recorded before (team
				// runner), marked posted here.
				var d7 int64
				if len(c.Digest) >= 7 {
					d7, _ = strconv.ParseInt(c.Digest[:7], 16, 64)
				}
				n := int(c.Release<<32 | d7<<4 | int64(c.Variant))
				if c.NoPass {
					n |= 8
				}
				if sys.Ops.Titled(ctx, scheduler.NoticeTeamRelease, c.Title, c.Plain, c.Body, c.Task, n) && c.Code != "" {
					team.ReleaseCardPosted(context.WithoutCancel(ctx), d.DB, c.Release, c.Code)
				}
				return
			}
			if c.Kind == "assess" {
				// A test loop's result card: the check step names its
				// buttons; marked once posted.
				n := int(c.Step)*scheduler.TeamAssessStep + c.Variant + c.Options*8
				if sys.Ops.Titled(ctx, scheduler.NoticeTeamAssess, c.Title, c.Plain, c.Body, c.Task, n) {
					_ = team.CardPosted(context.WithoutCancel(ctx), d.DB, c.Step, "assess")
				}
				return
			}
			if c.Kind == "product" {
				// The version's files go first, each its delivered
				// original, to the owner's verified private chat; then the
				// card saying what arrived; then a 重新发送原件 card per file
				// that did not. Uploads may take a while: not on the
				// runner's goroutine. No AI.
				go sys.postProduct(ctx, c)
				return
			}
			sys.Ops.Titled(ctx, scheduler.NoticeTeamResult, c.Title, c.Plain, c.Body, c.Task, teamResultCount(c))
		}, Logf: logf,
		// 先给一个团队试用一天: the team on trial is the trial process's.
		Scope: sys.Evolve.Scope,
		// 团队管家 (v26 16a): what it did goes as progress (held at night,
		// in the morning's report); what it asks, a card with its options;
		// a recommendation asked from the phone, its card.
		Quiet: func() bool { return sys.Ops != nil && sys.Ops.Quiet() },
		ButlerNote: func(ctx context.Context, n team.BNote) {
			if sys.Ops == nil {
				return
			}
			var name string
			_ = d.DB.QueryRowContext(ctx, "SELECT name FROM ai_team WHERE id=?", n.Team).Scan(&name)
			switch n.Kind {
			case "done":
				sys.Ops.Notice(ctx, scheduler.NoticeTeamProgress, "管家 · 替你处理了\n"+name+"\n✓ "+n.Text+"\n这类事照规矩办，不花额度。")
			case "ask":
				sys.Ops.Choices(ctx, scheduler.NoticeTeamButler, "管家 · 要你定", name+"\n"+n.Text, n.ID, scheduler.ButlerAsk, n.Options)
			case "qa":
				body := "问：" + n.Text + "\n" + n.Answer
				sys.Ops.Choices(ctx, scheduler.NoticeTeamButler, "管家 · "+name, body, 0, scheduler.ButlerSaid, nil)
			}
		},
		ButlerRec: func(ctx context.Context, r team.Rec) {
			if sys.Ops == nil {
				return
			}
			var name string
			_ = d.DB.QueryRowContext(ctx, "SELECT name FROM ai_team WHERE id=?", r.Team).Scan(&name)
			p, err := team.PlanFor(ctx, d.DB, r, "")
			if err != nil {
				logf("butler rec %d: %v", r.ID, err)
				return
			}
			if p.Flow == team.FlowAnswer {
				// 管家直接答 (17a ⑩): the summary (在电脑上看表); its ways
				// to go on a card of their own (⑪), chosen with a tap.
				sys.Ops.Choices(ctx, scheduler.NoticeTeamButler, "管家 · 直接答你", team.RecText(name, r, p), r.ID, scheduler.ButlerSaid, nil)
				if n, err := team.AnswerAsk(ctx, d.DB, r); err != nil {
					logf("butler answer ask %d: %v", r.ID, err)
				} else if n != nil {
					sys.Ops.Choices(ctx, scheduler.NoticeTeamButler, "管家 · 下一步怎么做", name+"\n"+n.Text, n.ID, scheduler.ButlerAsk, n.Options)
				}
				return
			}
			ok := "就这么办"
			var hire []string
			for _, m := range p.Members {
				if m.Hire {
					hire = append(hire, map[string]string{"product": "产品", "dev": "研发", "qa": "验收", "research": "调研"}[m.Role])
				}
			}
			if len(hire) > 0 {
				ok = "招" + strings.Join(hire, "、") + "，开始"
			}
			sys.Ops.Choices(ctx, scheduler.NoticeTeamButler, "管家 · 按这件事推荐的", team.RecText(name, r, p), r.ID, scheduler.ButlerRec, []string{ok})
		}}
	posts := TeamPosts{Notice: trc.Notice, Progress: trc.Progress, Result: trc.Result, Check: trc.Check, Retro: trc.Retro}
	sys.TeamRun = teamrun.New(trc)
	sys.closers = append(sys.closers, sys.TeamRun.Close)
	if err := sys.TeamRun.Start(ctx); err != nil {
		return nil, fmt.Errorf("app: team runner: %w", err)
	}
	setupSvc.SetTeamRunner(trialAware{TeamRunner: sys.TeamRun, ev: sys.Evolve, logf: logf})
	sys.Evolve.Adopt = sys.TeamRun.Adopt
	sys.Evolve.NotifyPilot = func(ctx context.Context, p evolve.Pilot, kind int) {
		if sys.Ops == nil {
			return
		}
		title, body := evolve.PilotText(p, kind)
		sys.Ops.Titled(ctx, scheduler.NoticeEvoPilot, title, body, body, p.ID, kind)
	}
	// What the trial process has for the owner, posted from here.
	go func() {
		t := time.NewTicker(5 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-evoCtx.Done():
				return
			case <-t.C:
			}
			DrainPilot(evoCtx, d.DB, posts, logf)
		}
	}()
	// 进化: this generation recorded; the upgrades and goings back under way
	// settled and told; every 5 minutes, going back by itself when failures
	// clearly went up right after an upgrade, and 「下一代可以升级了」 when an
	// improvement handed over is done.
	if err := sys.Evolve.Start(ctx); err != nil {
		logf("app: evolve: %v", err)
	}
	// 回放评测: the exams the records can still give (needs done before
	// retros, or cancelled); a next generation built from main when an
	// improvement handed over is done, replayed (in its own goroutine: the
	// judging is a member's turn) before the owner is asked to upgrade.
	var replaying atomic.Bool
	evoPass := func() {
		if _, err := team.SaveExams(evoCtx, d.DB, time.Now()); err != nil {
			logf("app: exams: %v", err)
		}
		if _, err := team.EvoDone(evoCtx, d.DB); err != nil {
			logf("app: evolve done: %v", err)
		}
		if _, err := sys.Evolve.Build(evoCtx); err != nil {
			logf("app: next generation: %v", err)
		}
		built, err := sys.Evolve.Poll(evoCtx)
		if err != nil {
			logf("app: next generation: %v", err)
		}
		if len(built) == 0 || sys.TeamRun == nil || !replaying.CompareAndSwap(false, true) {
			return
		}
		go func() {
			defer replaying.Store(false)
			_, limit := credits()
			for _, c := range built {
				if err := sys.Evolve.Replay(evoCtx, c, sys.TeamRun.JudgeReplay, limit); err != nil {
					logf("app: replay %d: %v", c.ID, err)
				}
			}
		}()
	}
	go func() {
		evoPass()
		tick := time.NewTicker(5 * time.Minute)
		defer tick.Stop()
		for {
			select {
			case <-evoCtx.Done():
				return
			case <-tick.C:
			}
			if err := sys.Evolve.Check(evoCtx); err != nil {
				logf("app: evolve check: %v", err)
			}
			evoPass()
		}
	}()
	return sys, nil
}

// console is setup.ConsoleBackend: the scheduler's decisions and stops,
// ops's notification chat; and setup.ConsoleDoctor, the health check.
type console struct {
	*scheduler.Scheduler
	ops     *ops.Ops
	checkup *checkup
}

func (c console) Doctor(ctx context.Context) []doctor.Finding { return c.checkup.Doctor(ctx) }
func (c console) Health(ctx context.Context) []doctor.Finding { return c.checkup.Health(ctx) }
func (c console) RecheckHealth(ctx context.Context)           { c.checkup.RecheckHealth(ctx) }

func (c console) Notice(ctx context.Context, kind, text string) bool {
	return c.ops.Notice(ctx, kind, text)
}

// owner returns the owner's home directory, user name and the real path
// of the temporary directory.
func (a Assembly) owner() (home, name, tmp string, err error) {
	home, name = a.Home, a.User
	if home == "" {
		if home, err = os.UserHomeDir(); err != nil {
			return "", "", "", fmt.Errorf("app: home directory: %w", err)
		}
	}
	if name == "" {
		name = os.Getenv("USER")
	}
	if name == "" {
		if u, err := user.Current(); err == nil {
			name = u.Username
		}
	}
	if tmp, err = filepath.EvalSymlinks(os.TempDir()); err != nil {
		return "", "", "", fmt.Errorf("app: temporary directory: %w", err)
	}
	return home, name, tmp, nil
}

// secrets are the raw app secrets to hide in everything sent.
func (sys *System) secrets() []string {
	var out []string
	for _, ch := range sys.Channels {
		if ch.Secrets != nil {
			out = append(out, ch.Secrets()...)
		}
	}
	if sys.Models != nil {
		out = append(out, sys.Models.Keys()...)
	}
	return out
}

// close releases what build made, in reverse.
func (sys *System) close() {
	for i := len(sys.closers) - 1; i >= 0; i-- {
		sys.closers[i]()
	}
	sys.closers = nil
}

// components are the parts app.Run starts and stops.
func (sys *System) components() Components {
	return Components{
		Scheduler: schedulerPart{sys},
		Channels:  &channelsPart{sys: sys},
		Setup:     setupPart{sys},
		Ops:       sys.Ops,
		IDENotify: sys.Sessions.IDENotify,
		WT:        sys.wtCommand,
	}
}

// wtCommand runs one `agentrelay wt` command from control.sock.
func (sys *System) wtCommand(ctx context.Context, raw json.RawMessage, peer control.Peer) (json.RawMessage, error) {
	var req wt.Request
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, errors.New("wt 命令看不懂")
	}
	return json.Marshal(sys.WT.Do(ctx, req, wt.Caller{Phone: peer.Task, PID: peer.PID}))
}

// scriptGUI is the setup GUI of an install without AgentRelay.app.
func scriptGUI() setup.GUI {
	home, _ := os.UserHomeDir()
	uid := os.Getuid()
	return setup.HeadlessGUI{
		PlistWritten: func() bool {
			_, err := os.Stat(launchd.PlistPath(home))
			return err == nil
		},
		Loaded: func(ctx context.Context) bool {
			_, ok, err := launchd.Lookup(ctx, launchd.Exec, uid)
			return err == nil && ok
		},
	}
}

// ideHook is the IDE push's hook file: ~/.kiro/hooks, which Kiro IDE loads
// for every workspace.
func ideHook(home string) string {
	return filepath.Join(home, ".kiro", "hooks", idesessions.HookName+".json")
}

// teamPhone answers a button of an AI team result card for task id; rcpt
// (why when nil) is where 重新发送原件 may send.
func teamPhone(ctx context.Context, db *sql.DB, s *setup.Service, id int64, option, request string, rcpt *team.Recipient, why string, post func(context.Context, team.Card), logf func(string, ...any)) (string, string, bool) {
	tid, err := team.TeamOf(ctx, db, id)
	if err != nil {
		return "", "找不到协作任务 " + team.Code(id) + "，它可能已经被删除了。", false
	}
	env, err := s.TeamEnv(ctx, tid)
	if err != nil {
		return "", "找不到 " + team.Code(id) + " 所在的团队，它可能已经被删除了。", false
	}
	env.Phone, env.PhoneWhy = rcpt, why
	env.Post = post // a release's confirm card
	title, text, more, err := team.PhoneAction(ctx, db, env, id, option, request)
	if o, _, ok := team.ParseDesignOption(option); ok && (o == team.PhoneApprove || o == team.PhonePass) && err == nil || (team.LoopOption(option) || team.ReleaseWakes(option)) && err == nil ||
		strings.HasPrefix(option, "w-") && option != "w-progress" && option != "w-watch" && err == nil {
		s.WakeTeam() // an approval may have made a develop step ready
	}
	if err != nil {
		var bad team.Invalid
		if errors.As(err, &bad) {
			return "", string(bad), false
		}
		logf("app: team button %s %s: %v", team.Code(id), option, err)
		return "", "没能读到 " + team.Code(id) + " 的结果，请回到电脑在「AI 团队 → 协作任务」里看。", false
	}
	return title, text, more
}

// memberCard answers 进会话看 (w-watch: id is a task), the buttons of a
// member's session card (m-…: id is the member) and 看看 X (look: said is
// the name, "" for all): the member's session card, or the members to
// choose from. Read only.
func memberCard(ctx context.Context, db *sql.DB, s *setup.Service, id int64, option, said string, logf func(string, ...any)) (string, string, int64, []string) {
	member := id
	switch option {
	case "m-ok":
		return "好", "好的。", 0, nil
	case "w-watch":
		m, err := team.MemberOfTask(ctx, db, id)
		if err != nil || m == 0 {
			return "", team.Code(id) + " 现在没有成员在做。", 0, nil
		}
		member = m
	case "look":
		m, list, err := team.FindMember(ctx, db, said)
		if err != nil {
			logf("app: team look %q: %v", said, err)
			return "", "现在读不到团队成员，请回到电脑看。", 0, nil
		}
		if m == nil {
			if len(list) == 0 {
				return "团队成员", "还没有 AI 团队成员。回到电脑在「AI 团队」里建一个团队。", 0, nil
			}
			var b strings.Builder
			if said != "" {
				fmt.Fprintf(&b, "没认出「%s」是谁，选一位：\n", said)
			}
			var choices []string
			for _, x := range list {
				fmt.Fprintf(&b, "**%s** · %s · %s · %s\n", x.Name, x.Team, x.Tool, x.State)
				choices = append(choices, fmt.Sprintf("%d:%s", x.ID, x.Name))
			}
			return "团队成员", strings.TrimRight(b.String(), "\n"), 0, choices
		}
		member = m.ID
	}
	title, text, _, err := s.MemberPhone(ctx, member, option == "m-full")
	if err != nil {
		logf("app: member card %d: %v", member, err)
		return "", "找不到这位成员了，它可能已经被请走。", 0, nil
	}
	return title, text, member, nil
}

// memberWord is a reply quoting a member's session card: a fixed word on
// the task it works on, anything else said to it (插一句话).
func memberWord(ctx context.Context, db *sql.DB, s *setup.Service, member int64, word, request, text string, logf func(string, ...any)) (string, string) {
	var name string
	_ = db.QueryRowContext(ctx, "SELECT name FROM team_member WHERE id=?", member).Scan(&name)
	if word != "aside" {
		var task, tid int64
		if err := db.QueryRowContext(ctx, "SELECT r.task_id,t.team_id FROM team_run r JOIN team_task t ON t.id=r.task_id WHERE r.member_id=? ORDER BY r.id DESC LIMIT 1", member).Scan(&task, &tid); err != nil {
			return name + " 的会话", name + " 手上没有活，这句没有可以办的。"
		}
		env, err := s.TeamEnv(ctx, tid)
		if err != nil {
			return "", "读不到这个团队的配置，请回到电脑处理。"
		}
		title, out, err := team.DoWord(ctx, db, env, task, word, request, text)
		if err != nil {
			logf("team member word %d %s: %v", member, word, err)
			return "", ""
		}
		if word != team.WordProgress {
			s.WakeTeam()
		}
		return title, out
	}
	key := "phone-" + team.Digest([]byte(request))[:40]
	if err := team.AddAside(ctx, db, member, text, key, time.Now()); err != nil {
		var bad team.Invalid
		if errors.As(err, &bad) {
			return name + " 的会话", string(bad)
		}
		logf("team aside %d: %v", member, err)
		return "", ""
	}
	_, _, running, _ := s.MemberPhone(ctx, member, false)
	return "插给 " + name + " 的话", team.AsideSaid(running)
}

// teamResultCount is the Count of an AI team result card's notice: whether
// checks are missing and how the card is coloured (scheduler.Team*).
func teamResultCount(c team.Card) int {
	n := 0
	if c.Gaps {
		n |= scheduler.TeamGaps
	}
	switch c.Level {
	case team.LevelCaution:
		n |= scheduler.TeamCaution
	case team.LevelProblem:
		n |= scheduler.TeamProblem
	}
	return n
}

// ownerAndComputer are the owner's full name (the macOS account's, "" when
// it has none) and this Mac's name, for the console's greeting.
func ownerAndComputer() (string, string) {
	owner := ""
	if u, err := user.Current(); err == nil {
		owner = strings.TrimSpace(u.Name)
	}
	return owner, machine.ComputerName()
}

// configCard is a write-back's phone card (手机 ㉓～㉖): its title, text and
// buttons (scheduler.Config*).
func configCard(c confchange.Change) (string, string, int) {
	lines := []string{c.Team + " · " + c.Code, "**" + c.Shown + "**"}
	what := fmt.Sprintf("加了 %d 行、删了 %d 行", c.Added, c.Removed)
	if c.Remove {
		what = "删掉这个文件"
	}
	var diff []string
	for _, l := range c.Diff {
		if (l.Op == "+" || l.Op == "-") && len(diff) < 6 {
			diff = append(diff, l.Op+" "+l.Text)
		}
	}
	switch c.State {
	case confchange.Waiting:
		lines = append(lines, "**改动**："+what+" · 只动这个文件", "**核对**：和你写的一字不差", "```\n"+strings.Join(diff, "\n")+"\n```",
			"只合进 "+c.BaseName+"，不打包、不部署。批准只用这一次。")
		return "配置改动等你批准", strings.Join(lines, "\n"), scheduler.ConfigWaiting
	case confchange.Merged:
		lines = append(lines, "**改动**："+what, "**PR**："+c.PR)
		if c.Auto {
			lines = append(lines, "团队的「合进 main 前问我」关着，AgentRelay 自动合进 "+c.BaseName+"。", "```\n"+strings.Join(diff, "\n")+"\n```",
				"「撤回」会再提交一次，把它改回去，同样按开关走。")
			return "配置改动自动合进 " + c.BaseName + " 了", strings.Join(lines, "\n"), scheduler.ConfigUndo
		}
		lines = append(lines, "之后在这个项目里干活的 Kiro、Codex 会话都读到新的。")
		return "已合进 " + c.BaseName, strings.Join(lines, "\n"), 0
	}
	lines = append(lines, "**卡在**："+c.Problem, "没有合进 "+c.BaseName+"。可以按最新的 "+c.BaseName+" 再提交一次，或者先不管。")
	return "配置改动没合进去，停下了", strings.Join(lines, "\n"), scheduler.ConfigFailed
}

// delegateCard is a phone card of 交给它定的事 (手机 ㉗㉘): its title, text,
// number and buttons (scheduler.Delegate*).
func delegateCard(c team.DelegateCard) (string, string, int64, int) {
	if p := c.Proposal; p != nil {
		body := p.Team + " · 产品成员的问题\n**" + p.Why + "**\n以后每个问题都有推荐时，就按推荐选，选完告诉你、你可以改选。有一个没推荐就照样问你。"
		return "要不要交给它定？", body, p.ID, scheduler.DelegateProposal
	}
	u := c.Use
	lines := []string{u.Team + " · " + u.Code + " · 产品成员问的"}
	for i, q := range u.Questions {
		lines = append(lines, "**"+q.Q+"**")
		chosen := ""
		for _, a := range u.Answers {
			if a.Q == q.Q {
				chosen = a.A
			}
		}
		for j, o := range q.Options {
			mark := "　"
			if o.Label == chosen {
				mark = "✓"
			}
			line := fmt.Sprintf("%s %c · %s", mark, 'A'+j, o.Label)
			if o.Recommended {
				line += "（推荐）"
			}
			lines = append(lines, line)
		}
		if i == 0 && len(u.Questions) > 1 {
			continue
		}
	}
	lines = append(lines, "按你的习惯选了打 ✓ 的，产品成员接着做。你交给它定的：有推荐就按推荐选。")
	if len(u.Questions) != 1 || len(u.Questions[0].Options) > 4 {
		lines = append(lines, "要改选，回电脑「技能与记忆 → 交给它定的事」。")
		return "替你定了 · 按你的习惯", strings.Join(lines, "\n"), u.ID, scheduler.DelegateMulti
	}
	chosen := 0
	for j, o := range u.Questions[0].Options {
		if len(u.Answers) > 0 && o.Label == u.Answers[0].A {
			chosen = j
		}
	}
	return "替你定了 · 按你的习惯", strings.Join(lines, "\n"), u.ID, scheduler.DelegateUse + 10*len(u.Questions[0].Options) + 100*chosen
}

// delegateTap carries out a button of a 交给它定的事 card.
func delegateTap(ctx context.Context, db *sql.DB, s *setup.Service, id int64, option string) (string, error) {
	now := time.Now()
	switch option {
	case "dlg-ok":
		return team.DecideDelegation(ctx, db, id, "accept", "phone", now)
	case "dlg-no":
		return team.DecideDelegation(ctx, db, id, "decline", "phone", now)
	case "dlg-back":
		return team.RevokeByWord(ctx, db, id, now)
	}
	var qi, oi int
	if _, err := fmt.Sscanf(option, "dlg-re-%d-%d", &qi, &oi); err != nil {
		return "这个按钮现在用不了，请回到电脑处理。", nil
	}
	u, err := team.UseOf(ctx, db, id)
	if err != nil {
		return "找不到这一次了。", nil
	}
	if qi >= len(u.Questions) || oi >= len(u.Questions[qi].Options) {
		return "这个按钮现在用不了，请回到电脑处理。", nil
	}
	env, err := s.TeamEnv(ctx, u.TeamID)
	if err != nil {
		return "读不到这个团队的配置，请回到电脑处理。", nil
	}
	return team.Rechoose(ctx, db, env, id, map[string]string{u.Questions[qi].Q: u.Questions[qi].Options[oi].Label}, "phone")
}

// evoTap carries out a button of a 进化 card.
func evoTap(ctx context.Context, db *sql.DB, s *setup.Service, ev *evolve.Service, id int64, option string, quota func() (float64, float64)) (string, error) {
	switch option {
	case "evo-pick":
		return "好，回电脑「进化」里一条条挑。", nil
	case "evo-later":
		return "好，先不升。要升级时在电脑「进化」里点「升级」。", nil
	case "evo-look":
		return "好。详情在电脑「进化」里。", nil
	case "evo-pstop":
		return ev.StopPilot(ctx, "你在手机上点了停止试用")
	case "evo-switch":
		return ev.Switch(ctx, "phone")
	case "evo-again":
		return ev.Again(ctx)
	case "evo-pfix":
		_, limit := quota()
		return ev.FixPilot(ctx, id, limit, s.TeamEnv)
	case "evo-up":
		return ev.Upgrade(ctx, "phone", false)
	case "evo-fix":
		_, limit := quota()
		return ev.Fix(ctx, id, limit, s.TeamEnv)
	}
	p, err := team.EvoPlanOf(ctx, db, id)
	if err != nil {
		return "找不到这份计划了。", nil
	}
	_, limit := quota()
	var said []string
	for _, it := range p.Items {
		if it.State != "proposed" {
			continue
		}
		out, err := team.DecideEvoItem(ctx, db, it.ID, true, limit, s.TeamEnv, time.Now())
		if err != nil {
			return "", err
		}
		said = append(said, out)
	}
	if len(said) == 0 {
		return "这份计划里没有还没定的了。", nil
	}
	return strings.Join(said, "\n"), nil
}

// trialAware is the team runner as the console uses it: 停止 and 取消 of a
// task of the team on trial go to the trial process.
type trialAware struct {
	setup.TeamRunner
	ev   *evolve.Service
	logf func(string, ...any)
}

// Recommend is the butler's recommendation turn (团队管家), run here.
func (t trialAware) Recommend(id int64) bool {
	if b, ok := t.TeamRunner.(interface{ Recommend(int64) bool }); ok {
		return b.Recommend(id)
	}
	return false
}

// Answer is the butler's answer turn (问管家), run here.
func (t trialAware) Answer(id int64) bool {
	if b, ok := t.TeamRunner.(interface{ Answer(int64) bool }); ok {
		return b.Answer(id)
	}
	return false
}

func (t trialAware) Stop(task int64) bool {
	ctx := context.Background()
	if t.ev != nil && t.ev.OnTrial(ctx, task) {
		if err := t.ev.AskStop(ctx, task); err != nil {
			t.logf("app: trial stop %d: %v", task, err)
		}
		return true
	}
	return t.TeamRunner.Stop(task)
}
