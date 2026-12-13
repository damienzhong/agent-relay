package app

import (
	"testing"

	"agentrelay/internal/im/dingtalk"
)

type fakeConns map[string]dingtalk.ConnStatus

func (f fakeConns) Status(clientID string) dingtalk.ConnStatus { return f[clientID] }

// A binding's app_id is 「Client ID/企业 ID」; the connection is found by the
// Client ID part. Looked up whole, `status` and the console showed an online
// DingTalk line as offline.
func TestDingTalkConnectionIsFoundByClientID(t *testing.T) {
	conn := dingtalkConnection(fakeConns{
		"dingonline": {State: dingtalk.StateOnline},
		"dingretry":  {State: dingtalk.StateConnecting, Code: "network"},
		"dingfailed": {State: dingtalk.StateFailed, Code: "authFailed"},
	})
	for _, c := range []struct {
		app, state, code string
	}{
		{"dingonline/$:LWCP_v1:$corp", "online", ""},
		{"dingonline", "online", ""},
		{"dingretry/$:LWCP_v1:$corp", "connecting", "network"},
		{"dingfailed/$:LWCP_v1:$corp", "offline", "authFailed"},
		{"dingunknown/$:LWCP_v1:$corp", "offline", ""},
	} {
		if state, code := conn(c.app); state != c.state || code != c.code {
			t.Errorf("%s: %q %q, want %q %q", c.app, state, code, c.state, c.code)
		}
	}
}
