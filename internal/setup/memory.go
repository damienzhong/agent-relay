package setup

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"agentrelay/internal/memory"
	"agentrelay/internal/team"
)

// memoryAPI is 技能与记忆 (v7 第 8 步, 12-memory): GET lists the global and
// the teams' memories and the proposals; POST is the owner's change (add,
// edit, forget, accept, reject), or of 从对话里自动记. Local, no model.
const memoryAPI = "/api/console/memory"

// MemoryView is the page's data.
type MemoryView struct {
	Memories []team.Rule  `json:"memories"`
	Teams    []MemoryTeam `json:"teams"`
	Auto     AutoMemory   `json:"auto"`
}

// AutoMemory is 从对话里自动记: what conversations left behind, by project
// folder.
type AutoMemory struct {
	On     bool          `json:"on"`
	Paused []string      `json:"paused"` // assistants that cannot be asked at the moment
	Items  []memory.Item `json:"items"`
}

// memoryChange is a POST: the owner's change of a memory, or of 从对话里
// 自动记 (auto: the switch, auto_forget: one item, auto_clear: a folder's).
type memoryChange struct {
	team.MemoryChange
	On     bool   `json:"on"`
	Folder string `json:"folder"`
}

func (s *Service) changeMemory(ctx context.Context, c memoryChange) error {
	switch c.Action {
	case "auto":
		return s.consoleSetting(ctx, "auto_memory", map[bool]string{true: "1", false: "0"}[c.On])
	case "auto_forget":
		ok, err := memory.Delete(ctx, s.db, c.ID)
		if err == nil && !ok {
			return team.Invalid("这一条已经变了，刷新一下再试。")
		}
		return err
	case "auto_clear":
		return memory.Clear(ctx, s.db, c.Folder)
	}
	_, err := team.ChangeMemory(ctx, s.db, c.MemoryChange, s.now())
	return err
}

// MemoryTeam is a team the page can filter by.
type MemoryTeam struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Project string `json:"project"`
}

func (s *Server) memory(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	switch r.Method {
	case http.MethodGet:
	case http.MethodPost:
		var c memoryChange
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&c) != nil || dec.Decode(new(any)) != io.EOF {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求无效，请刷新页面后重试。"})
			return
		}
		if err := s.svc.changeMemory(ctx, c); err != nil {
			s.chatAnswer(w, nil, err)
			return
		}
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "不支持这个操作。"})
		return
	}
	ms, err := team.Memories(ctx, s.svc.db)
	if err != nil {
		s.chatAnswer(w, nil, err)
		return
	}
	ts, err := team.List(ctx, s.svc.db)
	if err != nil {
		s.chatAnswer(w, nil, err)
		return
	}
	auto, err := memory.All(ctx, s.svc.db)
	if err != nil {
		s.chatAnswer(w, nil, err)
		return
	}
	out := MemoryView{Memories: ms, Teams: []MemoryTeam{}, Auto: AutoMemory{On: !s.svc.Settings().NoAutoMemory, Paused: []string{}, Items: auto}}
	if out.Auto.On && s.svc.cfg.MemoryPaused != nil {
		out.Auto.Paused = append(out.Auto.Paused, s.svc.cfg.MemoryPaused()...)
	}
	for _, t := range ts {
		out.Teams = append(out.Teams, MemoryTeam{ID: t.ID, Name: t.Name, Project: t.Project})
	}
	writeJSON(w, http.StatusOK, out)
}

// retroAPI is a need's retro (复盘, 11-retro): GET ?task=; 404 when it has
// none yet.
const retroAPI = "/api/console/teams/retro"

func (s *Server) retro(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "不支持这个操作。"})
		return
	}
	id, _ := strconv.ParseInt(r.URL.Query().Get("task"), 10, 64)
	rt, err := team.RetroOf(r.Context(), s.svc.db, id)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "还没有复盘。"})
		return
	}
	if err != nil {
		s.chatAnswer(w, nil, err)
		return
	}
	writeJSON(w, http.StatusOK, rt)
}
