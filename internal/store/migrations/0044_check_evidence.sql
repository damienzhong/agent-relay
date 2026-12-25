-- 长期团队汇报的证据（手机 ⑯「证据 ▾」）：检查成员在回复的「## 证据」里写每个读数从哪读的
-- （跑了什么命令、看了哪个文件或页面、看到的原样数字）。原样存下（遮掉像密钥的内容），
-- 卡片上点「证据 ▾」由 AgentRelay 本地回给用户，不调用 AI。升级前的检查记空。
ALTER TABLE team_check ADD COLUMN evidence TEXT NOT NULL DEFAULT '';
