package setup

import (
	"context"
	"sync"
)

// fakeChannel is a channel provider with two steps (credentials, then the
// one-time code) and a verification the test drives, standing in for
// tasks 16 and 17.
type fakeChannel struct {
	id string

	mu          sync.Mutex
	submitted   map[string]string // what Submit got: values and masked secrets
	credOK      bool
	codeSent    bool // the owner sent the code from the phone
	rejected    int
	bound       []int64
	verifyStart int
	phone       int               // verification progress: 0 nothing, 1 message, 2 card sent, 3 updated, 4 button
	app         string            // the App ID Submit accepted ("" after Reconfigure)
	conn        map[string]string // app → why it is not online; online when absent
	reconf      int               // Reconfigure calls
}

var _ Reconfigurable = (*fakeChannel)(nil)

func (f *fakeChannel) Reconfigure(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.app, f.credOK = "", false
	f.reconf++
	return nil
}

func (f *fakeChannel) Entered(bindingApp string) (bool, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.app != "", f.app != "" && f.app == bindingApp
}

func (f *fakeChannel) Connection(app string) (bool, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	code, down := f.conn[app]
	return !down, code
}

// setConn sets app's connection: "" online, else the reason it is not.
func (f *fakeChannel) setConn(app, code string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.conn == nil {
		f.conn = map[string]string{}
	}
	if code == "" {
		delete(f.conn, app)
		return
	}
	f.conn[app] = code
}

func newFakeChannel(id string) *fakeChannel {
	return &fakeChannel{id: id, submitted: map[string]string{}}
}

func (f *fakeChannel) ID() string { return f.id }

func (f *fakeChannel) Choice() Choice {
	return Choice{Title: "测试渠道", Desc: "合成的聊天工具。", Icon: "T", Color: f.id, Tags: []string{"测试"}}
}

func (f *fakeChannel) Steps(context.Context) ([]ChannelStep, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return []ChannelStep{
		{Step: Step{ID: "cred", Title: "贴凭据", Heading: "贴上应用凭据", Why: "合成。", Check: "检查一下",
			Link: &Link{Label: "打开开发者后台", URL: "https://open.example.invalid/app"},
			Form: []Field{{Name: "app_id", Label: "App ID"},
				{Name: "app_secret", Label: "App Secret", Secret: true, Keychain: &KeychainRef{Service: "agentrelay." + f.id, Account: "app_secret"}}}},
			Done: f.credOK},
		{Step: Step{ID: "code", Title: "发验证码", Heading: "从手机发验证码", Why: "合成。", Widget: WidgetBind, Check: "我已发送，检查一下",
			Wait: "等你从手机发验证码…", Pend: "还没收到验证码"}, Data: map[string]string{"code": "验证 4M8D-R2"}},
	}, nil
}

func (f *fakeChannel) Check(_ context.Context, step string) (Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch step {
	case "cred":
		st := Fail
		if f.credOK {
			st = Pass
		}
		return Result{Items: []Item{{ID: "cred", Label: "凭据有效", Status: st, Code: "bad_credentials",
			Fix: &Fix{Title: "凭据不对", Text: "重新复制 App Secret。"}}}}, nil
	case "code":
		if !f.codeSent {
			return Result{Items: []Item{{ID: "message", Label: "收到你的验证码", Status: Waiting}}}, nil
		}
		return Result{Items: []Item{{ID: "message", Label: "收到你的验证码", Status: Pass}}}, nil
	}
	return Result{}, ErrUnknownStep
}

func (f *fakeChannel) Submit(_ context.Context, step string, values, secrets map[string]string) (Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for k, v := range values {
		f.submitted[k] = v
	}
	for k, v := range secrets {
		f.submitted[k] = v
	}
	f.credOK = values["app_id"] != ""
	if f.credOK {
		f.app = values["app_id"]
	}
	return Result{Items: []Item{{ID: "cred", Label: "凭据有效", Status: Pass}, {ID: "conn", Label: "连接在线", Status: Pass}}}, nil
}

func (f *fakeChannel) Act(context.Context, string, string) error { return nil }

func (f *fakeChannel) Candidate(context.Context) (*Candidate, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.codeSent {
		return nil, nil
	}
	app := f.app
	if app == "" {
		app = "app_synthetic"
	}
	return &Candidate{Summary: "09:01 收到单聊消息，发送人末 6 位 abc123",
		Binding: BindingRecord{Platform: "synthetic", AppID: app, KeychainRef: "agentrelay." + f.id + "/" + app,
			TenantID: "tenant_synthetic", OwnerUserID: "owner_abc123", OwnerChatID: "chat_synthetic"}}, nil
}

func (f *fakeChannel) Bound(_ context.Context, id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.bound = append(f.bound, id)
	f.codeSent = false
	return nil
}

func (f *fakeChannel) Reject(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rejected++
	f.codeSent = false
	return nil
}

func (f *fakeChannel) StartVerify(context.Context, int64) (Challenge, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.verifyStart++
	f.phone = 0
	return Challenge{Text: "验通 7KQ2", Hint: "发给 AgentRelay 机器人的私聊"}, nil
}

var verifySteps = [][2]string{{"message", "收到你的消息"}, {"card_sent", "卡片已发出"}, {"card_updated", "卡片已更新"}, {"button", "按钮回调已收到"}}

func (f *fakeChannel) VerifyStatus(context.Context, int64) (Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.phone >= len(verifySteps) {
		return Result{Items: chain(verifySteps, len(verifySteps), Pass, "")}, nil
	}
	return Result{Items: chain(verifySteps, f.phone, Waiting, "")}, nil
}

// sendCode is the owner sending the one-time code from the phone.
func (f *fakeChannel) sendCode() {
	f.mu.Lock()
	f.codeSent = true
	f.mu.Unlock()
}

// phoneVerify moves the verification to step n (4: all done).
func (f *fakeChannel) phoneVerify(n int) {
	f.mu.Lock()
	f.phone = n
	f.mu.Unlock()
}

func (f *fakeChannel) state() (verifyStart int, bound []int64, submitted map[string]string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m := map[string]string{}
	for k, v := range f.submitted {
		m[k] = v
	}
	return f.verifyStart, append([]int64(nil), f.bound...), m
}
