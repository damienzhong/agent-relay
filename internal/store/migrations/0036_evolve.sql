-- 自我进化第一段（v7 第 9 步，需求 87、88，13h-evolve、手机 ㉞～㊱）。
--
-- generation：装过的每一代 AgentRelay（version 是打包时的 git describe，一般是 main 的
-- 短提交号）。first_at 是这一代第一次启动；backup 是换下来后留着的那份 App（打包脚本
-- 存在数据目录的 generations/ 里），空是没有留。
CREATE TABLE generation (
    version  TEXT    PRIMARY KEY,
    first_at INTEGER NOT NULL,
    backup   TEXT    NOT NULL DEFAULT ''
);

-- evo_event：升级、回到上一代、自动回到上一代。state：started 已交给后台脚本；done 换好
-- 了（新一代起来时记）；failed 没换成（problem）。notified：手机已经告诉过。
CREATE TABLE evo_event (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    kind       TEXT    NOT NULL CHECK (kind IN ('upgrade', 'rollback', 'auto_rollback')),
    from_ver   TEXT    NOT NULL,
    to_ver     TEXT    NOT NULL DEFAULT '',
    state      TEXT    NOT NULL CHECK (state IN ('started', 'done', 'failed')),
    why        TEXT    NOT NULL DEFAULT '',
    problem    TEXT    NOT NULL DEFAULT '',
    channel    TEXT    NOT NULL DEFAULT '',
    notified   INTEGER NOT NULL DEFAULT 0 CHECK (notified IN (0, 1)),
    at         INTEGER NOT NULL
);

-- evo_plan：一周的改进计划。进化团队（项目是 AgentRelay 自己的那个研发团队）的产品
-- 成员只读地写。state 同复盘：running、done、failed、skipped。signals 是交给它的数。
CREATE TABLE evo_plan (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    team_id    INTEGER NOT NULL,
    member_id  INTEGER NOT NULL DEFAULT 0,
    week       INTEGER NOT NULL,
    state      TEXT    NOT NULL CHECK (state IN ('running', 'done', 'failed', 'skipped')),
    signals    TEXT    NOT NULL DEFAULT '{}',
    error      TEXT    NOT NULL DEFAULT '',
    session_id TEXT    NOT NULL DEFAULT '',
    credits    REAL    NOT NULL DEFAULT 0,
    sent       INTEGER NOT NULL DEFAULT 0 CHECK (sent IN (0, 1)),
    started_at INTEGER NOT NULL,
    ended_at   INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX evo_plan_week ON evo_plan(week, id);

-- evo_item：计划里的一条改进。state：proposed 等用户；handed 交给研发了（task_id 是那
-- 个需求）；declined 不做。
CREATE TABLE evo_item (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    plan_id    INTEGER NOT NULL,
    title      TEXT    NOT NULL,
    source     TEXT    NOT NULL DEFAULT '',
    size       TEXT    NOT NULL DEFAULT '',
    state      TEXT    NOT NULL CHECK (state IN ('proposed', 'handed', 'declined')),
    task_id    INTEGER NOT NULL DEFAULT 0,
    decided_at INTEGER NOT NULL DEFAULT 0,
    -- 交给研发的需求做完了，「下一代可以升级了」告诉过用户。
    done_told  INTEGER NOT NULL DEFAULT 0 CHECK (done_told IN (0, 1))
);
CREATE INDEX evo_item_plan ON evo_item(plan_id, id);
