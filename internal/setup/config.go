package setup

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"time"

	"agentrelay/internal/kiroconf"
	"agentrelay/internal/team"
)

// configAPI is 配置 on 记忆与规矩 (需求 78、84, 13-config): GET lists the
// steering, hooks, MCP servers and skills, global and in the teams'
// projects; GET ?id= opens one; POST saves or toggles a global one. Local,
// no model.
const configAPI = "/api/console/config"

// ConfigView is the tab's data.
type ConfigView struct {
	Items []kiroconf.Item `json:"items"`
	// Rules: where the global rules are written, and whether a file of
	// the owner's own is in the way.
	Rules      string `json:"rules"`
	RulesTaken bool   `json:"rules_taken,omitempty"`
}

type configChange struct {
	Action string `json:"action"` // save, toggle
	ID     string `json:"id"`
	Text   string `json:"text"`
	Hash   string `json:"hash"`
	On     bool   `json:"on"`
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
			continue
		}
		at[dir] = len(out)
		out = append(out, kiroconf.Project{Dir: dir, Teams: []string{t.Name}})
	}
	return out, nil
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
	out := ConfigView{Rules: "~/.kiro/steering/" + kiroconf.RulesFile}
	if st, err := SyncGlobalRules(ctx, s.svc.db, home); err != nil {
		s.svc.logf("config: write global rules: %v", err)
	} else if st == kiroconf.SyncTaken {
		out.RulesTaken = true
	}
	if out.Items = kiroconf.Scan(home, ps); out.Items == nil {
		out.Items = []kiroconf.Item{}
	}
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
