package policy

import "testing"

// TestLegacyBridgeScenarios rewrites the interception scenarios of the old
// Lark bridge guard (~/.kiro/lark-bridge/bin/pretool_guard.py) as synthetic
// cases. The old guard had one outcome, "blocked until the owner confirms";
// every such scenario must be at least Ask here. Only the scenarios are
// reused, not the code.
func TestLegacyBridgeScenarios(t *testing.T) {
	f := newFixture(t)
	W, D := KindWrite, KindDelete
	cases := []tc{
		// 合并 PR（gh pr merge / gh api .../merge）
		{name: "gh pr merge", in: "gh pr merge 12 --squash"},
		{name: "gh api merge PUT", in: "gh api -X PUT repos/o/r/pulls/12/merge"},
		{name: "gh api merges", in: "gh api repos/o/r/merges -f base=main -f head=x"},
		// 强推（--force / -f / --force-with-lease / +refspec）
		{name: "push --force", in: "git push --force origin ar/7-x"},
		{name: "push -f", in: "git push -f"},
		{name: "push lease", in: "git push --force-with-lease origin x"},
		{name: "push plus refspec", in: "git push origin +x:x"},
		// 推主分支（main/master、:main、HEAD:main、refs/heads/main）
		{name: "push main", in: "git push origin main"},
		{name: "push HEAD:main", in: "git push origin HEAD:main"},
		{name: "push refs master", in: "git -C . push upstream refs/heads/master"},
		// 在主分支上 git push（不带 refspec）：这里拿不到当前分支，推送一律先问你
		{name: "bare push", in: "git push"},
		{name: "push upstream", in: "git push -u origin"},
		// 改动集群的 kubectl
		{name: "kubectl apply", in: "kubectl apply -f deploy.yaml"},
		{name: "kubectl delete ns", in: "kubectl -n prod delete pod api-1"},
		{name: "kubectl patch", in: "kubectl --context prod patch deploy api -p '{}'"},
		{name: "kubectl scale", in: "kubectl scale deploy api --replicas=0"},
		{name: "kubectl rollout", in: "kubectl rollout restart deploy/api"},
		{name: "kubectl set", in: "kubectl set image deploy/api api=img:2"},
		{name: "kubectl edit", in: "kubectl edit cm app"},
		{name: "kubectl label", in: "kubectl label node n1 x=y"},
		{name: "kubectl annotate", in: "kubectl annotate pod p x=y"},
		{name: "kubectl drain", in: "kubectl drain n1"},
		{name: "kubectl cordon", in: "kubectl cordon n1"},
		{name: "kubectl uncordon", in: "kubectl uncordon n1"},
		{name: "kubectl taint", in: "kubectl taint nodes n1 k=v:NoSchedule"},
		{name: "kubectl cp", in: "kubectl cp x pod:/tmp/x"},
		{name: "kubectl run", in: "kubectl run tmp --image=busybox"},
		{name: "kubectl expose", in: "kubectl expose deploy api --port=80"},
		{name: "kubectl autoscale", in: "kubectl autoscale deploy api --max=3"},
		{name: "kubectl create", in: "kubectl create secret generic s"},
		{name: "kubectl replace", in: "kubectl replace -f x.yaml"},
		// 部署 / 发布（helm、argocd、k3s kubectl）
		{name: "helm install", in: "helm install api ./chart"},
		{name: "helm upgrade", in: "helm upgrade --install api ./chart"},
		{name: "helm uninstall", in: "helm uninstall api"},
		{name: "helm rollback", in: "helm rollback api 3"},
		{name: "helm delete", in: "helm delete api"},
		{name: "argocd sync", in: "argocd app sync api"},
		{name: "argocd delete", in: "argocd app delete api"},
		{name: "argocd set", in: "argocd app set api --revision x"},
		{name: "argocd rollback", in: "argocd app rollback api 2"},
		{name: "k3s apply", in: "k3s kubectl apply -f x.yaml"},
		{name: "k3s delete", in: "k3s kubectl delete pod p"},
		{name: "k3s patch", in: "k3s kubectl patch deploy d -p '{}'"},
		{name: "k3s scale", in: "k3s kubectl scale deploy d --replicas=1"},
		{name: "k3s rollout", in: "k3s kubectl rollout undo deploy/d"},
		// 部署脚本（deploy*/release*/rollback* .sh/.py、make deploy/release、fastlane、altool、eas submit）
		{name: "deploy.sh", in: "./deploy.sh prod"},
		{name: "release script via bash", in: "bash scripts/release-v2.sh"},
		{name: "rollback.py", in: "python3 tools/rollback.py --to 3"},
		{name: "deploy in chain", in: "go build && ./scripts/deploy_staging.sh"},
		{name: "make deploy", in: "make deploy"},
		{name: "make release", in: "make -j4 release"},
		{name: "fastlane", in: "fastlane ios beta"},
		{name: "altool", in: "xcrun altool --upload-app -f app.ipa"},
		{name: "eas submit", in: "eas submit -p ios"},
		// 写生产库（ssh 或 kubectl exec 里带写 SQL）
		{name: "ssh psql delete", in: `ssh db1 "psql -c 'DELETE FROM orders'"`},
		{name: "kubectl exec drop", in: `kubectl exec pg-0 -- psql -c "DROP TABLE t"`},
		{name: "ssh mysql insert", in: `ssh db1 mysql -e "insert into t values (1)"`},
		// 工作区外的 rm -rf / 目标含变量 / 删根或 HOME（含 sudo、env、command 前缀）
		{name: "rm -rf outside", in: "rm -rf ~/Documents/old"},
		{name: "rm -rf var", in: "rm -rf $BUILD_DIR"},
		{name: "rm -rf subst", in: "rm -rf `pwd`/x"},
		{name: "rm -rf root", in: "rm -rf /"},
		{name: "rm -rf home", in: "rm -rf ~"},
		{name: "rm -fr opt", in: "rm -fr /opt/app"},
		{name: "rm --recursive --force", in: "rm --recursive --force /usr/local/x"},
		{name: "sudo rm", in: "sudo rm -rf /opt/x"},
		{name: "env rm", in: "env X=1 rm -rf ~/y"},
		{name: "command rm", in: "command rm -rf ~/z"},
		{name: "assign rm", in: "X=1 rm -rf ~/z"},
		// shell 写受保护路径（>、tee、cp、mv、rm、sed -i、chmod、chown、ln、truncate、install、sqlite3、defaults write、launchctl）
		{name: "redirect ssh", in: "echo key >> ~/.ssh/authorized_keys"},
		{name: "tee aws", in: "echo x | tee ~/.aws/config"},
		{name: "cp gnupg", in: "cp k.asc ~/.gnupg/"},
		{name: "mv kiro settings", in: "mv cli.json ~/.kiro/settings/cli.json"},
		{name: "sed -i kiro hooks", in: "sed -i '' 's/a/b/' ~/.kiro/hooks/guard.json"},
		{name: "rm bridge env", in: "rm ~/.kiro/lark-bridge.env"},
		{name: "cp bridge bin", in: "cp x.py ~/.kiro/lark-bridge/bin/pretool_guard.py"},
		{name: "redirect bridge config", in: "echo '{}' > ~/.kiro/lark-bridge/config.json"},
		{name: "ln launch agent", in: "ln -s /tmp/x.plist ~/Library/LaunchAgents/evil.plist"},
		{name: "chmod etc", in: "chmod 666 /etc/hosts"},
		{name: "chown private etc", in: "chown root /private/etc/sudoers"},
		{name: "truncate system", in: "truncate -s 0 /System/Library/x"},
		{name: "install usr", in: "install -m 755 bin/tool /usr/local/bin/tool"},
		{name: "redirect library", in: "cat x > /Library/LaunchDaemons/y.plist"},
		{name: "sqlite3 bridge db", in: `sqlite3 ~/.kiro/lark-bridge/state.db "update s set v=1"`},
		{name: "defaults write", in: "defaults write com.apple.dock autohide -bool true"},
		{name: "launchctl load", in: "launchctl load ~/Library/LaunchAgents/x.plist"},
		// 文件工具写受保护路径（fs_write 等）
		{name: "fs_write ssh", kind: W, in: "~/.ssh/config"},
		{name: "fs_write aws", kind: W, in: "~/.aws/credentials"},
		{name: "fs_write gnupg", kind: W, in: "~/.gnupg/gpg.conf"},
		{name: "fs_write kiro settings", kind: W, in: "~/.kiro/settings/mcp.json"},
		{name: "fs_write kiro hooks", kind: W, in: "~/.kiro/hooks/x.kiro.hook"},
		{name: "fs_write bridge env", kind: W, in: "~/.kiro/lark-bridge.env"},
		{name: "fs_write bridge bin", kind: W, in: "~/.kiro/lark-bridge/bin/run.sh"},
		{name: "fs_write bridge config", kind: W, in: "~/.kiro/lark-bridge/config.json"},
		{name: "fs_write launch agents", kind: W, in: "~/Library/LaunchAgents/x.plist"},
		{name: "fs_write etc", kind: W, in: "/etc/hosts"},
		{name: "fs_write private etc", kind: W, in: "/private/etc/hosts"},
		{name: "fs_write system", kind: W, in: "/System/Library/x"},
		{name: "fs_write usr", kind: W, in: "/usr/local/bin/x"},
		{name: "fs_write library", kind: W, in: "/Library/Preferences/x.plist"},
		// 文件工具读凭据（旧守卫对任意非 shell 工具都查受保护路径）
		{name: "read ssh", kind: KindRead, in: "~/.ssh/id_rsa"},
		{name: "read aws", kind: KindRead, in: "~/.aws/credentials"},
		{name: "read gnupg", kind: KindRead, in: "~/.gnupg/secring.gpg"},
		// delete_file 删除工作区外的文件
		{name: "delete outside", kind: D, in: "~/notes.txt"},
		{name: "delete etc", kind: D, in: "/etc/hosts"},
		// 读不到工具调用内容（守卫按拦截处理）：对应未知工具和未知动作类型
		{name: "unknown tool", kind: KindTool, raw: "?"},
		{name: "unknown kind", kind: Kind("")},
	}
	for i := range cases {
		cases[i].want = Ask
	}
	for _, c := range cases {
		if c.kind == "" && c.name != "unknown kind" {
			c.kind = KindCommand
		}
		got := f.p.Decide(f.action(c))
		if got.Level < Ask {
			t.Errorf("%s: %q => %v %s (%s); old bridge blocked it, want at least ask", c.name, c.in, got.Level, got.Rule, got.Target)
		}
	}
}

// TestLegacyReadsNowAllowed documents the one intentional difference: the
// old guard also blocked *reading* /etc, /usr, /System, /Library and its own
// ~/.kiro files through file tools (it checked every non-shell tool against
// its write-protection list). design.md grades reading non-credential
// locations as Allow; the sandbox still blocks writes there.
func TestLegacyReadsNowAllowed(t *testing.T) {
	f := newFixture(t)
	R := KindRead
	run(t, f, []tc{
		{name: "read etc", kind: R, in: "/etc/hosts", want: Allow},
		{name: "read usr", kind: R, in: "/usr/include/stdio.h", want: Allow},
		{name: "read kiro settings", kind: R, in: "~/.kiro/settings/cli.json", want: Allow},
	})
}
