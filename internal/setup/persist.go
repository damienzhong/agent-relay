package setup

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

const stateFileName = "setup-state.json"

// Flow is what the wizard is configuring. It records choices, never a step:
// the current step is derived from the check results.
type Flow struct {
	// Channel is the channel of the line being set up; "" when the wizard
	// is not configuring a line (the configured view, or Executor mode).
	Channel string `json:"channel,omitempty"`
	// Executor is the executor chosen on 「选 AI 助手」.
	Executor string `json:"executor,omitempty"`
	// ModelRef is the custom model chosen (Executor custom): its internal ID.
	ModelRef string `json:"model_ref,omitempty"`
	// ExecutorOnly: the configured view sent the owner to 「连接 AI 助手」 to
	// install or log in another executor; only that stage is shown.
	ExecutorOnly bool `json:"executor_only,omitempty"`
	// Adding: 「添加另一个聊天工具」 from the configured view; the wizard
	// starts at 「选聊天工具」 even though a line is active.
	Adding bool `json:"adding,omitempty"`
	// Reconfigure: 「重新配置应用」 on this line (its setup_profile ID) of
	// Channel; only that channel's credential step is shown, and the rest
	// of its steps when another app was entered (R3.5).
	Reconfigure int64 `json:"reconfigure,omitempty"`
}

// persisted is the setup state file. It holds what the database has no
// place for: choices, recorded confirmations, link marks, check results
// for display, masked credentials and the settings.
type persisted struct {
	Flow    Flow              `json:"flow"`
	Records map[string]Result `json:"records,omitempty"` // step key → last check result
	Opened  map[string]int64  `json:"opened,omitempty"`  // step key → when its external link was opened
	Acks    map[string]int64  `json:"acks,omitempty"`    // confirmations without a check (欢迎, 我知道了, 模型)
	Masked  map[string]string `json:"masked,omitempty"`  // "<channel>/<step>/<field>" → "••••abcd"
	// Chosen is the CLI the owner picked with 「选择可执行文件…」.
	Chosen   map[string]string `json:"chosen,omitempty"`
	Settings Settings          `json:"settings"`
	// Defaults is the settings' defaults version (see openState).
	Defaults int         `json:"defaults,omitempty"`
	Notify   NotifyState `json:"notify"`
	// FirstLine is the binding of the first line that became active, the
	// default notification chat.
	FirstLine int64 `json:"first_line,omitempty"`
}

// NotifyState is the notification permission, asked for only on 「提醒我」.
type NotifyState struct {
	Asked   bool `json:"asked"`
	Granted bool `json:"granted"`
}

// stateFile keeps persisted in memory and writes it atomically (0600) on
// every change.
type stateFile struct {
	path string
	mu   sync.Mutex
	p    persisted
}

func openState(path string) (*stateFile, error) {
	f := &stateFile{path: path}
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		// A new install: approving one action lets only that one through;
		// 「同意一次后，这一轮里别的『先问你』也直接做」 is the owner's to turn
		// on. Installs from before keep what they had.
		f.p.Settings.NoRoundGrant = true
	case err != nil:
		return nil, fmt.Errorf("setup: read state: %w", err)
	default:
		if err := json.Unmarshal(b, &f.p); err != nil {
			return nil, fmt.Errorf("setup: state file %s is damaged: %w", filepath.Base(path), err)
		}
	}
	// The IDE push is on by default (R9.3). Off in a file from before was
	// only "never set": the first save records Defaults, and from then on
	// the owner's choice stands. The IDE push writes no hook file until the
	// owner confirms them on the setup page. The daily status is off by
	// default since version 3 (the owner asks with /status or the Lark
	// menu's 状态 instead); a file from before has it turned off once.
	if f.p.Defaults < 2 {
		f.p.Settings.IDEPush = true
	}
	if f.p.Defaults < settingsDefaults {
		f.p.Settings.DailyStatus = false
		f.p.Defaults = settingsDefaults
	}
	return f, nil
}

// settingsDefaults is the version of the settings' defaults the state holds.
const settingsDefaults = 3

func (f *stateFile) read(fn func(p *persisted)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(&f.p)
}

// update applies fn and writes the file; on a write error the change is
// kept in memory and the error returned.
func (f *stateFile) update(fn func(p *persisted)) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(&f.p)
	b, err := json.MarshalIndent(&f.p, "", "  ")
	if err != nil {
		return err
	}
	tmp := f.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return fmt.Errorf("setup: write state: %w", err)
	}
	if err := os.Rename(tmp, f.path); err != nil {
		return fmt.Errorf("setup: write state: %w", err)
	}
	return nil
}

func (s *Service) record(key string, r Result) error {
	return s.state.update(func(p *persisted) {
		if p.Records == nil {
			p.Records = map[string]Result{}
		}
		p.Records[key] = r
	})
}

// recordFor records an install or login result only while the flow is
// still on the executor it was checked for: a check that ends after the
// owner chose another executor would show its result on the other's step.
func (s *Service) recordFor(key, executor string, r Result) error {
	return s.state.update(func(p *persisted) {
		if p.Flow.Executor != executor {
			return
		}
		if p.Records == nil {
			p.Records = map[string]Result{}
		}
		p.Records[key] = r
	})
}

// recordForCLI is recordFor for a login check: it also drops the result
// when the program the check ran (the detection's best) is no longer the
// one detected, because the owner picked another while it ran (a slow
// whoami of the kiro-cli found before landed after a not-logged-in one was
// picked, and the login step showed ✓).
func (s *Service) recordForCLI(key, executor, cli string, r Result) error {
	if s.bestCLI(executor) != cli {
		return nil
	}
	return s.recordFor(key, executor, r)
}

// bestCLI is the program the AI steps check: the last detection's best.
func (s *Service) bestCLI(executor string) string {
	if d, ok := s.lastDetection(executor); ok {
		if b := d.Best(); b != nil {
			return b.RealPath
		}
	}
	return ""
}

// executorStep reports the steps whose results belong to the flow's
// executor.
func executorStep(key string) bool { return key == stepInstall || key == stepLogin }

func (s *Service) lastResult(key string) (Result, bool) {
	var r Result
	var ok bool
	s.state.read(func(p *persisted) { r, ok = p.Records[key] })
	return r, ok
}

func (s *Service) forget(keys ...string) error {
	return s.state.update(func(p *persisted) {
		for _, k := range keys {
			delete(p.Records, k)
			delete(p.Opened, k)
		}
	})
}

func (s *Service) ack(key string) error {
	return s.state.update(func(p *persisted) {
		if p.Acks == nil {
			p.Acks = map[string]int64{}
		}
		p.Acks[key] = s.nowMs()
	})
}

func (s *Service) acked(key string) bool {
	var ok bool
	s.state.read(func(p *persisted) { _, ok = p.Acks[key] })
	return ok
}

func (s *Service) flow() Flow {
	var f Flow
	s.state.read(func(p *persisted) { f = p.Flow })
	return f
}

func (s *Service) setFlow(fn func(f *Flow)) error {
	return s.state.update(func(p *persisted) {
		prev := p.Flow.Executor
		fn(&p.Flow)
		if p.Flow.Executor != prev {
			// The install and login results were the previous executor's;
			// the steps check again for this one.
			delete(p.Records, stepInstall)
			delete(p.Records, stepLogin)
			delete(p.Records, stepRunCheck)
		}
	})
}
