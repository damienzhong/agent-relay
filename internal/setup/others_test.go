package setup

import (
	"context"
	"testing"
)

func otherOf(v View, ex string) *readiness {
	if v.Configured == nil {
		return nil
	}
	for i := range v.Configured.Executors {
		if v.Configured.Executors[i].Executor == ex {
			return &v.Configured.Executors[i]
		}
	}
	return nil
}

// 「试跑一次」 on the console's 其他 AI 助手 verifies an executor no line runs
// without touching the line: the Kiro line stays, Codex gets a verified
// profile (so 「/codex 内容」 can use it), and the view says so.
func TestVerifyOtherExecutor(t *testing.T) {
	f := newFixture(t)
	f.walkToWorkspace()
	f.finishWizard()
	f.do(ActionRequest{Action: "act", Step: stepDone, Value: "finish"})
	lines, _ := f.svc.Lines(context.Background())
	before := lines[0]

	v := f.settled()
	if c := otherOf(v, Codex); c == nil || c.InLine || c.Verified {
		t.Fatalf("codex before: %+v", c)
	}
	if k := otherOf(v, Kiro); k == nil || !k.InLine || !k.Verified {
		t.Fatalf("kiro: %+v", k)
	}
	// Not logged in: refused with the reason, nothing runs.
	f.login(Codex, false)
	f.do(ActionRequest{Action: "line", Args: map[string]string{"op": "detect"}})
	if err := f.svc.lineAction(context.Background(), map[string]string{"op": "verify_executor", "executor": Codex}); err == nil {
		t.Fatal("verified a logged-out Codex")
	}
	f.login(Codex, true)
	f.do(ActionRequest{Action: "line", Args: map[string]string{"op": "detect"}})
	n := len(f.ver.requests())
	f.do(ActionRequest{Action: "line", Args: map[string]string{"op": "verify_executor", "executor": Codex}})
	v = f.settled()
	if c := otherOf(v, Codex); c == nil || !c.Verified || c.Verifying || c.InLine || c.VerifyResult == nil || !c.VerifyResult.Passed() {
		t.Fatalf("codex after: %+v", c)
	}
	if reqs := f.ver.requests(); len(reqs) != n+1 || reqs[n].Executor != Codex {
		t.Fatalf("verifier requests: %+v", reqs)
	}
	lines, _ = f.svc.Lines(context.Background())
	if len(lines) != 1 || lines[0].Executor != Kiro || lines[0].ID != before.ID || lines[0].State != StateActive {
		t.Fatalf("the line changed: %+v (before %+v)", lines, before)
	}
	if err := f.svc.lineAction(context.Background(), map[string]string{"op": "verify_executor", "executor": "gemini"}); err == nil {
		t.Fatal("an unknown executor was verified")
	}
}
