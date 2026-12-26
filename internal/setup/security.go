package setup

import (
	"context"
	"net/http"
	"time"

	"agentrelay/internal/policy"
	"agentrelay/internal/task"
)

// securityAPI is the 权限 page's 安全概览 (借鉴清单 48): the red lines, what
// this week's judging stopped and asked, and whether the audit records'
// hash chain holds. GET, read only, local.
const securityAPI = "/api/console/security"

// Security is the overview.
type Security struct {
	RedLines []string `json:"red_lines"` // never done, whatever the switches say
	// The last 7 days: refused by the rules, asked on the phone (and of
	// them declined), files kept from going out.
	Denied   int `json:"denied"`
	Asked    int `json:"asked"`
	Declined int `json:"declined"`
	Files    int `json:"files"`
	// FullAccess: 完全权限 is on, the red lines do not apply now.
	FullAccess bool            `json:"full_access"`
	Audit      task.AuditCheck `json:"audit"`
}

func (s *Service) security(ctx context.Context) (Security, error) {
	v := Security{RedLines: policy.RedLines()}
	since := s.now().Add(-7 * 24 * time.Hour).UnixMilli()
	err := s.db.QueryRowContext(ctx, `SELECT
 COALESCE(SUM(event_type='action_judged' AND decision='denied'),0),
 COALESCE(SUM(event_type='approval_requested'),0),
 COALESCE(SUM(event_type='approval_decided' AND decision IN ('declined','denied','expired')),0),
 COALESCE(SUM(event_type='file_sent' AND decision='refused'),0)
 FROM audit_event WHERE at>=?`, since).Scan(&v.Denied, &v.Asked, &v.Declined, &v.Files)
	if err != nil {
		return v, err
	}
	v.FullAccess = s.Settings().FullAccess
	v.Audit, err = s.tasks.VerifyAudit(ctx)
	return v, err
}

func (s *Server) securityView(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "不支持这个操作。"})
		return
	}
	v, err := s.svc.security(r.Context())
	if err != nil {
		s.svc.logf("security: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "读不到安全概览，刷新页面再试一次。"})
		return
	}
	writeJSON(w, http.StatusOK, v)
}
