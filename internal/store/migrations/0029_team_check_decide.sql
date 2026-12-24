-- 长期团队的汇报卡片（v7 第 7 步，手机 ⑯⑰⑱）：
--
-- team_check.decision：主人在汇报卡片上点的，dev 交给研发、skip 先不管，
-- '' 还没点。一张汇报只认第一次点的（电脑和手机同时点、重复送达都只算一次）；
-- need_task 是交给研发后建的需求（协作任务编号）。
ALTER TABLE team_check ADD COLUMN decision TEXT NOT NULL DEFAULT '' CHECK (decision IN ('', 'dev', 'skip'));
ALTER TABLE team_check ADD COLUMN decided_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE team_check ADD COLUMN need_task INTEGER NOT NULL DEFAULT 0;
-- team_kr.added_by：长按汇报卡片加的关键结果记下是哪张汇报加的（检查编号），
-- 说「撤回」时只撤这张汇报加的、还没读过数的那一项；0 是在电脑上加的。
ALTER TABLE team_kr ADD COLUMN added_by INTEGER NOT NULL DEFAULT 0;
-- 汇报卡片也记进 team_card_msg（长按回复要知道是哪张汇报）：task_id 存负的
-- 检查编号，和协作任务（正数）分开。
