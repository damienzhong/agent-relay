-- 长期团队（v7 第 7 步）：团队有了长期目标，就是长期团队（比如运维）。
-- 建团队不用选类型：在团队设置里写下长期目标就是长期团队，删掉就不是了。
--
-- team_goal：一个团队一条。text 是长期目标；定期检查的时间也记在这里：
--   daily_at   每天几点检查，从 0 点起的分钟数，-1 表示不做每日检查；
--   daily_quiet 1：读数都在目标内时不发每日汇报，只有越线才发；
--   week_day   每周哪天发小结，0 是周日……6 是周六，-1 表示不发；
--   week_at    那天几点发，分钟数；
--   night      越线时夜里也马上告诉你（0：留到早上）；
--   paused     暂停：定时器不叫醒它。
-- 到点由 AgentRelay 本地的定时器叫醒成员，不到点不调用任何模型。
CREATE TABLE team_goal (
    team_id     INTEGER PRIMARY KEY REFERENCES ai_team(id) ON DELETE CASCADE,
    text        TEXT    NOT NULL,
    daily_at    INTEGER NOT NULL DEFAULT 540 CHECK (daily_at BETWEEN -1 AND 1439),
    daily_quiet INTEGER NOT NULL DEFAULT 0 CHECK (daily_quiet IN (0, 1)),
    week_day    INTEGER NOT NULL DEFAULT 1 CHECK (week_day BETWEEN -1 AND 6),
    week_at     INTEGER NOT NULL DEFAULT 545 CHECK (week_at BETWEEN 0 AND 1439),
    night       INTEGER NOT NULL DEFAULT 1 CHECK (night IN (0, 1)),
    paused      INTEGER NOT NULL DEFAULT 0 CHECK (paused IN (0, 1)),
    updated_at  INTEGER NOT NULL
);
-- 关键结果：每一项有名称、比较方式和目标值；value 是成员最近一次检查记下的
-- 读数（NULL 表示还没读过），read_at 是读的时间，note 是它写的一句说明。
CREATE TABLE team_kr (
    id      INTEGER PRIMARY KEY AUTOINCREMENT,
    team_id INTEGER NOT NULL REFERENCES team_goal(team_id) ON DELETE CASCADE,
    name    TEXT    NOT NULL,
    op      TEXT    NOT NULL CHECK (op IN ('<', '<=', '>', '>=')),
    target  REAL    NOT NULL,
    unit    TEXT    NOT NULL DEFAULT '',
    value   REAL,
    read_at INTEGER NOT NULL DEFAULT 0,
    note    TEXT    NOT NULL DEFAULT '',
    pos     INTEGER NOT NULL
);
CREATE INDEX team_kr_team ON team_kr(team_id, pos);
