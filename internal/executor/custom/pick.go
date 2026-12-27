package custom

import (
	"context"
	"errors"
	"strings"

	"agentrelay/internal/custommodel"
)

// Tiers of 按任务自动选 (design: 快速、均衡、极致).
const (
	TierFast     = "fast"
	TierBalanced = "balanced"
	TierMax      = "max"
)

// HelperFallback is the note when the helper model cannot be used and the
// default model judged instead (design: 所选模型不可用，已改用默认模型).
const HelperFallback = "所选模型不可用，已改用默认模型"

// Pick asks the helper model (辅助任务模型) one question without tools: the
// automatic choice's triage. When the helper is not complete the default
// model answers and fallback is true.
func (e *Executor) Pick(ctx context.Context, prompt string) (answer string, fallback bool, err error) {
	st, err := e.Models.Load()
	if err != nil {
		return "", false, err
	}
	m, ok := st.Model(st.Helper)
	if st.Helper == "" || !ok || !e.Models.Complete(m) {
		fallback = st.Helper != ""
		if m, ok = st.Model(st.Default); !ok || !e.Models.Complete(m) {
			return "", fallback, errors.New("custom: no helper or default model")
		}
	}
	retry := custommodel.DefaultRetry
	if e.Retry != nil {
		retry = *e.Retry
	}
	c := &custommodel.Client{HTTP: e.HTTP, Key: e.Models.Key(m), Retry: retry}
	effort := ""
	for _, x := range m.Caps.Efforts {
		if x == "off" { // a quick answer: no thinking when it can be turned off
			effort = x
		}
	}
	res, err := c.Chat(ctx, m.Endpoint(), custommodel.ChatRequest{Model: m.Model, Provider: m.Provider, Effort: effort, MaxTokens: 200,
		Messages: []custommodel.Message{{Role: "user", Content: prompt}}})
	if err != nil {
		return "", fallback, err
	}
	return res.Content, fallback, nil
}

// TierModel is the internal ID of the tier's model, the default model's
// when the tier has none.
func (e *Executor) TierModel(tier string) string {
	st, err := e.Models.Load()
	if err != nil {
		return ""
	}
	id := map[string]string{TierFast: st.Fast, TierBalanced: st.Balanced, TierMax: st.Max}[tier]
	if _, ok := st.Model(id); !ok {
		id = st.Default
	}
	return id
}

// describeImages is for a model that does not see images (design 「图片」):
// a model that does — the helper model first, then any complete one —
// turns each picture into text. ok is false when none can.
func (e *Executor) describeImages(ctx context.Context, paths []string, tmp string) (text, by string, ok bool) {
	st, err := e.Models.Load()
	if err != nil {
		return "", "", false
	}
	var m custommodel.Model
	for _, id := range append([]string{st.Helper, st.Default}, ids(st.Models)...) {
		if c, found := st.Model(id); found && c.Caps.Images && e.Models.Complete(c) {
			m, ok = c, true
			break
		}
	}
	if !ok {
		return "", "", false
	}
	retry := custommodel.DefaultRetry
	if e.Retry != nil {
		retry = *e.Retry
	}
	c := &custommodel.Client{HTTP: e.HTTP, Key: e.Models.Key(m), Retry: retry}
	var b strings.Builder
	for _, p := range paths {
		u := dataURL(p, tmp)
		if u == "" {
			continue
		}
		res, err := c.Chat(ctx, m.Endpoint(), custommodel.ChatRequest{Model: m.Model, Provider: m.Provider, MaxTokens: 1000,
			Messages: []custommodel.Message{{Role: "user", Content: "把这张图片的内容详细写成文字：上面的文字原样抄下来，界面、图表和照片描述清楚。只输出描述。", Images: []string{u}}}})
		if err != nil {
			return "", "", false
		}
		b.WriteString("\n（图片 " + p + " 的内容，由「" + m.Name + "」看图转成文字：）\n" + strings.TrimSpace(res.Content) + "\n")
	}
	return b.String(), m.Name, b.Len() > 0
}

func ids(ms []custommodel.Model) []string {
	out := make([]string, 0, len(ms))
	for _, m := range ms {
		out = append(out, m.ID)
	}
	return out
}
