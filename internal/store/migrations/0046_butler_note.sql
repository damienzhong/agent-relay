-- 团队管家第二批（v26 16a-coord、16a-phone）：管家替用户办的事、要用户定的事和问答，都记在
-- butler_note。kind：done 照规矩办完了（会话被占着重派、报告格式不对让成员改、结果不明换一次
-- 尝试、卡住超过平时两倍去看一眼）；ask 先问你（options 是按钮，choice 是用户点的第几个，
-- -1 还没点）；qa 用户问、管家答（text 是问题，answer 是回答，thinking 时管家在想）。
-- key 防重复（同一件事只记一次）。night=1 是夜里办的、没打扰用户。posted_at 是发到手机的时间，
-- 夜里要问的先不发，早上再发。butler_rec.source 记推荐从哪来：console 电脑，phone 手机
-- （手机来的推荐想好了发卡片）。
CREATE TABLE butler_note (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    team_id INTEGER NOT NULL,
    task_id INTEGER NOT NULL DEFAULT 0,
    kind TEXT NOT NULL CHECK (kind IN ('done', 'ask', 'qa')),
    key TEXT NOT NULL UNIQUE,
    text TEXT NOT NULL,
    answer TEXT NOT NULL DEFAULT '',
    options TEXT NOT NULL DEFAULT '',
    choice INTEGER NOT NULL DEFAULT -1,
    state TEXT NOT NULL CHECK (state IN ('open', 'closed', 'thinking', 'ready')),
    source TEXT NOT NULL DEFAULT 'console' CHECK (source IN ('console', 'phone', 'butler')),
    night INTEGER NOT NULL DEFAULT 0,
    posted_at INTEGER NOT NULL DEFAULT 0,
    tool TEXT NOT NULL DEFAULT '',
    model TEXT NOT NULL DEFAULT '',
    effort TEXT NOT NULL DEFAULT '',
    session_id TEXT NOT NULL DEFAULT '',
    credits REAL NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL,
    ended_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX butler_note_team ON butler_note(team_id, id);
ALTER TABLE butler_rec ADD COLUMN source TEXT NOT NULL DEFAULT 'console' CHECK (source IN ('console', 'phone'));
ALTER TABLE butler_rec ADD COLUMN posted_at INTEGER NOT NULL DEFAULT 0;
