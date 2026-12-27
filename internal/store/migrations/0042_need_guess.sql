-- 你换过的会记住（v25 15a）：交活时按字挑的流程（need_guess）和最后交的流程（need_flow）
-- 都记下来。同一个团队最近两次按字挑成 A 的活都换成了 B，以后这类话就先挑 B。
-- 一个人干只能手动换，不会是按字挑的；升级前交的活不知道挑的是什么，记空。
ALTER TABLE team_task ADD COLUMN need_guess TEXT NOT NULL DEFAULT '' CHECK (need_guess IN ('', 'feature', 'small', 'fix'));
