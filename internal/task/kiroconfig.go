package task

import "context"

// TrustedKiroConfig returns the Kiro hook and MCP configuration files the
// owner let run on the setup page: each file's absolute path mapped to the
// SHA-256 of the content the owner saw (kiro_config_trust, migration 0005).
func (s *Store) TrustedKiroConfig(ctx context.Context) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT path, sha256 FROM kiro_config_trust`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var p, sum string
		if err := rows.Scan(&p, &sum); err != nil {
			return nil, err
		}
		out[p] = sum
	}
	return out, rows.Err()
}
