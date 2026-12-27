package custommodel

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"
)

// Periods of the monitor (design 「余额和健康」): the model lists every
// minute, DeepSeek's balance every 10 minutes.
const (
	HealthEvery  = time.Minute
	BalanceEvery = 10 * time.Minute
	// FailuresShown is how many checks in a row must fail before a model
	// is shown as not working.
	FailuresShown = 2
)

// State is how a model is doing, for /status, the daily status and the
// console.
type State struct {
	ID   string
	Name string
	// Complete: an address and, when remote, a key (Store.Complete).
	Complete bool
	// Err is the last check's error once FailuresShown checks in a row
	// failed; nil while it works (or failed only once).
	Err *Error
	// Balance is DeepSeek's, nil for other providers or before it was read.
	Balance *Balance
}

// Text is the state as /status writes it after the name (05-phone):
// 「余额 ¥110.00」「能用」「连不上：本机的模型服务没开」.
func (s State) Text() string {
	switch {
	case !s.Complete:
		return "没配完整：没填接口地址或 API key"
	case s.Err != nil:
		return s.Err.Short()
	case s.Balance != nil && !s.Balance.Available:
		return "余额不足，充值后才能用"
	case s.Balance != nil:
		return "余额 " + s.Balance.Amount()
	}
	return "能用"
}

// Short is the reason in a few words, for a status line.
func (e *Error) Short() string {
	switch e.Kind {
	case ErrKey:
		return "API key 不对或已失效"
	case ErrBalance:
		return "余额不足，充值后才能用"
	case ErrModel:
		return "模型在供应商那里不存在"
	case ErrUnreachable:
		if e.Local {
			return "连不上：本机的模型服务没开"
		}
		return "连不上：检查网络和代理"
	case ErrIncompatible:
		return "返回格式不对：检查接口地址和「自定义协议」"
	}
	return "供应商那边出错了"
}

// Amount is the balance with its currency sign: ¥110.00.
func (b Balance) Amount() string {
	switch b.Currency {
	case "CNY":
		return "¥" + b.Total
	case "USD":
		return "$" + b.Total
	}
	return b.Currency + " " + b.Total
}

// Monitor checks the models in the background and keeps their states.
type Monitor struct {
	Store *Store
	HTTP  *http.Client
	Retry Retry // zero: no retries (the next check comes soon)
	Now   func() time.Time
	Logf  func(format string, args ...any)

	mu       sync.Mutex
	fails    map[string]int    // by account: checks failed in a row
	lastErr  map[string]*Error // by account
	balance  map[string]Balance
	balAt    map[string]time.Time
	checking bool
}

// account is what one check covers: models with the same address and key.
func account(m Model) string { return m.BaseURL + "\x00" + m.KeyAccount() }

func (mo *Monitor) now() time.Time {
	if mo.Now != nil {
		return mo.Now()
	}
	return time.Now()
}

// Check reads every account's model list once, and DeepSeek's balance when
// it is BalanceEvery old (always with force: 「再查一次」).
func (mo *Monitor) Check(ctx context.Context, force bool) {
	mo.mu.Lock()
	if mo.checking {
		mo.mu.Unlock()
		return
	}
	mo.checking = true
	if mo.fails == nil {
		mo.fails, mo.lastErr, mo.balance, mo.balAt = map[string]int{}, map[string]*Error{}, map[string]Balance{}, map[string]time.Time{}
	}
	mo.mu.Unlock()
	defer func() {
		mo.mu.Lock()
		mo.checking = false
		mo.mu.Unlock()
	}()
	st, err := mo.Store.Load()
	if err != nil {
		return
	}
	seen := map[string]bool{}
	for _, m := range st.Models {
		acct := account(m)
		if seen[acct] || !mo.Store.Complete(m) || m.Base() == "" {
			continue
		}
		seen[acct] = true
		c := &Client{HTTP: mo.HTTP, Key: mo.Store.Key(m), Retry: mo.Retry}
		_, err := c.Models(ctx, m.Base())
		if ctx.Err() != nil {
			return
		}
		var e *Error
		mo.mu.Lock()
		if errors.As(err, &e) {
			mo.fails[acct]++
			mo.lastErr[acct] = e
		} else {
			mo.fails[acct], mo.lastErr[acct] = 0, nil
		}
		due := force || mo.now().Sub(mo.balAt[acct]) >= BalanceEvery
		mo.mu.Unlock()
		if err != nil && mo.Logf != nil {
			mo.Logf("custommodel: check %s: %v", m.ID, err)
		}
		if m.Provider != DeepSeek || err != nil || !due {
			continue
		}
		b, err := c.Balance(ctx, m.Base())
		mo.mu.Lock()
		if err == nil {
			mo.balance[acct], mo.balAt[acct] = b, mo.now()
		}
		mo.mu.Unlock()
	}
}

// Run checks every HealthEvery until ctx ends.
func (mo *Monitor) Run(ctx context.Context) {
	t := time.NewTicker(HealthEvery)
	defer t.Stop()
	for {
		mo.Check(ctx, false)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// States are every model's state, in the configuration's order.
func (mo *Monitor) States() []State {
	st, err := mo.Store.Load()
	if err != nil {
		return nil
	}
	mo.mu.Lock()
	defer mo.mu.Unlock()
	out := make([]State, 0, len(st.Models))
	for _, m := range st.Models {
		s := State{ID: m.ID, Name: m.Name, Complete: mo.Store.Complete(m)}
		acct := account(m)
		if mo.fails[acct] >= FailuresShown {
			s.Err = mo.lastErr[acct]
		}
		if b, ok := mo.balance[acct]; ok && m.Provider == DeepSeek {
			b := b
			s.Balance = &b
		}
		out = append(out, s)
	}
	return out
}

// Balance is the first DeepSeek balance read, for the console's top bar
// and the result cards; ok false when none was.
func (mo *Monitor) Balance() (Balance, bool) {
	for _, s := range mo.States() {
		if s.Balance != nil {
			return *s.Balance, true
		}
	}
	return Balance{}, false
}
