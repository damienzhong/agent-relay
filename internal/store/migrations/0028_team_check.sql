-- 长期团队的定期检查（v7 第 7 步）：到点 AgentRelay 本地叫醒长期团队的成员，
-- 让它读一遍关键结果、写一段汇报，读数记进 team_kr，汇报发到手机。
--
-- 每个团队、每种检查（daily 每日检查 / weekly 每周小结）、每个到点时刻只有一行
-- （UNIQUE），重启、重复唤醒都不会多查一次。到点时 AgentRelay 没开着，开起来
-- 6 小时内补查一次，再晚就不补了（skipped）。
--
-- state：running 正在查；done 查完了，汇报在 summary、advice；failed 没查成，
-- 原因在 error；skipped 没有查（错过了、成员不能用、额度到了），原因在 error。
-- over 是这次越线的关键结果个数；sent 1 表示汇报已经发到手机。
CREATE TABLE team_check (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    team_id    INTEGER NOT NULL REFERENCES ai_team(id) ON DELETE CASCADE,
    member_id  INTEGER NOT NULL,
    kind       TEXT    NOT NULL CHECK (kind IN ('daily', 'weekly')),
    due_at     INTEGER NOT NULL,
    state      TEXT    NOT NULL CHECK (state IN ('running', 'done', 'failed', 'skipped')),
    session_id TEXT    NOT NULL DEFAULT '',
    started_at INTEGER NOT NULL,
    ended_at   INTEGER NOT NULL DEFAULT 0,
    credits    REAL    NOT NULL DEFAULT 0,
    readings   TEXT    NOT NULL DEFAULT '[]',
    summary    TEXT    NOT NULL DEFAULT '',
    advice     TEXT    NOT NULL DEFAULT '',
    over       INTEGER NOT NULL DEFAULT 0,
    error      TEXT    NOT NULL DEFAULT '',
    sent       INTEGER NOT NULL DEFAULT 0 CHECK (sent IN (0, 1)),
    UNIQUE (team_id, kind, due_at)
);
CREATE INDEX team_check_team ON team_check(team_id, id);
