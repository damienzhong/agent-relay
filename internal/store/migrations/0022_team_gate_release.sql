-- 发布前要我看（v7 第 4 步）：默认开着，每次发布都由你批准。关着时，上线
-- 评估是「建议上线」后 AgentRelay 自动合进 main、打 tag，不打包也不部署
-- （打包和部署始终由你勾选），然后通知你。「合进 main 前问我」跟着它走，
-- 不单独存。
ALTER TABLE ai_team ADD COLUMN gate_release INTEGER NOT NULL DEFAULT 1;
