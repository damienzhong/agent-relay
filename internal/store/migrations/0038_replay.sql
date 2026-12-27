-- 自我进化第二段：回放评测（v7 第 9 步，需求 87、88、91，13i-replay、手机 ㉟㊲）。
--
-- 考题从哪来：复盘时存的是 retro；复盘上线前做完的、取消了的需求，AgentRelay 从记录里
-- 补存，是 backfill。
ALTER TABLE team_exam ADD COLUMN origin TEXT NOT NULL DEFAULT 'retro';

-- evo_candidate：下一代。交给研发的改进做完以后，AgentRelay 在 main 的副本里跑测试、
-- 打包（不装），再用它回放考题里的关口，和这一代比。
-- state：building 在打包；built 打好了，等回放；replaying 在回放；passed 没有退步；
-- regressed 有退步；failed 没打成或没评成（problem）。
-- app 是打好的那份 App；items 是这次带上的改进（evo_item 的 id，JSON）；gates 是每个
-- 关口的结果（JSON）；up、same、down、skipped 是进步、持平、退步、跳过的关口数；
-- credits 是评判用的额度。decided：fix 交给研发修了（fix_task 是那个需求）；force 你
-- 选了仍然升级。sent：手机已经告诉过。
CREATE TABLE evo_candidate (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    from_ver   TEXT    NOT NULL,
    version    TEXT    NOT NULL,
    state      TEXT    NOT NULL CHECK (state IN ('building', 'built', 'replaying', 'passed', 'regressed', 'failed')),
    problem    TEXT    NOT NULL DEFAULT '',
    app        TEXT    NOT NULL DEFAULT '',
    items      TEXT    NOT NULL DEFAULT '[]',
    gates      TEXT    NOT NULL DEFAULT '[]',
    up         INTEGER NOT NULL DEFAULT 0,
    same       INTEGER NOT NULL DEFAULT 0,
    down       INTEGER NOT NULL DEFAULT 0,
    skipped    INTEGER NOT NULL DEFAULT 0,
    credits    REAL    NOT NULL DEFAULT 0,
    session_id TEXT    NOT NULL DEFAULT '',
    decided    TEXT    NOT NULL DEFAULT '' CHECK (decided IN ('', 'fix', 'force')),
    fix_task   INTEGER NOT NULL DEFAULT 0,
    sent       INTEGER NOT NULL DEFAULT 0 CHECK (sent IN (0, 1)),
    started_at INTEGER NOT NULL,
    ended_at   INTEGER NOT NULL DEFAULT 0
);
-- 改进做完、算进了哪一个下一代（0 是还没有）。
ALTER TABLE evo_item ADD COLUMN candidate_id INTEGER NOT NULL DEFAULT 0;
