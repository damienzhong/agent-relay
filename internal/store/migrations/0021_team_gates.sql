-- 关口开关（v7 第 4 步）：每个团队决定哪些关口要你看。
--
-- gate_plan：方案要我看。开着时产品成员先只交方案（做什么、不做什么、交互
-- 流程、研发验收要点），你批准了才画设计稿；关着时直接出方案和设计稿。
-- gate_design：设计稿要我看。关着时设计稿交上来就自动批准、交给研发，记在
-- 交接记录里。两项默认都开着，和以前的做法一致（以前方案和设计稿一起看）。
ALTER TABLE ai_team ADD COLUMN gate_plan INTEGER NOT NULL DEFAULT 1;
ALTER TABLE ai_team ADD COLUMN gate_design INTEGER NOT NULL DEFAULT 1;
