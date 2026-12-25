package setup

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"

	"agentrelay/internal/kiroconf"
	"agentrelay/internal/skills"
)

// skillsAPI is 技能 on 技能与记忆: GET lists the skills, global and in the
// projects, with a switch per AI helper; GET ?id=&root= opens a SKILL.md;
// POST turns skills on or off, picks one of two copies, or saves a global
// SKILL.md. The switches are for AgentRelay's own runs (internal/skills).
const skillsAPI = "/api/console/skills"

// SkillTool is one AI helper of the page.
type SkillTool struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Connected bool   `json:"connected"`
	Members   int    `json:"members"` // team members that use it
}

// SkillsView is the tab's data.
type SkillsView struct {
	Tools  []SkillTool    `json:"tools"`
	Skills []skills.Skill `json:"skills"`
	// Projects names the project scopes of Skills, in order.
	Projects []SkillProject `json:"projects"`
}

// SkillProject is a project scope as shown.
type SkillProject struct {
	Dir  string `json:"dir"`
	Name string `json:"name"`
}

type skillChange struct {
	Action string   `json:"action"` // set, pick, save
	IDs    []string `json:"ids"`
	Tool   string   `json:"tool"`
	On     bool     `json:"on"`
	Root   string   `json:"root"`
	Text   string   `json:"text"`
	Hash   string   `json:"hash"`
}

// SkillProjects are the folders whose skills are listed: the teams'
// projects and the workspaces conversations run in.
func SkillProjects(ctx context.Context, db *sql.DB) ([]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT project FROM ai_team WHERE project <> ''
		UNION SELECT real_path FROM workspace WHERE removed_at IS NULL ORDER BY 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Service) skillsView(ctx context.Context, list []skills.Skill) (SkillsView, error) {
	v := SkillsView{Skills: list, Projects: []SkillProject{}}
	if v.Skills == nil {
		v.Skills = []skills.Skill{}
	}
	seen := map[string]bool{"": true}
	for _, k := range list {
		if !seen[k.Scope] {
			seen[k.Scope] = true
			v.Projects = append(v.Projects, SkillProject{Dir: k.Scope, Name: filepath.Base(k.Scope)})
		}
	}
	var err error
	v.Tools, err = s.skillTools(ctx)
	return v, err
}

func (s *Service) skillTools(ctx context.Context) ([]SkillTool, error) {
	var out []SkillTool
	for _, id := range skills.Tools {
		t := SkillTool{ID: id, Name: map[string]string{Kiro: "Kiro", Codex: "Codex", Claude: "Claude Code"}[id]}
		if err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM executor_profile WHERE executor = ? AND login_state = 'passed'),
			(SELECT COUNT(*) FROM team_member WHERE tool = ?)`, id, id).Scan(&t.Connected, &t.Members); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}

func (s *Server) skills(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	home := s.svc.cfg.Home
	fail := func(code int, msg string) { writeJSON(w, code, map[string]string{"error": msg}) }
	ps, err := SkillProjects(ctx, s.svc.db)
	if err != nil {
		s.chatAnswer(w, nil, err)
		return
	}
	load := func() ([]skills.Skill, bool) {
		list, err := skills.Load(ctx, s.svc.db, home, ps)
		if err != nil {
			s.svc.logf("skills: %v", err)
			fail(http.StatusInternalServerError, "没能读出 skill，请重试。")
		}
		return list, err == nil
	}
	list, ok := load()
	if !ok {
		return
	}
	find := func(id string) (skills.Skill, bool) {
		for _, k := range list {
			if k.ID == id {
				return k, true
			}
		}
		return skills.Skill{}, false
	}
	const gone = "这个 skill 不在了，刷新一下再看。"
	item := func(id, root string) (kiroconf.Item, bool) {
		k, ok := find(id)
		if !ok {
			return kiroconf.Item{}, false
		}
		file, shown, ok := k.File(root)
		if !ok {
			return kiroconf.Item{}, false
		}
		return kiroconf.SkillItem(k.Name, file, shown, k.Scope == "")
	}
	switch r.Method {
	case http.MethodGet:
		if id := r.URL.Query().Get("id"); id != "" {
			it, ok := item(id, r.URL.Query().Get("root"))
			if !ok {
				fail(http.StatusNotFound, gone)
				return
			}
			// A project's .kiro/skills file is written back like the other
			// project files (configAPI, propose): the same id, main's text.
			if !it.Global {
				cps, err := s.svc.configProjects(ctx)
				if err != nil {
					s.chatAnswer(w, nil, err)
					return
				}
				if own, ok := kiroconf.Find(home, cps, it.ID); ok {
					if c, ok := s.svc.projectContent(ctx, own); ok {
						writeJSON(w, http.StatusOK, c)
						return
					}
				}
			}
			c, err := kiroconf.Read(it)
			if err != nil {
				fail(http.StatusNotFound, "读不出这个文件。")
				return
			}
			writeJSON(w, http.StatusOK, c)
			return
		}
	case http.MethodPost:
		var c skillChange
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, kiroconf.MaxFile+(64<<10)))
		dec.DisallowUnknownFields()
		if dec.Decode(&c) != nil || dec.Decode(new(any)) != io.EOF || len(c.IDs) == 0 || (c.Action != "set" && len(c.IDs) != 1) {
			fail(http.StatusBadRequest, "请求无效，请刷新页面后重试。")
			return
		}
		var of []skills.Skill
		for _, id := range c.IDs {
			k, ok := find(id)
			if !ok {
				fail(http.StatusConflict, gone)
				return
			}
			of = append(of, k)
		}
		err := errBadSkillChange
		switch c.Action {
		case "set":
			for _, t := range skills.Tools {
				if t == c.Tool {
					err = skills.Set(ctx, s.svc.db, of, c.Tool, c.On, s.svc.now())
				}
			}
		case "pick":
			if _, _, ok := of[0].File(c.Root); ok && c.Root != "" && of[0].Differ {
				err = skills.SetPick(ctx, s.svc.db, of[0], c.Root, s.svc.now())
			}
		case "save":
			it, ok := item(c.IDs[0], c.Root)
			if !ok {
				fail(http.StatusConflict, gone)
				return
			}
			err = kiroconf.Save(it, c.Text, c.Hash, filepath.Join(s.svc.cfg.DataDir, "config-backup"), s.svc.now())
		}
		var bad kiroconf.Invalid
		switch {
		case errors.As(err, &bad), errors.Is(err, errBadSkillChange), errors.Is(err, skills.ErrFixed):
			fail(http.StatusBadRequest, err.Error())
			return
		case errors.Is(err, kiroconf.ErrChanged):
			fail(http.StatusConflict, err.Error())
			return
		case err != nil:
			s.svc.logf("skills %s: %v", c.Action, err)
			fail(http.StatusInternalServerError, "没能保存，请重试。")
			return
		}
		if list, ok = load(); !ok {
			return
		}
	default:
		fail(http.StatusMethodNotAllowed, "不支持这个操作。")
		return
	}
	v, err := s.svc.skillsView(ctx, list)
	if err != nil {
		s.chatAnswer(w, nil, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

var errBadSkillChange = errors.New("无法识别这项操作。")
