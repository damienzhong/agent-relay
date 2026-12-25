-- 自我进化第三段：先给一个团队试用一天（v7 第 9 步，需求 87、88，13j-pilot、手机 ㊳～㊵）。
--
-- evo_pilot：一次试用。评测过的下一代（candidate_id）作为第二个后台进程，只接一个团队
-- （team_id）的派活、检查和复盘；正在用的这一代（from_ver）照常连手机、开控制台、做对话和
-- 其他团队。state：running 在试用；stopped 停了（why：你点的、故障超线、进程没了……，
-- 这个团队回到这一代）；switched 全部换成了下一代；failed 没起来。base 是这个团队试用前
-- 平时每天的故障数；ends_at 满一天的时刻（再试一天就往后推）；pid 是试用进程。told：
-- 1 开始告诉过，2 满一天问过全部换，4 停了告诉过。
CREATE TABLE evo_pilot (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    candidate_id INTEGER NOT NULL,
    team_id      INTEGER NOT NULL,
    from_ver     TEXT    NOT NULL,
    version      TEXT    NOT NULL,
    state        TEXT    NOT NULL CHECK (state IN ('running', 'stopped', 'switched', 'failed')),
    why          TEXT    NOT NULL DEFAULT '',
    base         REAL    NOT NULL DEFAULT 0,
    pid          INTEGER NOT NULL DEFAULT 0,
    told         INTEGER NOT NULL DEFAULT 0,
    started_at   INTEGER NOT NULL,
    ends_at      INTEGER NOT NULL,
    ended_at     INTEGER NOT NULL DEFAULT 0
);

-- pilot_outbox：试用进程要发给用户的（不连手机），由正在用的这一代发。kind：notice、
-- progress、result、check、retro；body 是 JSON。
CREATE TABLE pilot_outbox (
    id   INTEGER PRIMARY KEY AUTOINCREMENT,
    kind TEXT    NOT NULL,
    body TEXT    NOT NULL,
    sent INTEGER NOT NULL DEFAULT 0 CHECK (sent IN (0, 1)),
    at   INTEGER NOT NULL
);

-- pilot_stop：用户在控制台停止或取消试用团队的一个任务，由试用进程停下那次派发。
CREATE TABLE pilot_stop (
    id      INTEGER PRIMARY KEY AUTOINCREMENT,
    task_id INTEGER NOT NULL,
    done    INTEGER NOT NULL DEFAULT 0 CHECK (done IN (0, 1)),
    at      INTEGER NOT NULL
);

-- evo_config：进化的设置。pilot_team：试用团队（空是研发 AgentRelay 自己的团队）。
CREATE TABLE evo_config (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);
