-- 中途改需求 · 做完再加：存成的新需求草稿（follow_task），原需求结束或取消后
-- 由 AgentRelay 自动确认草稿、交给产品成员；开工后 follow_started 记为 1。
ALTER TABLE team_change ADD COLUMN follow_task INTEGER NOT NULL DEFAULT 0;
ALTER TABLE team_change ADD COLUMN follow_started INTEGER NOT NULL DEFAULT 0;
