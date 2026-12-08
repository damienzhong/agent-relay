package dingtalksetup

import (
	"testing"

	"agentrelay/internal/im/dingtalk"
)

// TestReconfigure: 「重新配置应用」 empties 「贴凭据」 and leaves the line's
// connection up; the same Client ID entered again is the bound app
// (binding.app_id is Client ID and robot), stored at its reference and
// connected; another Client ID is not.
func TestReconfigure(t *testing.T) {
	f := newFx(t)
	f.configure()
	bound := dingtalk.AppID(clientA, botA)
	f.waitFor("online", func() bool { on, _ := f.p.Connection(bound); return on })
	if err := f.p.Reconfigure(f.ctx); err != nil {
		t.Fatal(err)
	}
	if f.step(stepCred).Done {
		t.Fatal("the credential step is still done")
	}
	if entered, _ := f.p.Entered(bound); entered {
		t.Fatal("entered before the step was saved")
	}
	f.kc.Delete(dingtalk.KeychainService, clientA) // the secret was lost
	f.kc.Set(dingtalk.KeychainService, pendingAccount, secretA)
	r, err := f.p.Submit(f.ctx, stepCred, map[string]string{"client_id": clientA}, nil)
	if err != nil || !r.Passed() {
		t.Fatalf("submit: %v %s", err, show(r))
	}
	if entered, same := f.p.Entered(bound); !entered || !same {
		t.Fatalf("Entered = %v, %v", entered, same)
	}
	if entered, same := f.p.Entered(dingtalk.AppID("dingsyntheticotherb", botA)); !entered || same {
		t.Fatalf("another app: Entered = %v, %v", entered, same)
	}
	if got, _ := f.kc.Get(dingtalk.KeychainService, clientA); got != secretA {
		t.Fatalf("secret %q", got)
	}
	if on, code := f.p.Connection(bound); !on {
		t.Fatalf("connection %q", code)
	}
}
