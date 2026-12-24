package setup

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"agentrelay/internal/confchange"
	"agentrelay/internal/kiroconf"
	"agentrelay/internal/team"
)

// configAPI is 配置 on 技能与记忆 (需求 78、84, 13-config): GET lists the
// steering, hooks, MCP servers and skills, global and in the teams'
// projects; GET ?id= opens one; POST saves or toggles a global one. Local,
// no model.
const configAPI = "/api/console/config"

// ConfigView is the tab's data.
type ConfigView struct {
	Items []kiroconf.Item `json:"items"`
	// Changes are the write-backs into projects, open ones and the past
	// week's; Rules the projects whose teams' rules are not in the project
	// yet.
	Changes []confchange.Change `json:"changes"`
	Pending []RulesPending      `json:"pending"`
	// Write: project files can be written back (a git project).
	Write bool `json:"write"`
	// Rules: where the global rules are written, and whether a file of
	// the owner's own is in the way.
	Rules      string `json:"rules"`
	RulesTaken bool   `json:"rules_taken,omitempty"`
	// Note is what a write-back did, to show.
	Note string `json:"note,omitempty"`
}

// RulesPending is a project whose teams' own rules differ from its
// .kiro/steering/agentrelay-rules.md on main.
type RulesPending struct {
	Team    int64             `json:"team"` // the team the change goes under
	Teams   []string          `json:"teams"`
	Project string            `json:"project"` // shown
	Path    string            `json:"path"`    // shown
	Missing int               `json:"missing"` // rules not in the file
	Extra   int               `json:"extra"`   // lines in the file no rule has
	Diff    []confchange.Line `json:"diff"`
	Hash    string            `json:"hash"`
}

type configChange struct {
	Action string `json:"action"` // save, toggle, propose, rules, approve, reject, redo, undo
	ID     string `json:"id"`
	Text   string `json:"text"`
	Hash   string `json:"hash"`
	On     bool   `json:"on"`
	Change int64  `json:"change"`
	Team   int64  `json:"team"`
	Remove bool   `json:"remove"`
	// Request makes a write-back once (a click sent twice).
	Request string `json:"request"`
}

// ProjectContent is a project file to edit: the one on main.
type ProjectContent struct {
	kiroconf.Content
	Main   string `json:"main"`   // main's name
	Exists bool   `json:"exists"` // on main
}

func (s *Service) configProjects(ctx context.Context) ([]kiroconf.Project, error) {
	ts, err := team.List(ctx, s.db)
	if err != nil {
		return nil, err
	}
	var out []kiroconf.Project
	at := map[string]int{}
	for _, t := range ts {
		if t.Project == "" {
			continue
		}
		dir := filepath.Clean(t.Project)
		if i, ok := at[dir]; ok {
			out[i].Teams = append(out[i].Teams, t.Name)
			out[i].IDs = append(out[i].IDs, t.ID)
			continue
		}
		at[dir] = len(out)
		out = append(out, kiroconf.Project{Dir: dir, Teams: []string{t.Name}, IDs: []int64{t.ID}})
	}
	return out, nil
}

// projectRules is project p's rules file as its teams' own rules make it.
func (s *Service) projectRules(ctx context.Context, p kiroconf.Project) (string, int, error) {
	var groups []kiroconf.TeamRules
	n := 0
	for i, id := range p.IDs {
		rs, err := team.RulesOf(ctx, s.db, id)
		if err != nil {
			return "", 0, err
		}
		g := kiroconf.TeamRules{Team: p.Teams[i]}
		for _, r := range rs {
			if r.Kind == "rule" && (r.Origin == "owner" || r.Origin == "confirmed") {
				g.Rules = append(g.Rules, kiroconf.Rule{Text: r.Text, Source: r.Source})
				n++
			}
		}
		groups = append(groups, g)
	}
	return kiroconf.ProjectRulesText(groups), n, nil
}

// pending are the projects whose rules file on main is not what their
// teams' rules make, and has no write-back on the way.
func (s *Service) pending(ctx context.Context, ps []kiroconf.Project, open map[string]bool) []RulesPending {
	out := []RulesPending{}
	if s.cfg.Conf == nil {
		return out
	}
	for _, p := range ps {
		if open[p.Dir+"\x00"+confchange.RulesPath] {
			continue
		}
		want, n, err := s.projectRules(ctx, p)
		if err != nil {
			s.logf("config: rules of %s: %v", p.Dir, err)
			continue
		}
		have, exists, err := s.cfg.Conf.MainText(ctx, p.Dir, confchange.RulesPath)
		if err != nil || have == want || (!exists && n == 0) || (exists && !strings.Contains(have, kiroconf.RulesMark)) {
			continue
		}
		rp := RulesPending{Team: p.IDs[0], Teams: p.Teams, Project: filepath.Base(p.Dir), Path: filepath.Join(filepath.Base(p.Dir), confchange.RulesPath),
			Diff: confchange.Diff(have, want), Hash: confchange.Hash(have, exists)}
		for _, l := range rp.Diff {
			if l.Op == "+" && strings.HasPrefix(l.Text, "- ") {
				rp.Missing++
			}
			if l.Op == "-" && strings.HasPrefix(l.Text, "- ") {
				rp.Extra++
			}
		}
		out = append(out, rp)
	}
	return out
}

// writable marks the project files the page may write back.
func (s *Service) writable(items []kiroconf.Item) {
	if s.cfg.Conf == nil {
		return
	}
	for i := range items {
		it := &items[i]
		if !it.Global && it.Dir != "" && !it.Ours && confchange.Allowed(it.Rel) {
			it.Edit = true
		}
	}
}

// projectContent is project file it on main, to edit and write back; ok is
// false for a file that cannot be written back.
func (s *Service) projectContent(ctx context.Context, it kiroconf.Item) (ProjectContent, bool) {
	if it.Global || s.cfg.Conf == nil || !confchange.Allowed(it.Rel) {
		return ProjectContent{}, false
	}
	name, _, err := s.cfg.Conf.Main(ctx, it.Dir, false)
	text, exists, err2 := s.cfg.Conf.MainText(ctx, it.Dir, it.Rel)
	if err != nil || err2 != nil {
		return ProjectContent{}, false
	}
	it.Edit = true
	return ProjectContent{Content: kiroconf.Content{Item: it, Text: text, Hash: confchange.Hash(text, exists)}, Main: name, Exists: exists}, true
}

func (s *Server) config(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	home := s.svc.cfg.Home
	ps, err := s.svc.configProjects(ctx)
	if err != nil {
		s.chatAnswer(w, nil, err)
		return
	}
	switch r.Method {
	case http.MethodGet:
		if id := r.URL.Query().Get("id"); id != "" {
			it, ok := kiroconf.Find(home, ps, id)
			if !ok {
				writeJSON(w, http.StatusNotFound, map[string]string{"error": "这个文件不在了，刷新一下再看。"})
				return
			}
			if c, ok := s.svc.projectContent(ctx, it); ok {
				writeJSON(w, http.StatusOK, c)
				return
			}
			c, err := kiroconf.Read(it)
			if err != nil {
				writeJSON(w, http.StatusNotFound, map[string]string{"error": "读不出这个文件。"})
				return
			}
			writeJSON(w, http.StatusOK, c)
			return
		}
	case http.MethodPost:
		var c configChange
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, kiroconf.MaxFile+(16<<10)))
		dec.DisallowUnknownFields()
		if dec.Decode(&c) != nil || dec.Decode(new(any)) != io.EOF {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求无效，请刷新页面后重试。"})
			return
		}
		if note, done, err := s.svc.configWrite(ctx, home, ps, c); done {
			if err != nil {
				var bad confchange.Invalid
				if errors.As(err, &bad) {
					writeJSON(w, http.StatusBadRequest, map[string]string{"error": string(bad)})
					return
				}
				s.svc.logf("config %s: %v", c.Action, err)
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "没能写回项目，请重试。"})
				return
			}
			s.configView(w, r, home, ps, note)
			return
		}
		it, ok := kiroconf.Find(home, ps, c.ID)
		if !ok {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "这个文件不在了，刷新一下再看。"})
			return
		}
		backups := filepath.Join(s.svc.cfg.DataDir, "config-backup")
		switch c.Action {
		case "save":
			err = kiroconf.Save(it, c.Text, c.Hash, backups, s.svc.now())
		case "toggle":
			err = kiroconf.Toggle(it, c.On, backups, s.svc.now())
		default:
			err = kiroconf.Invalid("无法识别这项操作。")
		}
		var bad kiroconf.Invalid
		switch {
		case errors.As(err, &bad):
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": string(bad)})
			return
		case errors.Is(err, kiroconf.ErrChanged):
			writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
			return
		case err != nil:
			s.svc.logf("config %s: %v", c.Action, err)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "没能写进文件，请重试。"})
			return
		}
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "不支持这个操作。"})
		return
	}
	s.configView(w, r, home, ps, "")
}

func (s *Server) configView(w http.ResponseWriter, r *http.Request, home string, ps []kiroconf.Project, note string) {
	ctx := r.Context()
	out := ConfigView{Rules: "~/.kiro/steering/" + kiroconf.RulesFile, Changes: []confchange.Change{}, Write: s.svc.cfg.Conf != nil, Note: note}
	if st, err := SyncGlobalRules(ctx, s.svc.db, home); err != nil {
		s.svc.logf("config: write global rules: %v", err)
	} else if st == kiroconf.SyncTaken {
		out.RulesTaken = true
	}
	if out.Items = kiroconf.Scan(home, ps); out.Items == nil {
		out.Items = []kiroconf.Item{}
	}
	s.svc.writable(out.Items)
	open := map[string]bool{}
	if s.svc.cfg.Conf != nil {
		cs, err := s.svc.cfg.Conf.Recent(ctx)
		if err != nil {
			s.chatAnswer(w, nil, err)
			return
		}
		out.Changes = cs
		for _, c := range cs {
			if c.State == confchange.Preparing || c.State == confchange.Waiting || c.State == confchange.Merging {
				open[c.Project+"\x00"+c.Path] = true
			}
		}
	}
	out.Pending = s.svc.pending(ctx, ps, open)
	writeJSON(w, http.StatusOK, out)
}

// SyncGlobalRules writes the global rules on the memory page to
// ~/.kiro/steering/agentrelay-rules.md (需求 84), so Kiro and the backup
// Kiro IDE read them too.
func SyncGlobalRules(ctx context.Context, db *sql.DB, home string) (kiroconf.SyncState, error) {
	rs, err := team.GlobalRules(ctx, db)
	if err != nil {
		return "", err
	}
	out := make([]kiroconf.Rule, 0, len(rs))
	for _, r := range rs {
		out = append(out, kiroconf.Rule{Text: r.Text, Source: r.Source, At: time.UnixMilli(r.At)})
	}
	return kiroconf.SyncRules(home, out)
}

// configWrite carries out the write-back actions (done is false for the
// others).
func (s *Service) configWrite(ctx context.Context, home string, ps []kiroconf.Project, c configChange) (note string, done bool, err error) {
	switch c.Action {
	case "propose", "rules", "approve", "reject", "redo", "undo":
	default:
		return "", false, nil
	}
	conf := s.cfg.Conf
	if conf == nil {
		return "", true, confchange.Invalid("这一版还不能写回项目里的文件。")
	}
	words := func(_ confchange.Change, text string, err error) (string, bool, error) { return text, true, err }
	switch c.Action {
	case "propose":
		it, ok := kiroconf.Find(home, ps, c.ID)
		if !ok || it.Global || it.Dir == "" || it.Ours || !confchange.Allowed(it.Rel) {
			return "", true, confchange.Invalid("这个文件不能写回项目，刷新一下再看。")
		}
		var teamID int64
		for _, p := range ps {
			if p.Dir == it.Dir {
				teamID = p.IDs[0]
			}
		}
		ch, err := conf.Propose(ctx, confchange.Input{TeamID: teamID, Project: it.Dir, Path: it.Rel, Text: c.Text, Remove: c.Remove, Hash: c.Hash, Request: c.Request, Channel: "console"})
		return words(proposed(ch, err))
	case "rules":
		for _, p := range ps {
			if len(p.IDs) == 0 || p.IDs[0] != c.Team {
				continue
			}
			text, n, err := s.projectRules(ctx, p)
			if err != nil {
				return "", true, err
			}
			ch, err := conf.Propose(ctx, confchange.Input{TeamID: c.Team, Project: p.Dir, Path: confchange.RulesPath, Kind: "rules", Text: text, Remove: n == 0, Hash: c.Hash, Request: c.Request, Channel: "console"})
			return words(proposed(ch, err))
		}
		return "", true, confchange.Invalid("这个团队不在了，刷新一下再看。")
	case "approve", "reject":
		return words(conf.Decide(ctx, c.Change, c.Action == "approve", "console"))
	case "redo":
		return words(conf.Redo(ctx, c.Change, "console"))
	default:
		return words(conf.Undo(ctx, c.Change, "console"))
	}
}

func proposed(c confchange.Change, err error) (confchange.Change, string, error) {
	if err != nil {
		return c, "", err
	}
	switch c.State {
	case confchange.Failed:
		return c, c.Code + " 没写进项目：" + c.Problem, nil
	case confchange.Waiting:
		return c, c.Code + " 已提交到本地分支 " + c.Branch + "，等你批准合进 " + c.BaseName + "。手机上也有一张卡片。", nil
	}
	return c, c.Code + " 已提交到本地分支，团队的「合进 main 前问我」关着，正在推分支、开 PR、合进 " + c.BaseName + "，合好了告诉你。", nil
}
