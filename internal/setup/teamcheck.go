package setup

import (
	"encoding/json"
	"io"
	"net/http"

	"agentrelay/internal/team"
)

// teamCheckAPI is 交给研发 and 先不管 on a long-term team's report in the
// console (the same as the phone card's buttons): local, no model.
const teamCheckAPI = "/api/console/teams/check"

type checkDecide struct {
	Check  int64  `json:"check"`
	Option string `json:"option"`
	Key    string `json:"key"`
}

func (s *Server) teamCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "不支持这个操作。"})
		return
	}
	var in checkDecide
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF || in.Check <= 0 || (in.Option != team.CheckToDev && in.Option != team.CheckSkip) || len(in.Key) < 8 || len(in.Key) > 64 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求无效，请刷新页面后重试。"})
		return
	}
	_, text, err := team.CheckDecide(r.Context(), s.svc.db, in.Check, in.Option, "console-"+in.Key, s.svc.TeamEnv)
	if err != nil {
		s.svc.logf("team check %d: %v", in.Check, err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "没能处理，请稍后再试。"})
		return
	}
	s.svc.WakeTeam()
	writeJSON(w, http.StatusOK, map[string]string{"text": text})
}
