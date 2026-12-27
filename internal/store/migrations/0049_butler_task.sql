-- 任务详情页做成一段对话（v28 18a）：在一件活的详情页里跟管家补一句，管家的回答和推荐都接在这件活的对话里。
-- butler_rec.task_from 是推荐从哪件活来的（0：从工作台来的）；问答记在 butler_note.task_id 上（原来就有）。
ALTER TABLE butler_rec ADD COLUMN task_from INTEGER NOT NULL DEFAULT 0;
