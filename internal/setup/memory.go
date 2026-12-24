package setup

import (
	"encoding/json"
	"io"
	"net/http"

	"agentrelay/internal/team"
)

// memoryAPI is 记忆与规矩 (v7 第 8 步, 12-memory): GET lists the global and
// the teams' memories and the proposals; POST is the owner's change (add,
// edit, forget, accept, reject). Local, no model.
const memoryAPI = "/api/console/memory"

// MemoryView is the page's data.
type MemoryView struct {
	Memories []team.Rule  `json:"memories"`
	Teams    []MemoryTeam `json:"teams"`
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
		var c team.MemoryChange
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&c) != nil || dec.Decode(new(any)) != io.EOF {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求无效，请刷新页面后重试。"})
			return
		}
		if _, err := team.ChangeMemory(ctx, s.svc.db, c, s.svc.now()); err != nil {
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
	out := MemoryView{Memories: ms, Teams: []MemoryTeam{}}
	for _, t := range ts {
		out.Teams = append(out.Teams, MemoryTeam{ID: t.ID, Name: t.Name, Project: t.Project})
	}
	writeJSON(w, http.StatusOK, out)
}
