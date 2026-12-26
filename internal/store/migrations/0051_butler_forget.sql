-- 管家别再参考输错的话：butler_rec.forgotten 是「别再参考这条」（1：下次推荐的提示词不再带它，记录还在「看会话」里）；
-- ai_team.prefs_after 是「忘掉学到的流程偏好」那一刻的最大任务号，之后换流程的才算数。
ALTER TABLE butler_rec ADD COLUMN forgotten INTEGER NOT NULL DEFAULT 0;
ALTER TABLE ai_team ADD COLUMN prefs_after INTEGER NOT NULL DEFAULT 0;
