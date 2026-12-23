-- 夜里的通知（v7 第 5 步）：夜里只发要你拍板的和出问题的，其余（团队开工、
-- 做完一个阶段这类进度）攒在这里，到早上合成一条早报发出，发完删掉。
CREATE TABLE notice_held (
    id         INTEGER PRIMARY KEY,
    kind       TEXT    NOT NULL,
    text       TEXT    NOT NULL,
    created_at INTEGER NOT NULL
);
-- 额度提醒：这个计费周期已经提醒到哪一档（"<周期>:20"、"<周期>:5"），
-- 同一档只提醒一次。
ALTER TABLE ops_state ADD COLUMN quota_alerted TEXT NOT NULL DEFAULT '';
-- 长按团队卡片回复固定词（暂停、继续、取消、先做、进度）：卡片的平台消息
-- 编号 → 协作任务。本地程序认出固定词就照办，不调用 AI。
CREATE TABLE team_card_msg (
    platform_id TEXT    PRIMARY KEY,
    task_id     INTEGER NOT NULL,
    at          INTEGER NOT NULL
);
-- 「先做」：插队的时间，派发时排在前面（越晚说的越靠前）；0 是没插队。
ALTER TABLE team_task ADD COLUMN urgent_at INTEGER NOT NULL DEFAULT 0;
