// Package custommodel holds the owner's custom models (design 第 3–6 版
// 「自定义模型」): models AgentRelay talks to itself over an OpenAI
// compatible /chat/completions API, DeepSeek first. Each model is an AI
// assistant of its own, shown everywhere by the name the owner gave it
// (第 6 版); lines, team members and tasks store its internal ID, so a
// rename shows at once and changes no binding.
//
// API keys never go into the configuration file: they live in the secret
// store (Keychain), one per provider account.
package custommodel

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"unicode/utf8"
)

// Provider is where a model is served. Every custom model is added the
// same way, over an OpenAI compatible API (an address, a key, a model
// name); the provider is read from the address (ProviderOf), only for
// what one service has more of: DeepSeek's balance, links and known
// capabilities, and no key on this Mac.
type Provider string

const (
	// DeepSeek: the address is DeepSeek's (DeepSeekHost).
	DeepSeek Provider = "deepseek"
	// Local is Ollama or another OpenAI compatible service on this Mac: no
	// key needed.
	Local Provider = "local"
	// Custom is any other address.
	Custom Provider = "custom"
)

// DeepSeek's addresses.
const (
	DeepSeekBase = "https://api.deepseek.com"
	DeepSeekHost = "api.deepseek.com"
	// DeepSeekKeyPage is where the owner gets a key.
	DeepSeekKeyPage = "https://platform.deepseek.com/api_keys"
	// DeepSeekTopUp is DeepSeek's top-up page, linked when the balance runs out.
	DeepSeekTopUp = "https://platform.deepseek.com/top_up"
)

// ProviderOf reads the provider from a cleaned address (CleanURL).
func ProviderOf(base string) Provider {
	u, err := url.Parse(base)
	switch {
	case err == nil && strings.EqualFold(u.Hostname(), DeepSeekHost):
		return DeepSeek
	case IsLocalURL(base):
		return Local
	}
	return Custom
}

// Where is where a model is served, as the console writes it next to the
// model ID: DeepSeek, 本机, or the address's host.
func Where(m Model) string {
	if m.Provider == Custom {
		if u, err := url.Parse(m.BaseURL); err == nil && u.Host != "" {
			return u.Host
		}
	}
	return ProviderName(m.Provider)
}

// ProviderName is how a provider is written in the console and on cards.
func ProviderName(p Provider) string {
	switch p {
	case DeepSeek:
		return "DeepSeek"
	case Local:
		return "本机"
	}
	return "自定义"
}

// Caps are a model's capability marks.
type Caps struct {
	Tools    bool `json:"tools"`
	Images   bool `json:"images"`
	Thinking bool `json:"thinking"`
	// Efforts are the thinking efforts the model takes, "off" first when
	// thinking can be turned off. Empty: no effort to choose.
	Efforts []string `json:"efforts,omitempty"`
	// Context is the context window in tokens, 0 unknown.
	Context int `json:"context,omitempty"`
}

// Model is one custom model: one AI assistant shown by Name.
type Model struct {
	// ID is the internal ID lines, members and tasks store. It never
	// changes.
	ID   string `json:"id"`
	Name string `json:"name"`
	// BaseURL is where requests go (see Endpoint); Provider is read from
	// it (ProviderOf).
	Provider Provider `json:"provider"`
	BaseURL  string   `json:"base_url"`
	// Model is the provider's model ID, for example deepseek-flash. It is
	// shown in the console only (第 6 版: 模型 ID 只在控制台显示).
	Model string `json:"model"`
	Caps  Caps   `json:"caps"`
	// Effort is the model's thinking effort, "" for the model's own
	// default. Team members follow it unless they set their own.
	Effort    string `json:"effort,omitempty"`
	MaxOutput int    `json:"max_output,omitempty"`
}

// Endpoint is the URL chat requests go to: the base address with
// /chat/completions (the OpenAI protocol).
func (m Model) Endpoint() string {
	return strings.TrimSuffix(m.BaseURL, "/") + "/chat/completions"
}

// Base is the address /models and /user/balance hang off.
func (m Model) Base() string {
	return strings.TrimSuffix(m.BaseURL, "/")
}

// NeedsKey reports whether the model needs an API key: DeepSeek's, and a
// custom address that is not on this Mac. A custom local one may still
// have one.
func (m Model) NeedsKey() bool {
	return m.Provider == DeepSeek || m.Provider == Custom && !IsLocalURL(m.BaseURL)
}

// KeyAccount is the secret store account of the model's API key. Models
// of one provider share it (design: 同一个供应商的多个模型共用一份 key):
// DeepSeek's is "deepseek", a custom address's is its host.
func (m Model) KeyAccount() string {
	if m.Provider == DeepSeek {
		return string(DeepSeek)
	}
	u, err := url.Parse(m.BaseURL)
	if err != nil || u.Host == "" {
		return ""
	}
	return "custom:" + strings.ToLower(u.Host)
}

// KeyService is the secret store service of custom model keys.
const KeyService = "agentrelay.custommodel"

// MaxNameLen is the longest name, in characters (第 5 版: 24 个字以内).
const MaxNameLen = 24

// Name problems, worded for the owner (shown next to the name field).
var (
	ErrNameEmpty = errors.New("名字不能空着，起一个你认得出的，比如「DeepSeek 主力」")
	ErrNameLong  = fmt.Errorf("名字最多 %d 个字，短一点", MaxNameLen)
	ErrNameTaken = errors.New("已经有一个叫这个名字的 AI 助手了，换一个")
)

// reservedNames are the other AI assistants' names: a custom model sits
// next to them (第 6 版: 和 Kiro、OpenAI Codex 平级), so it cannot take one.
var reservedNames = []string{"Kiro", "OpenAI Codex", "Codex", "Claude Code", "按任务自动选"}

// CleanName trims a typed name and folds runs of white space into one
// space.
func CleanName(s string) string { return strings.Join(strings.Fields(s), " ") }

// CheckName checks a cleaned name against the rules: required, at most
// MaxNameLen characters, not another assistant's name (case is ignored).
// self is the model being renamed, "" for a new one.
func CheckName(name string, models []Model, self string) error {
	if name == "" {
		return ErrNameEmpty
	}
	if utf8.RuneCountInString(name) > MaxNameLen {
		return ErrNameLong
	}
	for _, r := range reservedNames {
		if strings.EqualFold(r, name) {
			return ErrNameTaken
		}
	}
	for _, m := range models {
		if m.ID != self && strings.EqualFold(m.Name, name) {
			return ErrNameTaken
		}
	}
	return nil
}

// SuggestName is the name a newly added model gets: the provider's name
// for the first one (第 6 版: 第一次的名字自动填「DeepSeek」), the model ID
// for a custom one, with " 2", " 3" … when it is taken.
func SuggestName(p Provider, model string, models []Model) string {
	base := ProviderName(p)
	if p != DeepSeek && model != "" {
		base = model
	}
	if r := []rune(base); len(r) > MaxNameLen-3 {
		base = string(r[:MaxNameLen-3])
	}
	name := base
	for i := 2; CheckName(name, models, "") != nil; i++ {
		// The base gives way to the number, so the name stays within
		// MaxNameLen however many there are.
		suffix := fmt.Sprintf(" %d", i)
		b := []rune(base)
		if n := MaxNameLen - len(suffix); len(b) > n {
			b = b[:n]
		}
		name = string(b) + suffix
	}
	return name
}

// CleanKey trims a pasted key and drops a leading "Bearer "; a lone
// "Bearer" is no key.
func CleanKey(s string) string {
	s = strings.TrimSpace(s)
	if strings.EqualFold(s, "bearer") {
		return ""
	}
	if len(s) >= 7 && strings.EqualFold(s[:7], "bearer ") {
		s = strings.TrimSpace(s[7:])
	}
	return s
}

// ErrBadURL: the address cannot be used, worded for the owner.
var ErrBadURL = errors.New("接口地址不对：要写成 https://api.example.com/v1 这样的网址")

// CleanURL tidies a typed address. Without a scheme https:// is added
// (http:// for this Mac's addresses). A trailing /chat/completions, the
// query and the fragment are dropped (Endpoint adds the path back), so the
// base and the full address both work.
func CleanURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", ErrBadURL
	}
	if !strings.Contains(s, "://") {
		scheme := "https://"
		if IsLocalURL("http://" + s) {
			scheme = "http://"
		}
		s = scheme + s
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil {
		return "", ErrBadURL
	}
	u.Fragment = ""
	u.RawQuery = ""
	u.Path = strings.TrimSuffix(strings.TrimSuffix(u.Path, "/"), "/chat/completions")
	u.RawPath = ""
	return strings.TrimSuffix(u.String(), "/"), nil
}

// IsLocalURL reports whether the address is on this Mac: localhost or a
// loopback IP. Those never go through the proxy and need no key.
func IsLocalURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// knownCaps are the capability marks of the preset providers' models, by
// model ID prefix, used when the model list does not carry them.
func knownCaps(p Provider, model string) (Caps, bool) {
	if p == DeepSeek && strings.HasPrefix(model, "deepseek") {
		// DeepSeek's Models & Pricing: 1M context for both; only the
		// flash model takes images (deepseek-v4-pro: Vision not supported).
		return Caps{Tools: true, Images: strings.Contains(model, "flash"), Thinking: true,
			Efforts: []string{"off", "low", "high", "max"}, Context: 1_000_000}, true
	}
	return Caps{}, false
}

// DefaultEffort is the effort a model starts with: high when it has it
// (design: DeepSeek 默认 high), else none.
func DefaultEffort(c Caps) string {
	for _, e := range c.Efforts {
		if e == "high" {
			return e
		}
	}
	return ""
}

// Family is the series a model ID belongs to, for replacing a model the
// provider took down: the ID up to its last "-" segment that starts with a
// digit or a "v", else up to the last "-" (deepseek-flash-0901 → deepseek-flash,
// deepseek-flash → deepseek).
func Family(model string) string {
	parts := strings.Split(model, "-")
	for i := len(parts) - 1; i > 0; i-- {
		p := parts[i]
		if p != "" && (p[0] >= '0' && p[0] <= '9' || p[0] == 'v' && len(p) > 1 && p[1] >= '0' && p[1] <= '9') {
			return strings.Join(parts[:i], "-")
		}
	}
	if i := strings.LastIndex(model, "-"); i > 0 {
		return model[:i]
	}
	return model
}

// Replacement picks the model of the same series to use when model is not
// in the provider's list any more (design 「模型下线」): the longest-named
// series match, the newest-looking (last in sort order) among equals. ""
// when none shares the series.
func Replacement(model string, available []string) string {
	fam := Family(model)
	best := ""
	for _, a := range available {
		if a == model || !(a == fam || strings.HasPrefix(a, fam+"-")) {
			continue
		}
		if best == "" || a > best {
			best = a
		}
	}
	return best
}
