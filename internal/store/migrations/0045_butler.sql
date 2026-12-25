-- 团队管家（v26 16a）：每个团队常驻一位管家。用户跟它说要做什么，它按这件事推荐流程和成员。
-- team_butler：管家用哪个工具和模型；没有这一行（或 tool 为空）就跟着这台 Mac 上最好的。
-- butler_rec：每次推荐。thinking 在想；ready 推荐好了等用户；accepted 用户点了「就这么办」；
-- manual 用户点了「我来配」；dropped 先不办。plan 是推荐的流程、成员、理由和估算（JSON），
-- fallback=1 是管家没想出来、按字挑的。chosen 是最后交的流程，task_id 是交出去的活。
CREATE TABLE team_butler (
    team_id INTEGER PRIMARY KEY,
    tool TEXT NOT NULL DEFAULT '',
    model TEXT NOT NULL DEFAULT '',
    effort TEXT NOT NULL DEFAULT '',
    updated_at INTEGER NOT NULL
);
CREATE TABLE butler_rec (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    team_id INTEGER NOT NULL,
    request TEXT NOT NULL UNIQUE,
    goal TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('thinking', 'ready', 'accepted', 'manual', 'dropped')),
    tool TEXT NOT NULL,
    model TEXT NOT NULL DEFAULT '',
    effort TEXT NOT NULL DEFAULT '',
    plan TEXT NOT NULL DEFAULT '',
    fallback INTEGER NOT NULL DEFAULT 0,
    error TEXT NOT NULL DEFAULT '',
    reply TEXT NOT NULL DEFAULT '',
    session_id TEXT NOT NULL DEFAULT '',
    credits REAL NOT NULL DEFAULT 0,
    chosen TEXT NOT NULL DEFAULT '',
    task_id INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL,
    ended_at INTEGER NOT NULL DEFAULT 0,
    decided_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX butler_rec_team ON butler_rec(team_id, id);
