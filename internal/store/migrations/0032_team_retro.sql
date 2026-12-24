-- 复盘（v7 第 8 步，11-retro、手机 ⑮）：需求做完（结束或上线）后，AgentRelay
-- 先在本机从记录里算出用时、派活和返工、找你几次、额度、故障，再叫醒团队的产品
-- 成员只读地写几句：卡在哪、做得好的、提议的新规矩。提议进「记忆与规矩」的
-- 「等你确认」，你采纳了才生效。
--
-- 每个需求只有一行（UNIQUE task_id）。state：running 在写；done 写完了；
-- failed 没写成（error），本机算的数照样有；skipped 没叫醒成员（error 是原因）。
-- stats 是本机算的（JSON），stuck、good 是成员写的；doc 是存下的复盘文件。
CREATE TABLE team_retro (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    task_id    INTEGER NOT NULL UNIQUE,
    team_id    INTEGER NOT NULL,
    member_id  INTEGER NOT NULL DEFAULT 0,
    state      TEXT    NOT NULL CHECK (state IN ('running', 'done', 'failed', 'skipped')),
    stats      TEXT    NOT NULL DEFAULT '{}',
    stuck      TEXT    NOT NULL DEFAULT '',
    good       TEXT    NOT NULL DEFAULT '',
    error      TEXT    NOT NULL DEFAULT '',
    session_id TEXT    NOT NULL DEFAULT '',
    credits    REAL    NOT NULL DEFAULT 0,
    doc        TEXT    NOT NULL DEFAULT '',
    sent       INTEGER NOT NULL DEFAULT 0 CHECK (sent IN (0, 1)),
    started_at INTEGER NOT NULL,
    ended_at   INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX team_retro_team ON team_retro(team_id, id);
-- 复盘提议的记忆记下是哪次复盘提的（卡片上「全部采纳」只认这一次的）。
ALTER TABLE memory ADD COLUMN retro_id INTEGER NOT NULL DEFAULT 0;

-- 回放考题（需求 91，给第 9 步的自我进化用）：每个做完的需求存一份
-- 输入（主人的原话、附件）和主人一路上的决定与修改意见，原样存下，以后重放对比。
CREATE TABLE team_exam (
    id       INTEGER PRIMARY KEY AUTOINCREMENT,
    task_id  INTEGER NOT NULL UNIQUE,
    team_id  INTEGER NOT NULL,
    goal     TEXT    NOT NULL,
    owner    TEXT    NOT NULL DEFAULT '[]',
    outcome  TEXT    NOT NULL,
    at       INTEGER NOT NULL
);

-- 这一版之前就做完的需求不补复盘（补起来要花额度）：记成 skipped。
INSERT INTO team_retro(task_id, team_id, state, error, started_at, ended_at)
    SELECT id, team_id, 'skipped', '复盘功能上线前就做完了，没有补复盘。', updated_at, updated_at
    FROM team_task WHERE source_kind = 'need' AND state = 'closed';
INSERT OR IGNORE INTO team_retro(task_id, team_id, state, error, started_at, ended_at)
    SELECT DISTINCT r.task_id, r.team_id, 'skipped', '复盘功能上线前就做完了，没有补复盘。', 0, 0
    FROM team_release r JOIN team_task t ON t.id = r.task_id WHERE t.source_kind = 'need' AND r.state = 'live';
