package setup

import (
	"context"
	"database/sql"
	"errors"

	"agentrelay/internal/kiroconfig"
)

// Config file states on the 「已配置」 page (design「Kiro 执行器」工作区里的
// 钩子和 MCP 配置).
const (
	ConfigTrusted = "trusted" // let run, with the content it has now
	ConfigNew     = "new"     // never let run: Kiro does not start in this folder
	ConfigChanged = "changed" // let run once, changed since: Kiro does not start
	ConfigBlocked = "blocked" // cannot be let run (Problem says why)
)

// ConfigFile is a Kiro hook or MCP configuration file in the first folder of
// a Kiro workspace (kiro-cli's working directory, the only folder whose
// .kiro it loads).
type ConfigFile struct {
	kiroconfig.File
	State string `json:"state"`
}

// trustedConfig reads kiro_config_trust.
func (s *Service) trustedConfig(ctx context.Context) (map[string]string, error) {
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

// configFiles lists folder's configuration files with their states. A
// folder that cannot be scanned is reported as one blocked entry: Kiro does
// not start in it either.
func configFiles(folder string, trusted map[string]string) []ConfigFile {
	files, err := kiroconfig.Scan(folder)
	if err != nil {
		problem := "检查不了这个文件夹的 .kiro/hooks 和 .kiro/settings"
		if errors.Is(err, kiroconfig.ErrTooMany) {
			problem = "里面的文件太多，检查不了"
		}
		return []ConfigFile{{File: kiroconfig.File{Rel: ".kiro", Path: folder, Problem: problem}, State: ConfigBlocked}}
	}
	var out []ConfigFile
	for _, f := range files {
		c := ConfigFile{File: f}
		old, seen := trusted[f.Path]
		switch {
		case f.Problem != "":
			c.State = ConfigBlocked
		case seen && old == f.SHA256:
			c.State = ConfigTrusted
		case seen:
			c.State = ConfigChanged
		default:
			c.State = ConfigNew
		}
		out = append(out, c)
	}
	return out
}

// kiroFolder returns the first live folder of the live Kiro workspace id.
func (s *Service) kiroFolder(ctx context.Context, id int64) (string, error) {
	var path string
	err := s.db.QueryRowContext(ctx, `SELECT r.real_path FROM workspace w JOIN workspace_root r ON r.workspace_id = w.id
		WHERE w.id = ? AND w.removed_at IS NULL AND w.executor = 'kiro' AND r.removed_at IS NULL
		ORDER BY r.ordinal LIMIT 1`, id).Scan(&path)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrWorkspace{"这个工作区已经移除了"}
	}
	return path, err
}

// TrustConfig lets the configuration file at path, in the first folder of
// the Kiro workspace id, run with the content whose SHA-256 the page showed
// (sum). When the file changed after the page was drawn nothing is let run:
// the owner reads the new content first.
func (s *Service) TrustConfig(ctx context.Context, id int64, path, sum string) error {
	folder, err := s.kiroFolder(ctx, id)
	if err != nil {
		return err
	}
	return s.trustIn(ctx, folder, path, sum)
}

// trustIn lets the configuration file at path in folder run with the
// content whose SHA-256 is sum: TrustConfig for a workspace, and the first
// and third screens of the wizard for the folder they show.
func (s *Service) trustIn(ctx context.Context, folder, path, sum string) error {
	for _, c := range configFiles(folder, nil) {
		if c.Path != path {
			continue
		}
		switch {
		case c.Problem != "":
			return ErrWorkspace{c.Rel + c.Problem}
		case c.SHA256 != sum:
			return ErrWorkspace{c.Rel + " 刚刚改过，看一下新内容再允许"}
		}
		if _, err := s.db.ExecContext(ctx, `INSERT INTO kiro_config_trust (path, sha256, trusted_at) VALUES (?, ?, ?)
			ON CONFLICT (path) DO UPDATE SET sha256 = excluded.sha256, trusted_at = excluded.trusted_at`,
			c.Path, c.SHA256, s.nowMs()); err != nil {
			return err
		}
		s.logf("Kiro configuration let run: %s", c.Path)
		return nil
	}
	return ErrWorkspace{"这个文件已经不在了"}
}

// UntrustConfig takes back the permission for the configuration file at
// path in the first folder of the Kiro workspace id. Kiro then does not
// start in that folder while the file is there.
func (s *Service) UntrustConfig(ctx context.Context, id int64, path string) error {
	folder, err := s.kiroFolder(ctx, id)
	if err != nil {
		return err
	}
	if !within(path, folder) {
		return ErrWorkspace{"这个文件不在这个工作区里"}
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM kiro_config_trust WHERE path = ?`, path); err != nil {
		return err
	}
	s.logf("Kiro configuration no longer let run: %s", path)
	return nil
}

// pendingConfig is folder's configuration files that keep Kiro from
// starting there: never let run, changed since, or not able to be let run.
func (s *Service) pendingConfig(ctx context.Context, folder string) []ConfigFile {
	trusted, err := s.trustedConfig(ctx)
	if err != nil {
		return nil
	}
	var out []ConfigFile
	for _, c := range configFiles(folder, trusted) {
		if c.State != ConfigTrusted {
			out = append(out, c)
		}
	}
	return out
}
