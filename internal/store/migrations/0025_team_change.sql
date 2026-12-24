-- 中途改需求（需求 41，v7 03-phone-c ⑪）：主人长按需求卡片回复的改动。
-- AgentRelay 列出要返工的部分后等主人定：按新计划做（replanned）、做完再加
-- （later）、先不加（dropped）；后一次改动顶替前一次还没定的（superseded）。
CREATE TABLE team_change (
    id         INTEGER PRIMARY KEY,
    task_id    INTEGER NOT NULL REFERENCES team_task(id),
    text       TEXT    NOT NULL,
    state      TEXT    NOT NULL CHECK (state IN ('proposed', 'replanned', 'later', 'dropped', 'superseded')),
    dedupe     TEXT    NOT NULL UNIQUE,
    created_at INTEGER NOT NULL,
    decided_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX team_change_task ON team_change(task_id, state);
