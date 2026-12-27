package setup

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"agentrelay/internal/team"
)

// delegateAPI is 交给它定的事 (需求 34, 13d-delegate): GET lists what is
// handed over, proposed and decided lately; POST is the owner's 交给它定 /
// 还是问我 / 收回 / 改选. Local, no model.
const delegateAPI = "/api/console/delegate"

type delegateChange struct {
	Action  string            `json:"action"` // accept, decline, revoke, gate, rechoose
	ID      int64             `json:"id"`
	Team    int64             `json:"team"`
	Gate    string            `json:"gate"`
	Answers map[string]string `json:"answers"`
}

// DelegateView is the tab's data and what the last change did.
type DelegateView struct {
	team.DelegateView
	Note string `json:"note,omitempty"`
}

func (s *Server) delegate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	out := DelegateView{}
	switch r.Method {
	case http.MethodGet:
	case http.MethodPost:
		var c delegateChange
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&c) != nil || dec.Decode(new(any)) != io.EOF {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求无效，请刷新页面后重试。"})
			return
		}
		var err error
		now := s.svc.now()
		switch c.Action {
		case "accept", "decline", "revoke":
			out.Note, err = team.DecideDelegation(ctx, s.svc.db, c.ID, c.Action, "console", now)
		case "gate":
			out.Note, err = team.TakeBackGate(ctx, s.svc.db, c.Team, c.Gate)
		case "rechoose":
			var u team.DelegatedUse
			if u, err = team.UseOf(ctx, s.svc.db, c.ID); err == nil {
				var env team.Env
				if env, err = s.svc.TeamEnv(ctx, u.TeamID); err == nil {
					out.Note, err = team.Rechoose(ctx, s.svc.db, env, c.ID, c.Answers, "console")
					s.svc.WakeTeam()
				}
			}
		default:
			err = team.Invalid("无法识别这项操作。")
		}
		var bad team.Invalid
		if errors.As(err, &bad) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": string(bad)})
			return
		}
		if err != nil {
			s.chatAnswer(w, nil, err)
			return
		}
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "不支持这个操作。"})
		return
	}
	v, err := team.DelegateState(ctx, s.svc.db, s.svc.now())
	if err != nil {
		s.chatAnswer(w, nil, err)
		return
	}
	out.DelegateView = v
	writeJSON(w, http.StatusOK, out)
}

// smarterAPI is 变聪明了吗 (需求 32, 13e-smarter): GET ?team=&weeks=.
// Local, no model.
const smarterAPI = "/api/console/smarter"

func (s *Server) smarter(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "不支持这个操作。"})
		return
	}
	teamID, _ := strconv.ParseInt(r.URL.Query().Get("team"), 10, 64)
	weeks, _ := strconv.Atoi(r.URL.Query().Get("weeks"))
	out, err := team.SmarterOf(r.Context(), s.svc.db, teamID, weeks, s.svc.now())
	if err != nil {
		s.chatAnswer(w, nil, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// membersAPI is 成员表现 (需求 27、29、33, 13g-members): GET ?team=&days=;
// POST is 换 / 不换 / 换回去 on a proposal. Local, no model.
const membersAPI = "/api/console/members"

func (s *Server) members(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	teamID, _ := strconv.ParseInt(r.URL.Query().Get("team"), 10, 64)
	days, _ := strconv.Atoi(r.URL.Query().Get("days"))
	note := ""
	switch r.Method {
	case http.MethodGet:
		if err := team.ProposeMembers(ctx, s.svc.db, s.svc.now()); err != nil {
			s.svc.logf("member proposals: %v", err)
		}
	case http.MethodPost:
		var c struct {
			Action string `json:"action"` // accept, decline, revert
			ID     int64  `json:"id"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&c) != nil || dec.Decode(new(any)) != io.EOF {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求无效，请刷新页面后重试。"})
			return
		}
		var err error
		note, err = team.DecideMember(ctx, s.svc.db, c.ID, c.Action, "console", s.svc.now())
		var bad team.Invalid
		if errors.As(err, &bad) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": string(bad)})
			return
		}
		if err != nil {
			s.chatAnswer(w, nil, err)
			return
		}
		s.svc.WakeTeam()
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "不支持这个操作。"})
		return
	}
	v, err := team.MembersOf(ctx, s.svc.db, teamID, days, s.svc.now())
	if err != nil {
		s.chatAnswer(w, nil, err)
		return
	}
	ts, err := team.List(ctx, s.svc.db)
	if err != nil {
		s.chatAnswer(w, nil, err)
		return
	}
	teams := []team.SmartTeam{}
	for _, t := range ts {
		teams = append(teams, team.SmartTeam{ID: t.ID, Name: t.Name})
	}
	writeJSON(w, http.StatusOK, struct {
		team.MembersView
		Teams []team.SmartTeam `json:"teams"`
		Note  string           `json:"note,omitempty"`
	}{v, teams, note})
}
