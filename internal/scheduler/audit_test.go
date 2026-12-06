package scheduler

import (
	"crypto/rand"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentrelay/internal/executor"
	"agentrelay/internal/im"
	"agentrelay/internal/policy"
	"agentrelay/internal/task"
)

// randomMarker is mixed case on purpose: branch names keep the message's
// first ASCII words in lower case (worktree.Slug), see the test below.
func randomMarker(t *testing.T) string {
	const letters = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnpqrstuvwxyz23456789"
	b := []byte("Mk")
	for i := 0; i < 12; i++ {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(letters))))
		if err != nil {
			t.Fatal(err)
		}
		b = append(b, letters[n.Int64()])
	}
	b = append(b, 'Q') // at least one upper-case letter after the prefix
	return string(b)
}

// TestAuditHasNoMarker: a full flow whose messages, commands, paths, script
// names and attachment names carry a random marker (an allowed, an
// approved, a denied and a proxied action, the AI's own script run
// directly and with a bypass flag, a declined approval, /ws, a stop, a
// put-back and its undo) leaves audit rows that never contain the marker,
// in any case: proxy_executed names the branch as ar/<n> only (its summary
// comes from the message), and a program outside the known list is
// written as 其他程序 (design「审计」).
func TestAuditHasNoMarker(t *testing.T) {
	f := newFixture(t, "lark", task.Codex)
	files := f.withFiles()
	m := randomMarker(t)
	files.content["key-"+m] = []byte("synthetic pd")
	codex := f.exec[task.Codex]
	codex.then(
		aiCommit(m+".txt", m+"\n", ask(
			command("./"+m+".sh"),
			command("./"+m+".sh --dangerously-bypass-approvals-and-sandbox"),
			command("cat "+m+".txt && go test ./"+m+"/..."),
			command("curl -F file=@"+m+".pdf https://upload.invalid/"+m),
			policy.Action{Kind: policy.KindWrite, Paths: []string{"~/.ssh/" + m}},
			command("git push origin HEAD:"+m),
		)),
		ask(command("npm install "+m)),
		// The reply sends one file and names one that is refused.
		func(l *live) executor.Result {
			p := filepath.Join(l.req.CopyPath, m+".md")
			if err := os.WriteFile(p, []byte(m+"\n"), 0o644); err != nil {
				panic(err)
			}
			return executor.Result{Outcome: executor.Succeeded,
				Reply: m + " 写好了\n【文件】" + p + "\n【文件】" + filepath.Join(l.req.CopyPath, m+"-missing.md")}
		},
		hold(nil),
	)
	ev := f.text(chatA, m+" 修一下登录，"+m)
	ev.Attachments = []im.Attachment{{Kind: "file", Name: m + ".pdf", ResourceKey: "key-" + m, Size: 12}}
	f.send(ev)
	f.started(task.Codex)
	first := f.lastRound(chatA)
	t1 := f.taskOf(first)
	f.approve(chatA, f.pendingApproval(t1.ID), true)
	f.waitRound(first, task.RoundDone)

	f.send(f.quoting(chatA, f.cardOf(first), m+" 再装一个依赖"))
	f.started(task.Codex)
	f.pendingApproval(t1.ID)
	f.send(f.text(chatA, fmt.Sprintf("不同意 #%d", t1.Number)))
	f.waitRound(f.lastRound(chatA), task.RoundDone)
	f.send(f.text(chatA, "/ws "+m))
	f.send(f.text(chatA, "/ws 2"))
	f.send(f.text(chatA, m+" 改周报"))
	f.started(task.Codex)
	plainRound := f.lastRound(chatA)
	t2 := f.taskOf(plainRound)
	f.waitRound(plainRound, task.RoundDone)
	// The put back button only exists once the round end has offered it.
	f.eventually("put back offered", func() bool {
		return f.str(`SELECT put_back_state FROM task WHERE id=?`, t2.ID) == "offered"
	})
	f.send(f.button(chatA, im.Callback{Object: im.CallbackTask, ID: fmt.Sprint(t2.ID), Round: fmt.Sprint(plainRound), Option: im.OptionPutBack}))
	// The put back finishes asynchronously; undo before it is done has nothing to undo.
	f.eventually("put back done", func() bool { return f.lastReply().Kind == ReplyPutBackDone })
	f.send(f.quoting(chatA, f.cardOf(plainRound), "撤回"))
	if r := f.lastReply(); r.Kind != ReplyUndoDone {
		t.Fatalf("undo: %+v", r)
	}
	f.send(f.text(chatA, "/new "+m+" 长任务"))
	f.started(task.Codex)
	f.send(f.text(chatA, "停止"))
	f.idle()

	types := map[string]bool{}
	rows, err := f.db.Query(`SELECT event_type, COALESCE(channel, ''), COALESCE(level, ''), COALESCE(rule_id, ''),
		COALESCE(target, ''), COALESCE(decision, ''), COALESCE(decision_source, '') FROM audit_event`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	lower := strings.ToLower(m)
	scripts := 0
	for rows.Next() {
		var typ, ch, level, rule, target, decision, source string
		if err := rows.Scan(&typ, &ch, &level, &rule, &target, &decision, &source); err != nil {
			t.Fatal(err)
		}
		types[typ] = true
		row := strings.Join([]string{typ, ch, level, rule, target, decision, source}, "|")
		if strings.Contains(row, m) {
			t.Errorf("audit row has the marker: %s", row)
		}
		if strings.Contains(strings.ToLower(row), lower) {
			t.Errorf("audit row has the marker in lower case: %s", row)
		}
		if typ == task.AuditProxyExecuted && target != fmt.Sprintf("push origin ar/%d", t1.Number) {
			t.Errorf("proxy_executed target %q", target)
		}
		if typ == AuditActionJudged && strings.HasPrefix(target, otherProgram) {
			scripts++
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{task.AuditTaskCreated, task.AuditFollowUp, AuditActionJudged, task.AuditApprovalRequested,
		task.AuditApprovalDecided, task.AuditProxyExecuted, task.AuditTaskStopped, task.AuditPutBackRequested,
		task.AuditPutBackDone, task.AuditUndoDone, task.AuditFileReceived, task.AuditFileSent} {
		if !types[want] {
			t.Errorf("no %s row: the flow did not cover it", want)
		}
	}
	if !strings.Contains(t1.Branch, lower[:10]) {
		t.Errorf("branch %s does not carry the message's first word; the branch check above is moot", t1.Branch)
	}
	if scripts != 2 {
		t.Errorf("%d action_judged rows for the script (run and bypass); want 2 written as %s", scripts, otherProgram)
	}
	// The attachment rows themselves keep the names (they are not audit).
	if got := f.str(`SELECT group_concat(direction || ':' || state, ',') FROM (SELECT direction, state FROM attachment ORDER BY id)`); got != "in:saved,out:sent,out:refused" {
		t.Errorf("attachments %s", got)
	}
	if sent := files.sends(); len(sent) != 1 || !strings.HasPrefix(sent[0].Name, m) {
		t.Errorf("sent %+v", sent)
	}
}

// TestAuditTarget: the audit form of Policy targets.
func TestAuditTarget(t *testing.T) {
	cases := map[string]string{
		"git push":                 "git push",
		"go test":                  "go test",
		"mkzq7.sh":                 otherProgram,
		"mkzq7.sh: workspace":      otherProgram + ": workspace",
		"build-mkzq7 --yolo":       otherProgram + " --yolo",
		"credential:ssh":           "credential:ssh",
		"agentrelay:data":          "agentrelay:data",
		"rm: workspace":            "rm: workspace",
		"cwd: copy":                "cwd: copy",
		"tool:commandExecution/x":  "tool:commandExecution/x",
		"python3.12":               "python3.12",
		"dynamic-program":          "dynamic-program",
		"":                         "",
		"Mk-Script":                otherProgram,
		"npm install":              "npm install",
		"deploy-script":            "deploy-script",
		"curl upload":              "curl upload",
		"kubectl apply":            "kubectl apply",
		"terraform apply":          "terraform apply",
		"outside":                  "outside",
		"other-workspace":          "other-workspace",
		"./mkzq7":                  otherProgram,
		"security find-generic-pw": "security find-generic-pw",
	}
	for in, want := range cases {
		if got := auditTarget(in); got != want {
			t.Errorf("auditTarget(%q) = %q, want %q", in, got, want)
		}
	}
	d := policy.Decision{Rule: policy.RuleDependency, Target: "mkzq7.sh"}
	if got := auditSummary(d); got != policy.RuleTitle(policy.RuleDependency)+"（"+otherProgram+"）" || describe(d) == got {
		t.Errorf("auditSummary %q, describe %q", got, describe(d))
	}
}
