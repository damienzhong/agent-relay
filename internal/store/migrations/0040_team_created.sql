-- 团队工作台第二批（v24 14b）：团队头部写「来了几天」。created_at 是建团队的时刻（毫秒）；
-- 已有的团队按它最早的协作任务补上，一件都没有的记 0（头部不写）。
ALTER TABLE ai_team ADD COLUMN created_at INTEGER NOT NULL DEFAULT 0;
UPDATE ai_team SET created_at = COALESCE((SELECT MIN(created_at) FROM team_task WHERE team_task.team_id = ai_team.id), 0);
