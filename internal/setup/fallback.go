package setup

import (
	"context"
	"errors"
	"strings"
	"time"
)

// directModelsTTL is how long the models without a proxy are reused.
const directModelsTTL = time.Hour

// DirectModels are the Kiro models the account gives when kiro-cli goes
// out without a proxy (--list-models with no proxy variables): what a task
// can run on while the proxy is down (kiro-bridge's FALLBACK_MODEL). "auto"
// is left out: it picks Claude models on the server. Nil when there is no
// Kiro line or kiro-cli cannot tell.
func (s *Service) DirectModels(ctx context.Context) []string {
	s.mu.Lock()
	if s.direct != nil && time.Since(s.directAt) < directModelsTTL {
		out := append([]string(nil), s.direct...)
		s.mu.Unlock()
		return out
	}
	s.mu.Unlock()
	var cli string
	err := s.db.QueryRowContext(ctx, `SELECT e.cli_path FROM setup_profile p JOIN executor_profile e ON e.id = p.executor_profile_id
		WHERE p.effective=1 AND e.executor='kiro' ORDER BY p.id LIMIT 1`).Scan(&cli)
	if err != nil {
		return nil
	}
	env := []string{"HOME=" + s.cfg.Home, "USER=" + s.cfg.User, "LOGNAME=" + s.cfg.User, "PATH=" + s.loginPath(),
		"TMPDIR=" + s.cfg.TmpDir, "LANG=" + s.lang(), "KIRO_HOME=" + s.kiroHome()}
	res, err := s.run(ctx, time.Minute, s.cfg.Home, cli, []string{"chat", "--list-models", "--format", "json"}, env)
	if err != nil || res.Exit != 0 {
		s.logf("models without a proxy: %v (exit %d)", err, res.Exit)
		return nil
	}
	models, err := parseModels([]byte(res.Stdout))
	if err != nil {
		s.logf("models without a proxy: %v", err)
		return nil
	}
	out := FallbackChoices(models)
	s.mu.Lock()
	s.direct, s.directAt = out, time.Now()
	s.mu.Unlock()
	return append([]string(nil), out...)
}

// FallbackChoices are the models of a list that can stand in while the
// proxy is down: not Claude (Kiro gives Claude only through the proxy on
// this Mac) and not auto.
func FallbackChoices(models []Model) []string {
	var out []string
	for _, m := range models {
		id := strings.ToLower(m.ID)
		if id == "" || id == "auto" || strings.HasPrefix(id, "claude") {
			continue
		}
		out = append(out, m.ID)
	}
	return out
}

// SetProxyFallback sets 「代理断了时临时用哪个模型」 from the chat (a
// button on the 代理断了 notice, or 「临时用 <模型>」): model "" is 不换.
// The change is audited; the chat's reply says it, so no notice.
func (s *Service) SetProxyFallback(ctx context.Context, model string) error {
	model = strings.TrimSpace(model)
	if model != "" && !modelIDRE.MatchString(model) {
		return errors.New("setup: not a model id")
	}
	if err := s.state.update(func(p *persisted) { p.Settings.ProxyFallback = model }); err != nil {
		return err
	}
	if err := s.tasks.AuditSetting(ctx, "proxy_fallback", "代理断了时临时用的模型", fallbackShown(model)); err != nil {
		s.logf("audit setting: %v", err)
	}
	return nil
}

func fallbackShown(model string) string {
	if model == "" {
		return "不换"
	}
	return model
}
