package setup

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"

	"agentrelay/internal/skills"
)

// pluginsAPI is the plugins of 技能: GET lists them, the marketplaces the
// owner has, what the last look found and the work being done; POST looks
// at a source, adds, updates, removes, or turns plugins on and off. What
// needs the network goes on in the background, and the page asks again
// until it is over.
const pluginsAPI = "/api/console/plugins"

// PluginJob is the look, add or update going on, or how the last one ended.
type PluginJob struct {
	Action string `json:"action"` // look, add, update
	Of     string `json:"of"`     // the source looked at, or the plugin
	Busy   bool   `json:"busy"`
	Error  string `json:"error,omitempty"`
	Note   string `json:"note,omitempty"`
}

// PluginsView is the page's data about plugins.
type PluginsView struct {
	Plugins []skills.Plugin `json:"plugins"`
	Markets []skills.Market `json:"markets"`
	Job     *PluginJob      `json:"job,omitempty"`
	Found   *skills.Listing `json:"found,omitempty"`
}

type pluginWork struct {
	mu    sync.Mutex
	job   *PluginJob
	found *skills.Listing
	lib   *skills.Library
}

type pluginChange struct {
	Action string   `json:"action"` // look, add, update, remove, set, close
	Source string   `json:"source"`
	Names  []string `json:"names"`
	Tool   string   `json:"tool"`
	On     bool     `json:"on"`
}

func (s *Service) library() *skills.Library {
	s.plugins.mu.Lock()
	defer s.plugins.mu.Unlock()
	if s.plugins.lib == nil {
		s.plugins.lib = &skills.Library{Home: s.cfg.Home, Logf: s.logf, Now: s.now,
			Git: func(ctx context.Context) string {
				git, _ := s.findGit(ctx)
				return git
			},
			Env: func(ctx context.Context) []string {
				env := []string{"PATH=" + s.loginPath()}
				if s.cfg.Proxy != nil {
					env = append(env, s.cfg.Proxy(ctx).Vars()...)
				}
				return env
			}}
	}
	return s.plugins.lib
}

func (s *Service) pluginsView(ctx context.Context) (PluginsView, error) {
	list, err := skills.LoadPlugins(ctx, s.db, s.cfg.Home)
	if list == nil {
		list = []skills.Plugin{}
	}
	v := PluginsView{Plugins: list, Markets: s.library().Markets()}
	s.plugins.mu.Lock()
	defer s.plugins.mu.Unlock()
	if s.plugins.job != nil {
		j := *s.plugins.job
		v.Job = &j
	}
	v.Found = s.plugins.found
	return v, err
}

// startPlugin does work in the background; false when another is going on.
func (s *Service) startPlugin(action, of string, work func(context.Context) (note string, err error)) bool {
	p := &s.plugins
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.job != nil && p.job.Busy {
		return false
	}
	p.job = &PluginJob{Action: action, Of: of, Busy: true}
	if action == "look" {
		p.found = nil
	}
	go func() {
		note, err := work(context.Background())
		done := &PluginJob{Action: action, Of: of, Note: note}
		var told skills.Problem
		switch {
		case errors.As(err, &told):
			done.Error = told.Error()
		case err != nil:
			s.logf("plugins %s %s: %v", action, of, err)
			done.Error = "没有做成，再试一次。原因在日志里。"
		}
		p.mu.Lock()
		p.job = done
		p.mu.Unlock()
	}()
	return true
}

// addPlugin keeps a plugin and turns it on for the connected AI helpers:
// the owner adds it to have it used.
func (s *Service) addPlugin(ctx context.Context, source, item string) (string, error) {
	name, err := s.library().Add(ctx, source, item)
	if err != nil {
		return "", err
	}
	tools, err := s.skillTools(ctx)
	if err != nil {
		return "", err
	}
	var on []string
	for _, t := range tools {
		if t.Connected {
			if err := skills.SetPlugins(ctx, s.db, []string{name}, t.ID, true, s.now()); err != nil {
				return "", err
			}
			on = append(on, t.Name)
		}
	}
	if len(on) == 0 {
		return "加好了 " + name + "。还没有连接 AI 助手，连上后在下面打开。", nil
	}
	return "加好了 " + name + "，已开给 " + strings.Join(on, "、") + "，下一次任务起生效。", nil
}

func (s *Server) pluginList(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	fail := func(code int, msg string) { writeJSON(w, code, map[string]string{"error": msg}) }
	switch r.Method {
	case http.MethodGet:
	case http.MethodPost:
		var c pluginChange
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&c) != nil || dec.Decode(new(any)) != io.EOF {
			fail(http.StatusBadRequest, "请求无效，请刷新页面后重试。")
			return
		}
		if code, msg := s.svc.changePlugins(ctx, c); code != 0 {
			fail(code, msg)
			return
		}
	default:
		fail(http.StatusMethodNotAllowed, "不支持这个操作。")
		return
	}
	v, err := s.svc.pluginsView(ctx)
	if err != nil {
		s.chatAnswer(w, nil, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// changePlugins does c; code 0 is done or started.
func (s *Service) changePlugins(ctx context.Context, c pluginChange) (code int, msg string) {
	const gone, wait = "这个插件不在了，刷新一下再看。", "上一步还没做完，等它做完再来。"
	one := ""
	if len(c.Names) == 1 {
		one = c.Names[0]
	}
	c.Source = strings.TrimSpace(c.Source)
	switch c.Action {
	case "close":
		s.plugins.mu.Lock()
		defer s.plugins.mu.Unlock()
		if s.plugins.job == nil || !s.plugins.job.Busy {
			s.plugins.job, s.plugins.found = nil, nil
		}
		return 0, ""
	case "look":
		if c.Source == "" {
			return http.StatusBadRequest, "先填地址，例如 cursor/plugins。"
		}
		if !s.startPlugin("look", c.Source, func(ctx context.Context) (string, error) {
			l, err := s.library().Look(ctx, c.Source)
			if err == nil {
				s.plugins.mu.Lock()
				s.plugins.found = &l
				s.plugins.mu.Unlock()
			}
			return "", err
		}) {
			return http.StatusConflict, wait
		}
		return 0, ""
	case "add":
		if one == "" || c.Source == "" {
			break
		}
		if !s.startPlugin("add", one, func(ctx context.Context) (string, error) { return s.addPlugin(ctx, c.Source, one) }) {
			return http.StatusConflict, wait
		}
		return 0, ""
	case "update", "remove", "set":
		list, err := skills.LoadPlugins(ctx, s.db, s.cfg.Home)
		if err != nil {
			s.logf("plugins: %v", err)
			return http.StatusInternalServerError, "没能读出插件，请重试。"
		}
		for _, n := range c.Names {
			i := slices.IndexFunc(list, func(p skills.Plugin) bool { return p.Name == n })
			if i < 0 || c.Action != "set" && list[i].From != "" {
				return http.StatusConflict, gone
			}
		}
		switch {
		case c.Action == "set" && len(c.Names) > 0 && slices.Contains(skills.Tools, c.Tool):
			if err := skills.SetPlugins(ctx, s.db, c.Names, c.Tool, c.On, s.now()); err != nil {
				s.logf("plugins set: %v", err)
				return http.StatusInternalServerError, "没能保存，请重试。"
			}
			return 0, ""
		case c.Action == "update" && one != "":
			if !s.startPlugin("update", one, func(ctx context.Context) (string, error) {
				changed, err := s.library().Update(ctx, one)
				if changed {
					return one + " 更新好了，下一次任务起用新的。", err
				}
				return one + " 已经是最新的。", err
			}) {
				return http.StatusConflict, wait
			}
			return 0, ""
		case c.Action == "remove" && one != "":
			if !s.startPlugin("remove", one, func(ctx context.Context) (string, error) {
				if err := s.library().Remove(one); err != nil {
					return "", err
				}
				return "移除了 " + one + "。", skills.ForgetPlugin(ctx, s.db, one)
			}) {
				return http.StatusConflict, wait
			}
			return 0, ""
		}
	}
	return http.StatusBadRequest, errBadSkillChange.Error()
}
