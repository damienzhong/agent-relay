package setup

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"agentrelay/internal/evolve"
	"agentrelay/internal/team"
)

// evolveAPI is 进化 (v7 第 9 步, 13h-evolve, 13i-replay): GET is the
// generations, the week's signals, the latest plan, the week's budget,
// the exams and the newest next generation with its replay (?fetch=1
// asks origin for main first); POST is 现在出计划, 交给研发 / 不做 on an
// item, 升级 (force: 仍然升级), 交给研发修 (fix) and 回到上一代.
const evolveAPI = "/api/console/evolve"

// EvolveView is the page's data.
type EvolveView struct {
	Version string          `json:"version"`
	Gens    []evolve.Gen    `json:"gens"`
	Events  []evolve.Event  `json:"events"`
	Ahead   int             `json:"ahead"`
	Main    string          `json:"main"`
	Source  string          `json:"source"` // the AgentRelay source ("" none)
	Team    string          `json:"team"`   // the evolution team ("" none)
	Signals team.EvoSignals `json:"signals"`
	Plan    *team.EvoPlan   `json:"plan,omitempty"`
	Spent   float64         `json:"spent"`
	Cap     float64         `json:"cap"` // 0: the month's credits unknown
	Note    string          `json:"note,omitempty"`
	Watch   int             `json:"watch_minutes"`
	Extra   int             `json:"extra"`
	// 回放评测: the newest exams (Total of them) and the newest next
	// generation.
	Exams     []team.Exam       `json:"exams"`
	Total     int               `json:"exams_total"`
	Candidate *evolve.Candidate `json:"candidate"`
	MaxGates  int               `json:"max_gates"`
	// 先给一个团队试用一天: the newest trial, the trial team and the teams
	// to pick from.
	Pilot      *evolve.Pilot `json:"pilot"`
	PilotTeam  int64         `json:"pilot_team"`
	PilotName  string        `json:"pilot_name"`
	Teams      []TeamPick    `json:"teams"`
	PilotHours int           `json:"pilot_hours"`
}

// TeamPick is a team the trial can be given to.
type TeamPick struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

func (s *Server) evolve(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ev := s.svc.cfg.Evolve
	if ev == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "这一版还没有进化。"})
		return
	}
	used, limit := 0.0, 0.0
	if s.svc.cfg.Quota != nil {
		used, limit = s.svc.cfg.Quota()
	}
	note := ""
	fetch := r.URL.Query().Get("fetch") == "1"
	switch r.Method {
	case http.MethodGet:
	case http.MethodPost:
		var c struct {
			Action string `json:"action"` // plan, hand, decline, upgrade, force, fix, back, switch, pstop, again, pfix, pteam
			ID     int64  `json:"id"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&c) != nil || dec.Decode(new(any)) != io.EOF {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求无效，请刷新页面后重试。"})
			return
		}
		var err error
		switch c.Action {
		case "plan":
			if s.svc.cfg.PlanNow == nil {
				err = team.Invalid("这一版还不能出计划。")
			} else if note = s.svc.cfg.PlanNow(); note == "" {
				note = "开始出计划了：产品成员只读地写，写好了这里和手机上都看得到。"
			}
		case "hand", "decline":
			note, err = team.DecideEvoItem(ctx, s.svc.db, c.ID, c.Action == "hand", limit, s.svc.TeamEnv, s.svc.now())
			s.svc.WakeTeam()
		case "upgrade", "force":
			note, err = ev.Upgrade(ctx, "console", c.Action == "force")
		case "fix":
			note, err = ev.Fix(ctx, c.ID, limit, s.svc.TeamEnv)
		case "switch":
			note, err = ev.Switch(ctx, "console")
		case "pstop":
			note, err = ev.StopPilot(ctx, "你在控制台点了停止试用")
		case "again":
			note, err = ev.Again(ctx)
		case "pfix":
			note, err = ev.FixPilot(ctx, c.ID, limit, s.svc.TeamEnv)
		case "pteam":
			note, err = ev.SetPilotTeam(ctx, c.ID)
		case "back":
			note, err = ev.Back(ctx, "console", "你在控制台点的", false)
		default:
			err = team.Invalid("无法识别这项操作。")
		}
		var bad team.Invalid
		var bad2 evolve.Invalid
		switch {
		case errors.As(err, &bad):
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": string(bad)})
			return
		case errors.As(err, &bad2):
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": string(bad2)})
			return
		case err != nil:
			s.chatAnswer(w, nil, err)
			return
		}
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "不支持这个操作。"})
		return
	}
	out := EvolveView{Version: s.svc.cfg.Version, Note: note, Watch: int(evolve.Watch / time.Minute), Extra: evolve.Extra}
	var err error
	if out.Gens, err = ev.Gens(ctx); err != nil {
		s.chatAnswer(w, nil, err)
		return
	}
	if out.Events, err = ev.Events(ctx); err != nil {
		s.chatAnswer(w, nil, err)
		return
	}
	if t, _, err := team.EvoTeam(ctx, s.svc.db); err == nil && t != nil {
		out.Team, out.Source = t.Name, t.Project
		out.Ahead, out.Main, _ = ev.Ahead(ctx, fetch)
	}
	now := s.svc.now()
	if out.Signals, err = team.SignalsOf(ctx, s.svc.db, team.EvoWeek(now).AddDate(0, 0, -7), now); err != nil {
		s.chatAnswer(w, nil, err)
		return
	}
	out.Signals.Used, out.Signals.Limit = used, limit
	if out.Plan, err = team.LatestEvoPlan(ctx, s.svc.db); err != nil {
		s.chatAnswer(w, nil, err)
		return
	}
	out.Spent, out.Cap, _, _ = team.EvoBudget(ctx, s.svc.db, limit, now)
	if out.Exams, out.Total, err = team.Exams(ctx, s.svc.db, 8); err != nil {
		s.chatAnswer(w, nil, err)
		return
	}
	if out.Candidate, err = ev.Latest(ctx); err != nil {
		s.chatAnswer(w, nil, err)
		return
	}
	out.MaxGates = team.MaxGates
	out.PilotHours = int(evolve.PilotDay / time.Hour)
	if out.Pilot, err = ev.LatestPilot(ctx); err != nil {
		s.chatAnswer(w, nil, err)
		return
	}
	if out.PilotTeam, out.PilotName, err = ev.PilotTeam(ctx); err != nil {
		s.chatAnswer(w, nil, err)
		return
	}
	out.Teams = []TeamPick{}
	if ts, err := team.List(ctx, s.svc.db); err == nil {
		for _, t := range ts {
			out.Teams = append(out.Teams, TeamPick{ID: t.ID, Name: t.Name})
		}
	}
	writeJSON(w, http.StatusOK, out)
}
