package setup

import (
	"context"
	"net/http"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/team"
)

// toolModelsAPI is the member page's model list: GET ?tool=claude or codex,
// &refresh=1 to ask the CLI again. The CLI answers it by itself; no message
// is sent and no quota used.
const toolModelsAPI = "/api/console/models"

// toolModelsTTL is how long a list is shown without asking the CLI again.
const toolModelsTTL = 10 * time.Minute

type toolModels struct {
	list []executor.Model
	at   time.Time
}

// ToolModels is the page's answer.
type ToolModels struct {
	Tool   string           `json:"tool"`
	Models []executor.Model `json:"models"`
	// Error says why there is no list; a model ID can still be typed.
	Error string `json:"error,omitempty"`
}

func (s *Service) toolModels(ctx context.Context, tool string, refresh bool) ToolModels {
	v := ToolModels{Tool: tool, Models: []executor.Model{}}
	s.mu.Lock()
	c, ok := s.tools[tool]
	s.mu.Unlock()
	if ok && !refresh && s.now().Sub(c.at) < toolModelsTTL {
		v.Models = c.list
		return v
	}
	name := displayName(tool)
	var on bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM executor_profile WHERE executor=? AND login_state='passed')`, tool).Scan(&on); err != nil || !on || s.cfg.ListModels == nil {
		v.Error = "还没有连接 " + name + "，读不到模型列表。先去「连接」里接上它，或者手动填模型 ID。"
		return v
	}
	list, err := s.cfg.ListModels(ctx, tool)
	if err != nil {
		s.logf("models of %s: %v", tool, err)
		v.Error = "没能从 " + name + " 读到模型列表，可能是网络或代理没连上。可以再试一次，或者手动填模型 ID。"
		return v
	}
	s.mu.Lock()
	s.tools[tool] = toolModels{list: list, at: s.now()}
	s.mu.Unlock()
	v.Models = list
	return v
}

func (s *Server) toolModels(w http.ResponseWriter, r *http.Request) {
	tool := r.URL.Query().Get("tool")
	if r.Method != http.MethodGet || tool != Claude && tool != Codex {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求无效，请刷新页面后重试。"})
		return
	}
	writeJSON(w, http.StatusOK, s.svc.toolModels(r.Context(), tool, r.URL.Query().Get("refresh") != ""))
}

// checkEffort checks a Claude Code or Codex member's effort against the list
// the CLI gave last: an effort the model does not take is refused. A model
// that is not in the list was typed by hand and goes through; the CLI says
// so when it does not know it (invalid_model). It never starts a CLI.
func (s *Service) checkEffort(m team.Member) error {
	if m.Effort == "" {
		return nil
	}
	if !executor.ValidEffort(m.Effort) {
		return team.Invalid("请重新选择思考强度。")
	}
	s.mu.Lock()
	list := s.tools[m.Tool].list
	s.mu.Unlock()
	for _, x := range list {
		if x.ID != m.Model && !(m.Model == "" && x.Default) || x.Takes(m.Effort) {
			continue
		}
		if len(x.Efforts) == 0 {
			return team.Invalid("「" + x.Name + "」不能调思考强度，请改回「默认」。")
		}
		return team.Invalid("「" + x.Name + "」没有「" + m.Effort + "」这一档思考强度，请重新选择。")
	}
	return nil
}
