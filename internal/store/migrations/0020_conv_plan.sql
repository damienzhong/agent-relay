-- 对话里判断活的大小（v7 第 3 步）：AgentRelay 在一轮开始前判断这件事是不是大活，
-- 是的话这一轮不动手，提议交给团队，这里记下提议和你的选择。
--
-- state: proposed (提议了，等你选), handed (交给了团队，work_id 是那个目标),
-- kept (你选了「就在这里接着聊」：这个对话以后不再提议). team_id 0 是这个
-- 项目还没有能接活的团队（提议的是先建团队）. carry 是交接时要带上的东西，
-- 一句话说明。
CREATE TABLE conv_plan (
    id         INTEGER PRIMARY KEY,
    task_id    INTEGER NOT NULL REFERENCES task(id),
    round_id   INTEGER NOT NULL UNIQUE REFERENCES round(id),
    state      TEXT    NOT NULL CHECK (state IN ('proposed', 'handed', 'kept')),
    reason     TEXT    NOT NULL,
    goal       TEXT    NOT NULL,
    carry      TEXT    NOT NULL DEFAULT '',
    team_id    INTEGER NOT NULL DEFAULT 0,
    module_id  INTEGER NOT NULL DEFAULT 0,
    work_id    INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);
CREATE INDEX conv_plan_task ON conv_plan(task_id, id);
