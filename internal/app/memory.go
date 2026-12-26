package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"agentrelay/internal/executor"
	"agentrelay/internal/executor/claude"
	"agentrelay/internal/executor/codexapp"
	"agentrelay/internal/executor/kiro"
	"agentrelay/internal/memory"
	"agentrelay/internal/modelroute"
	"agentrelay/internal/setup"
)

// memoryAsk is memory.Worker's Ask: one tool-less turn of the
// conversation's own assistant, with the CLI and login its runs use, in an
// empty folder of the application data directory.
type memoryAsk struct {
	kiro     *profileKiro
	codex    *profileCodex
	claude   *profileClaude
	env      func(ctx context.Context) executor.Env
	settings func() setup.Settings
	dataDir  string
}

func (m *memoryAsk) ask(ctx context.Context, j memory.Job, prompt string) (executor.Answer, error) {
	env := m.env(ctx)
	if j.LoginPath != "" {
		env.Path = j.LoginPath
	}
	id := executor.ID(j.Executor)
	if id == kiro.ID {
		if m.kiro == nil {
			return executor.Answer{}, fmt.Errorf("app: no executor %s", id)
		}
		req := executor.Request{Run: j.Run, Env: env}
		ids, _, err := m.kiro.ListModels(ctx, req)
		if err != nil {
			return executor.Answer{}, err
		}
		return m.kiro.Ask(ctx, req, prompt, cheapest(ids, m.settings()), "low")
	}
	base := filepath.Join(m.dataDir, "memory-ask")
	if err := os.MkdirAll(base, 0o700); err != nil {
		return executor.Answer{}, err
	}
	dir, err := os.MkdirTemp(base, "ask-")
	if err != nil {
		return executor.Answer{}, err
	}
	defer os.RemoveAll(dir)
	switch {
	case id == codexapp.ID && m.codex != nil:
		return m.codex.Ask(ctx, j.Run, env, dir, prompt, "", "low")
	case id == claude.ID && m.claude != nil:
		return m.claude.Ask(ctx, j.Run, env, dir, prompt, "haiku", "")
	}
	return executor.Answer{}, fmt.Errorf("app: no executor %s", id)
}

// cheapest is the smallest Kiro model of ids within the owner's allowed
// models, "" (kiro-cli's default) when none is known by its tier.
func cheapest(ids []string, st setup.Settings) string {
	if !st.NoAutoModel && len(st.ModelsAllowed) > 0 {
		in := slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return !slices.Contains(st.ModelsAllowed, id) })
		if len(in) > 0 {
			ids = in
		}
	}
	for _, t := range []modelroute.Tier{modelroute.Haiku, modelroute.Sonnet, modelroute.Opus} {
		if m := modelroute.Model(ids, t); m != "" {
			return m
		}
	}
	return ""
}
