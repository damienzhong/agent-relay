-- 进入成员会话 · 插一句话（v7 第 6 步）：主人在旁观页对一位团队成员说的话。
-- 不打断它正在做的这一步；它下一次被派活时，这些话原样带进提示词，
-- run_id 记下是哪一次派活带给它的（0 表示还没带到）。
CREATE TABLE team_aside (
    id           INTEGER PRIMARY KEY,
    member_id    INTEGER NOT NULL,
    text         TEXT    NOT NULL,
    dedupe       TEXT    NOT NULL UNIQUE,
    created_at   INTEGER NOT NULL,
    run_id       INTEGER NOT NULL DEFAULT 0,
    delivered_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX team_aside_member ON team_aside(member_id, run_id);
