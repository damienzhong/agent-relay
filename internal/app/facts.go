package app

import (
	"context"
	"database/sql"

	"agentrelay/internal/doctor"
	"agentrelay/internal/machine"
	"agentrelay/internal/netproxy"
	"agentrelay/internal/ops"
	"agentrelay/internal/setup"
)

// statusFacts are the status lines' facts (ops.Facts) of this moment: the
// system proxy the AI assistants get, Kiro's model setting, whether Kiro
// IDE runs and the power source.
func statusFacts(ctx context.Context, db *sql.DB, st setup.Settings) ops.Facts {
	f := ops.Facts{Proxy: setup.ProxyFor(ctx, st, netproxy.System).HTTPS, AutoModel: !st.NoAutoModel, Power: doctor.PowerNow(ctx).Text}
	var model sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT model FROM executor_profile WHERE executor='kiro' ORDER BY id DESC LIMIT 1`).Scan(&model); err == nil {
		f.Model = model.String
	}
	if running, known := machine.KiroIDERunning(ctx); known {
		f.IDE = &running
	}
	return f
}
