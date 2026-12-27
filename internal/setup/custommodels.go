package setup

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"agentrelay/internal/custommodel"
)

// Custom is the executor of the owner's custom models (design 第 3–6 版).
// A line or member on one stores the model's internal ID; it is shown by
// the model's name everywhere outside the configuration.
const Custom = "custom"

// customPrefix is how the page names one custom model as an executor
// choice: 「换成 DeepSeek 主力」 sends executor custom:<internal ID>.
const customPrefix = "custom:"

// modelsAPI is the console's 「连接 → 自定义模型」: GET is the model list,
// the tiers and the last check; POST is one change (ModelChange).
const modelsAPI = "/api/console/custom-models"

// addKey is the background check of 「检查并保存」 / 「检查并添加」.
const addKey = "custommodel/add"

// recheckKey is 「再查一次」 of the models.
const recheckKey = "custommodel/recheck"

// Models is what setup needs of the custom models.
type Models struct {
	Store *custommodel.Store
	// HTTP reaches the model services through AgentRelay's proxy settings.
	HTTP *http.Client
	// Monitor keeps the models' states; nil shows them as configured.
	Monitor *custommodel.Monitor
}

// CustomModelView is one row of the model list.
type CustomModelView struct {
	ID           string           `json:"id"`
	Name         string           `json:"name"`
	Provider     string           `json:"provider"`
	ProviderName string           `json:"provider_name"`
	Model        string           `json:"model"` // the provider's model ID: shown in the console only
	BaseURL      string           `json:"base_url"`
	Custom       bool             `json:"custom_protocol,omitempty"`
	Caps         custommodel.Caps `json:"caps"`
	Effort       string           `json:"effort,omitempty"`
	MaxOutput    int              `json:"max_output,omitempty"`
	// Complete: an address and, when remote, a key. Incomplete models are
	// greyed out in every picker; 「去配置」 opens this model.
	Complete bool `json:"complete"`
	// State is the model's state in words (「余额 ¥110.00」「能用」…), Warn
	// when it needs the owner.
	State string `json:"state"`
	Warn  bool   `json:"warn,omitempty"`
	// UsedBy are the lines and members on the model, for the delete
	// confirmation: 「线路 Lark」「成员 服务端（研发）」.
	UsedBy []string `json:"used_by"`
	// Then is the model's name that takes its place when it is deleted.
	Then string `json:"then,omitempty"`
}

// ModelsView is the page's data.
type ModelsView struct {
	Models   []CustomModelView `json:"models"`
	Default  string            `json:"default,omitempty"`
	Helper   string            `json:"helper,omitempty"`
	Fast     string            `json:"fast,omitempty"`
	Balanced string            `json:"balanced,omitempty"`
	Max      string            `json:"max,omitempty"`
	// Adding is 「检查中…」 of the add check; Added its result (the note
	// says 「已连上 DeepSeek，可用 N 个模型」).
	Adding bool    `json:"adding,omitempty"`
	Added  *Result `json:"added,omitempty"`
	// Offers are the models the last check read, to tick and add.
	Offers []string `json:"offers,omitempty"`
	// Rechecking is 「再查一次」 in progress.
	Rechecking bool   `json:"rechecking,omitempty"`
	Balance    string `json:"balance,omitempty"` // 「DeepSeek 余额 ¥110.00」 for the top bar
	Economy    bool   `json:"economy"`           // 经济模式, on by default
	KeyPage    string `json:"key_page"`
}

// ModelChange is a POST: Op is add, rename, edit, delete, tiers or recheck.
type ModelChange struct {
	Op string `json:"op"`
	ID string `json:"id,omitempty"`
	// add: the provider, its key or address, the models to add and the
	// first one's name ("" suggests one).
	Provider       string   `json:"provider,omitempty"`
	Key            string   `json:"key,omitempty"`
	URL            string   `json:"url,omitempty"`
	CustomProtocol bool     `json:"custom_protocol,omitempty"`
	Pick           []string `json:"models,omitempty"`
	Images         bool     `json:"images,omitempty"` // custom: probe images too
	Name           string   `json:"name,omitempty"`
	// Select makes the first model added the wizard's AI helper (引导页:
	// 加好后出现名字卡片并默认选中).
	Select bool `json:"select,omitempty"`
	// edit
	Effort    string            `json:"effort,omitempty"`
	MaxOutput int               `json:"max_output,omitempty"`
	Context   int               `json:"context,omitempty"` // the context window in tokens
	Caps      *custommodel.Caps `json:"caps,omitempty"`
	// economy: 经济模式 on or off
	Economy *bool `json:"economy,omitempty"`
	// tiers
	Default  string `json:"default,omitempty"`
	HelperID string `json:"helper,omitempty"`
	Fast     string `json:"fast,omitempty"`
	Balanced string `json:"balanced,omitempty"`
	Max      string `json:"max,omitempty"`
}

// modelOffers keeps the last check's model list for the page.
type modelOffers struct {
	mu  sync.Mutex
	ids []string
}

func (o *modelOffers) set(ids []string) {
	o.mu.Lock()
	o.ids = ids
	o.mu.Unlock()
}

func (o *modelOffers) get() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.ids...)
}

func (s *Server) models(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if s.svc.cfg.Models == nil || s.svc.cfg.Models.Store == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "这台 Mac 上的 AgentRelay 还不支持添加你自己的模型。"})
		return
	}
	switch r.Method {
	case http.MethodGet:
	case http.MethodPost:
		var c ModelChange
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&c) != nil || dec.Decode(new(any)) != io.EOF {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求无效，请刷新页面后重试。"})
			return
		}
		if err := s.svc.ChangeModel(ctx, c); err != nil {
			var ew ErrWorkspace
			msg := "没改成，请稍后再试。"
			if errors.As(err, &ew) {
				msg = ew.Reason
			} else {
				s.svc.logf("custom models: %s: %v", c.Op, err)
			}
			v, _ := s.svc.ModelsView(ctx)
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": msg, "view": v})
			return
		}
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "不支持这个操作。"})
		return
	}
	v, err := s.svc.ModelsView(ctx)
	if err != nil {
		s.svc.logf("custom models: view: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "模型列表读不出来，请稍后再试。"})
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// ModelsView is the console's model list.
func (s *Service) ModelsView(ctx context.Context) (ModelsView, error) {
	m := s.cfg.Models
	st, err := m.Store.Load()
	if err != nil {
		return ModelsView{}, err
	}
	states := map[string]custommodel.State{}
	if m.Monitor != nil {
		for _, x := range m.Monitor.States() {
			states[x.ID] = x
		}
	}
	used, err := s.modelUse(ctx)
	if err != nil {
		return ModelsView{}, err
	}
	v := ModelsView{Models: []CustomModelView{}, Default: st.Default, Helper: st.Helper, Fast: st.Fast, Balanced: st.Balanced, Max: st.Max,
		Adding: s.isRunning(addKey), Offers: s.offers.get(), Rechecking: s.isRunning(recheckKey), KeyPage: custommodel.DeepSeekKeyPage,
		Economy: !st.NoEconomy}
	if r, ok := s.lastResult(addKey); ok {
		v.Added = &r
	}
	if m.Monitor != nil {
		if b, ok := m.Monitor.Balance(); ok {
			v.Balance = b.Text()
		}
	}
	for _, x := range st.Models {
		mv := CustomModelView{ID: x.ID, Name: x.Name, Provider: string(x.Provider), ProviderName: custommodel.ProviderName(x.Provider),
			Model: x.Model, BaseURL: x.BaseURL, Custom: x.CustomProtocol, Caps: x.Caps, Effort: x.Effort, MaxOutput: x.MaxOutput,
			Complete: m.Store.Complete(x), UsedBy: used[x.ID]}
		state, ok := states[x.ID]
		if !ok {
			state = custommodel.State{Complete: mv.Complete}
		}
		mv.State, mv.Warn = state.Text(), !state.Complete || state.Err != nil || (state.Balance != nil && !state.Balance.Available)
		if mv.UsedBy == nil {
			mv.UsedBy = []string{}
		}
		mv.Then = s.thenName(st, x.ID)
		v.Models = append(v.Models, mv)
	}
	return v, nil
}

// thenName is the model that takes id's places when it is deleted (as
// custommodel.Store.Delete picks it), "" when none is left.
func (s *Service) thenName(st custommodel.Settings, id string) string {
	next := st.Default
	if next == id {
		next = ""
		for _, m := range st.Models {
			if m.ID != id {
				next = m.ID
				break
			}
		}
	}
	if m, ok := st.Model(next); ok {
		return m.Name
	}
	return ""
}

// modelUse lists the lines and team members on each custom model.
func (s *Service) modelUse(ctx context.Context) (map[string][]string, error) {
	out := map[string][]string{}
	rows, err := s.db.QueryContext(ctx, `SELECT e.model, COALESCE(b.channel, '') FROM setup_profile p
		JOIN executor_profile e ON e.id = p.executor_profile_id LEFT JOIN binding b ON b.id = p.binding_id
		WHERE p.effective=1 AND e.executor='custom' ORDER BY p.id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id, ch string
		if err := rows.Scan(&id, &ch); err != nil {
			rows.Close()
			return nil, err
		}
		out[id] = append(out[id], "线路 "+channelName(ch))
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = s.db.QueryContext(ctx, `SELECT m.model, m.name FROM team_member m WHERE m.tool='custom' ORDER BY m.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out[id] = append(out[id], "成员 "+name)
	}
	return out, rows.Err()
}

// ChangeModel applies one change of the model configuration. add and
// recheck run in the background; the others are done when it returns.
func (s *Service) ChangeModel(ctx context.Context, c ModelChange) error {
	m := s.cfg.Models
	switch c.Op {
	case "add":
		return s.addModels(c)
	case "rename":
		_, err := m.Store.Rename(c.ID, c.Name)
		return nameErr(err)
	case "edit":
		return s.editModel(c)
	case "delete":
		next, err := m.Store.Delete(c.ID)
		if err != nil {
			return nameErr(err)
		}
		return s.moveUsers(ctx, c.ID, next)
	case "tiers":
		if err := m.Store.SetTiers(c.Default, c.HelperID, c.Fast, c.Balanced, c.Max); err != nil {
			return nameErr(err)
		}
		return nil
	case "economy":
		if c.Economy == nil {
			return ErrWorkspace{"不认识的操作"}
		}
		return s.cfg.Models.Store.SetEconomy(*c.Economy)
	case "recheck":
		if m.Monitor == nil {
			return nil
		}
		s.goCheck(recheckKey, func(ctx context.Context) { m.Monitor.Check(ctx, true) })
		return nil
	}
	return ErrWorkspace{"不认识的操作"}
}

// nameErr turns the store's errors into the owner's words.
func nameErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, custommodel.ErrNameEmpty), errors.Is(err, custommodel.ErrNameLong), errors.Is(err, custommodel.ErrNameTaken):
		return ErrWorkspace{err.Error()}
	case errors.Is(err, custommodel.ErrNotFound):
		return ErrWorkspace{"这个模型已经删掉了，刷新页面看看。"}
	}
	return err
}

func (s *Service) editModel(c ModelChange) error {
	st, err := s.cfg.Models.Store.Load()
	if err != nil {
		return err
	}
	m, ok := st.Model(c.ID)
	if !ok {
		return nameErr(custommodel.ErrNotFound)
	}
	if c.URL != "" {
		u, err := custommodel.CleanURL(c.URL, c.CustomProtocol)
		if err != nil {
			return ErrWorkspace{err.Error()}
		}
		m.BaseURL, m.CustomProtocol = u, c.CustomProtocol
	}
	if c.Caps != nil {
		m.Caps = *c.Caps
	}
	if c.Effort != "" {
		ok := c.Effort == "default"
		for _, e := range m.Caps.Efforts {
			ok = ok || e == c.Effort
		}
		if !ok {
			return ErrWorkspace{"这个模型不支持这档思考强度。"}
		}
		m.Effort = strings.TrimPrefix(c.Effort, "default")
	}
	if c.MaxOutput < 0 {
		return ErrWorkspace{"最大输出长度要填正整数。"}
	}
	if c.MaxOutput > 0 {
		m.MaxOutput = c.MaxOutput
	}
	if c.Context > 0 {
		m.Caps.Context = c.Context
	}
	if err := s.cfg.Models.Store.Edit(m); err != nil {
		return err
	}
	if c.Key != "" {
		return s.cfg.Models.Store.SetKey(m, c.Key)
	}
	return nil
}

// addModels is 「检查并保存」 (引导页) and 「检查并添加」 (控制台): the
// input is tidied, the provider's model list read (a custom address is
// probed instead), the key kept, and the picked models added — DeepSeek's
// recommended one when none is picked. It runs in the background; the
// result shows next to the button. The key never goes into the result.
func (s *Service) addModels(c ModelChange) error {
	p := custommodel.Provider(c.Provider)
	switch p {
	case custommodel.DeepSeek, custommodel.Local, custommodel.Custom:
	default:
		return ErrWorkspace{"先选一个供应商。"}
	}
	base := custommodel.DeepSeekBase
	if p != custommodel.DeepSeek {
		raw := c.URL
		if raw == "" && p == custommodel.Local {
			raw = custommodel.LocalBase
		}
		u, err := custommodel.CleanURL(raw, c.CustomProtocol)
		if err != nil {
			return ErrWorkspace{err.Error()}
		}
		base = u
	}
	key := custommodel.CleanKey(c.Key)
	probe := custommodel.Model{Provider: p, BaseURL: base, CustomProtocol: c.CustomProtocol && p != custommodel.DeepSeek}
	if key == "" && probe.NeedsKey() && s.cfg.Models.Store.Key(probe) == "" {
		return ErrWorkspace{"先填 API key。"}
	}
	if p == custommodel.Custom && len(c.Pick) == 0 {
		return ErrWorkspace{"先填模型名。"}
	}
	name := c.Name
	_ = s.forget(addKey)
	if !s.goCheck(addKey, func(ctx context.Context) {
		r := s.checkAdd(ctx, probe, key, c.Pick, name, c.Images, c.Select)
		r.At = s.nowMs()
		_ = s.record(addKey, r)
	}) {
		return ErrWorkspace{"正在检查，等这一次做完。"}
	}
	return nil
}

var addLabels = [][2]string{{"connect", "连上了供应商"}, {"models", "读到了模型列表"}, {"saved", "保存好了"}}

func (s *Service) checkAdd(ctx context.Context, probe custommodel.Model, key string, pick []string, name string, images, sel bool) Result {
	store := s.cfg.Models.Store
	if key == "" {
		key = store.Key(probe)
	}
	cl := &custommodel.Client{HTTP: s.cfg.Models.HTTP, Key: key, Retry: custommodel.DefaultRetry}
	who := custommodel.ProviderName(probe.Provider)
	fail := func(at int, err error) Result {
		var e *custommodel.Error
		item := Item{ID: addLabels[at][0], Label: addLabels[at][1], Status: Fail, Code: "check_failed"}
		if errors.As(err, &e) {
			item.Code, item.Detail = "custom_"+string(e.Kind), e.Detail
			item.Fix = &Fix{Title: e.Short(), Text: addNext(e)}
			if e.Kind == custommodel.ErrKey {
				item.Fix.URL = custommodel.DeepSeekKeyPage
			}
		} else {
			item.Detail = err.Error()
		}
		out := chain(addLabels, at, Fail, item.Code)
		out[at] = item
		return Result{Items: out}
	}
	var ids []string
	caps := map[string]custommodel.Caps{}
	if base := probe.Base(); base != "" && probe.Provider != custommodel.Custom {
		list, err := cl.Models(ctx, base)
		if err != nil {
			return fail(0, err)
		}
		ids = list
		for _, id := range ids {
			caps[id] = custommodel.CapsFor(probe.Provider, id)
		}
	} else {
		for _, id := range pick {
			c, err := cl.Probe(ctx, probe.Endpoint(), id, images)
			if err != nil {
				return fail(0, err)
			}
			ids, caps[id] = append(ids, id), c
		}
	}
	s.offers.set(ids)
	if len(ids) == 0 {
		return fail(1, errors.New("the model list is empty"))
	}
	if len(pick) == 0 {
		switch {
		case slices.Contains(ids, custommodel.DeepSeekRecommended):
			pick = []string{custommodel.DeepSeekRecommended}
		default:
			pick = []string{ids[0]}
		}
	}
	if key != "" && probe.KeyAccount() != "" && probe.Provider != custommodel.Local {
		if err := store.SetKey(probe, key); err != nil {
			s.logf("custom models: keep the key: %v", err)
			return fail(2, errors.New("the key could not be kept"))
		}
	}
	st, _ := store.Load()
	for i, id := range pick {
		if !slices.Contains(ids, id) {
			continue
		}
		dup := false
		for _, m := range st.Models {
			dup = dup || (m.Model == id && m.BaseURL == probe.BaseURL)
		}
		if dup {
			continue
		}
		m := probe
		m.Model, m.Caps = id, caps[id]
		if i == 0 {
			m.Name = name
		}
		added, err := store.Add(m)
		if err == nil && sel && i == 0 {
			_ = s.setFlow(func(f *Flow) { f.Executor, f.ModelRef = Custom, added.ID })
		}
		if err != nil {
			item := Item{ID: "saved", Label: addLabels[2][1], Status: Fail, Code: "save_failed", Detail: err.Error()}
			var ew ErrWorkspace
			if errors.As(nameErr(err), &ew) {
				item.Code, item.Detail, item.Fix = "name", "", &Fix{Title: "名字不能用", Text: ew.Reason}
			}
			return Result{Items: append(chain(addLabels, 2, Pass, "")[:2], item)}
		}
	}
	if s.cfg.Models.Monitor != nil {
		s.cfg.Models.Monitor.Check(ctx, true)
	}
	return Result{Items: chain(addLabels, len(addLabels), Pass, ""), Note: "已连上 " + who + "，可用 " + strconv.Itoa(len(ids)) + " 个模型"}
}

// modelName is the name of a custom model by its internal ID, for lines.
func (s *Service) modelName(id string) string {
	if s.cfg.Models != nil && s.cfg.Models.Store != nil {
		if n := s.cfg.Models.Store.Name(id); n != "" {
			return n
		}
	}
	return "已删除的 AI 助手"
}

// assistantName is how a line's or a switch's AI assistant is shown: a
// custom model's name, else the CLI's.
func (s *Service) assistantName(exec, modelRef string) string {
	if exec == Custom {
		return s.modelName(modelRef)
	}
	return displayName(exec)
}

// ensureCustomProfile is the executor profile of one custom model: a line
// on it points at this profile, whose model is the internal ID. Its login
// state follows whether the model is complete.
func (s *Service) ensureCustomProfile(ctx context.Context, id string) (int64, error) {
	var pid int64
	err := s.db.QueryRowContext(ctx, `SELECT id FROM executor_profile WHERE executor='custom' AND model=? ORDER BY id DESC LIMIT 1`, id).Scan(&pid)
	if errors.Is(err, sql.ErrNoRows) {
		res, err := s.db.ExecContext(ctx, `INSERT INTO executor_profile (executor, cli_path, cli_version, home_dir, model, updated_at)
			VALUES ('custom', ?, '', '', ?, ?)`, customPrefix+id, id, s.nowMs())
		if err != nil {
			return 0, err
		}
		return res.LastInsertId()
	}
	return pid, err
}

// switchCustom is 「换成 名字」: the model's profile is tried with a real
// run first (the line keeps serving until it passed: 换好之前新消息仍按原来
// 的处理), then switched in.
func (s *Service) switchCustom(ctx context.Context, bindingID int64, id string) error {
	if s.cfg.Models == nil || s.cfg.Models.Store == nil {
		return ErrWorkspace{"这台 Mac 上的 AgentRelay 还不能用你加的模型"}
	}
	if id == custommodel.Auto {
		if !s.cfg.Models.Store.AutoComplete() {
			return ErrWorkspace{"「按任务自动选」的三档里有没配完整的模型，先在「改三档」里换掉它"}
		}
	} else {
		st, err := s.cfg.Models.Store.Load()
		if err != nil {
			return err
		}
		m, ok := st.Model(id)
		if !ok {
			return ErrWorkspace{"这个 AI 助手已经删掉了，刷新页面看看"}
		}
		if !s.cfg.Models.Store.Complete(m) {
			return ErrWorkspace{"「" + m.Name + "」还没配完整：没填接口地址或 API key，先去配置"}
		}
	}
	pid, err := s.ensureCustomProfile(ctx, id)
	if err != nil {
		return err
	}
	_ = s.setLoginState(ctx, pid, true)
	draft, err := s.StartSwitch(ctx, bindingID, pid)
	if err != nil {
		return err
	}
	_ = s.forget(switchKey(bindingID))
	s.goCheck(switchKey(bindingID), func(ctx context.Context) {
		results, all := s.verifyAll(ctx, pid, true)
		r := combineKinds(results)
		r.At = s.nowMs()
		if all {
			if err := s.activate(ctx, draft); err != nil {
				s.logf("switch line: %v", err)
				r.Items = append(r.Items, Item{ID: "switch", Label: "切换", Status: Fail, Code: "run_failed"})
			}
		} else {
			_, _ = s.setLineState(ctx, draft, StateDraft, StateVerifying)
		}
		_ = s.record(switchKey(bindingID), r)
	})
	return nil
}

// CustomChoices are the custom models a line can switch to, by name, in
// the configuration's order; complete is false for the greyed-out ones.
type CustomChoice struct {
	Executor string `json:"executor"` // custom:<internal ID>
	Name     string `json:"name"`
	Complete bool   `json:"complete"`
}

func (s *Service) customChoices() []CustomChoice {
	if s.cfg.Models == nil || s.cfg.Models.Store == nil {
		return nil
	}
	st, err := s.cfg.Models.Store.Load()
	if err != nil {
		return nil
	}
	out := []CustomChoice{}
	for _, m := range st.Models {
		out = append(out, CustomChoice{Executor: customPrefix + m.ID, Name: m.Name, Complete: s.cfg.Models.Store.Complete(m)})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Complete && !out[j].Complete })
	if len(st.Models) > 0 {
		// 「按任务自动选」 sits with the names (第 6 版 01), after them.
		out = append(out, CustomChoice{Executor: customPrefix + custommodel.Auto, Name: custommodel.AutoName, Complete: s.cfg.Models.Store.AutoComplete()})
	}
	return out
}

// autoTiers names the model of each tier of 按任务自动选.
func (s *Service) autoTiers() string {
	st, err := s.cfg.Models.Store.Load()
	if err != nil {
		return ""
	}
	name := func(id string) string {
		if m, ok := st.Model(id); ok {
			return m.Name
		}
		if m, ok := st.Model(st.Default); ok {
			return m.Name
		}
		return "没选"
	}
	return "快速 " + name(st.Fast) + " · 均衡 " + name(st.Balanced) + " · 极致 " + name(st.Max)
}

// chooseCustom makes the custom model id the wizard's AI helper.
func (s *Service) chooseCustom(id string) error {
	if s.cfg.Models == nil || s.cfg.Models.Store == nil {
		return ErrWorkspace{"这台 Mac 上的 AgentRelay 还不能用你加的模型"}
	}
	if id != custommodel.Auto {
		if st, err := s.cfg.Models.Store.Load(); err != nil {
			return err
		} else if _, ok := st.Model(id); !ok {
			return ErrWorkspace{"这个 AI 助手已经删掉了，刷新页面看看"}
		}
	}
	if !s.customComplete(id) {
		return ErrWorkspace{"「" + s.modelName(id) + "」还没配完整：没填接口地址或 API key，先去配置"}
	}
	return s.setFlow(func(f *Flow) { f.Executor, f.ModelRef = Custom, id })
}

// customComplete reports whether the custom model (or 按任务自动选) can run.
func (s *Service) customComplete(id string) bool {
	if s.cfg.Models == nil || s.cfg.Models.Store == nil {
		return false
	}
	if id == custommodel.Auto {
		return s.cfg.Models.Store.AutoComplete()
	}
	st, err := s.cfg.Models.Store.Load()
	if err != nil {
		return false
	}
	m, ok := st.Model(id)
	return ok && s.cfg.Models.Store.Complete(m)
}

// modelChangeOf reads a ModelChange from the page's action arguments
// (/api/action {"action":"models","args":{…}}), so the console and the
// wizard get the busy marks and the errors next to the button as every
// other action does. models is a comma list; flags are "1".
func modelChangeOf(a map[string]string) ModelChange {
	c := ModelChange{Op: a["op"], ID: a["id"], Provider: a["provider"], Key: a["key"], URL: a["url"],
		CustomProtocol: a["custom_protocol"] == "1", Images: a["images"] == "1", Name: a["name"], Effort: a["effort"],
		Default: a["default"], HelperID: a["helper"], Fast: a["fast"], Balanced: a["balanced"], Max: a["max"],
		Select: a["select"] == "1"}
	for _, m := range strings.Split(a["models"], ",") {
		if m = strings.TrimSpace(m); m != "" {
			c.Pick = append(c.Pick, m)
		}
	}
	if n, err := strconv.Atoi(a["max_output"]); err == nil {
		c.MaxOutput = n
	}
	if n, err := strconv.Atoi(a["context"]); err == nil && n > 0 {
		c.Context = n
	}
	if v, ok := a["economy"]; ok {
		on := v == "1"
		c.Economy = &on
	}
	return c
}

// addNext says what to do after 「检查并添加」 failed, next to the button.
func addNext(e *custommodel.Error) string {
	switch e.Kind {
	case custommodel.ErrKey:
		return "检查粘贴的 API key 是不是完整、有没有过期，再点「检查并添加」。"
	case custommodel.ErrBalance:
		return "账号余额不足：充值后再点「检查并添加」。"
	case custommodel.ErrModel:
		return "供应商那里没有这个模型：检查模型名，再点「检查并添加」。"
	case custommodel.ErrUnreachable:
		if e.Local {
			return "打开 Ollama（或你用的本机服务），再点「检查并添加」。"
		}
		return "检查接口地址、网络和「网络代理」设置，再点「检查并添加」。"
	case custommodel.ErrIncompatible:
		return "返回的不是 OpenAI 兼容的格式：检查接口地址，或打开「自定义协议」，再点「检查并添加」。"
	}
	return "供应商拒绝了这次请求，原始错误在「详细说明」里。改好后再点「检查并添加」。"
}

// moveUsers moves what used a deleted custom model to the one that takes
// its place (design: 删除时，确认框写明哪些线路和成员在用它，以及删了以后改用
// 哪个): the lines' profiles, the team members (their own effort is
// dropped: it may not fit the new model) and the tasks with a round still
// to do (a finished task keeps its model). A line moved this way runs the real run again in the
// background. With no model left (to "") nothing moves: the lines and
// members show 「已删除的 AI 助手」 until the owner picks another.
func (s *Service) moveUsers(ctx context.Context, from, to string) error {
	if to == "" || from == "" {
		return nil
	}
	now := s.nowMs()
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM executor_profile WHERE executor='custom' AND model=?`, from)
	if err != nil {
		return err
	}
	var profiles []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		profiles = append(profiles, id)
	}
	rows.Close()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`UPDATE executor_profile SET model=?, cli_path=?, updated_at=? WHERE executor='custom' AND model=?`, []any{to, customPrefix + to, now, from}},
		{`UPDATE team_member SET model=?, effort='' WHERE tool='custom' AND model=?`, []any{to, from}},
		// Only tasks with a round still to do: a finished task keeps the
		// model it ran on (shown as 已删除的 AI 助手 from now on).
		{`UPDATE task SET model_ref=? WHERE executor='custom' AND model_ref=?
			AND EXISTS (SELECT 1 FROM round r WHERE r.task_id = task.id AND r.state IN ('queued', 'accepted', 'running', 'waiting_approval'))`, []any{to, from}},
	} {
		if _, err := tx.ExecContext(ctx, q.sql, q.args...); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	for _, pid := range profiles {
		pid := pid
		s.goCheck("custommodel/moved/"+strconv.FormatInt(pid, 10), func(ctx context.Context) { s.verifyAll(ctx, pid, true) })
	}
	return nil
}
