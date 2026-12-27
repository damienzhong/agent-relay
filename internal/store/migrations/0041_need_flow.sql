-- 多种流程（v25 15a）：交活时按这件事挑一种流程。need_flow：feature 新功能（方案、设计稿、开发、
-- 测试、发布）；small 小改动（开发、测试、发布，不出设计稿）；fix 修问题（复现和修、复验、发布）；
-- solo 一个人干（研发做完自测，你看结果，再合进 main）。已有的需求都是新功能。
ALTER TABLE team_task ADD COLUMN need_flow TEXT NOT NULL DEFAULT 'feature' CHECK (need_flow IN ('feature', 'small', 'fix', 'solo'));
