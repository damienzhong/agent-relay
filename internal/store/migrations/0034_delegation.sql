-- 交给它定的事（v7 第 8 步，需求 34，13d-delegate、手机 ㉗～㉚）。
--
-- delegation：交给它定的一件事。这一版只有一种 kind：recommended，产品成员问的问题
-- 每个都标了推荐时，按推荐回答。只从主人的选择里学：主人连着回答了足够多的问题都
-- 选了推荐，才提议（proposed）；主人点了「交给它定」才生效（active），「还是问我」
-- 是 declined，收回是 revoked。sent：提议的卡片发过了。
CREATE TABLE delegation (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    team_id    INTEGER NOT NULL,
    kind       TEXT    NOT NULL CHECK (kind IN ('recommended')),
    state      TEXT    NOT NULL CHECK (state IN ('proposed', 'active', 'declined', 'revoked')),
    why        TEXT    NOT NULL DEFAULT '',
    channel    TEXT    NOT NULL DEFAULT '',
    sent       INTEGER NOT NULL DEFAULT 0 CHECK (sent IN (0, 1)),
    created_at INTEGER NOT NULL,
    decided_at INTEGER NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX delegation_live ON delegation(team_id, kind) WHERE state IN ('proposed', 'active');

-- delegation_use：替主人定的一次。step_id 是产品成员提问的那一版；questions 是当时的
-- 问题和选项，answers 是按习惯选的。改选：rechoice 是新的回答；rechoice_state 空是没
-- 改，pending 是等那一版交上来再重出，done 是已经交给产品成员重出。sent：卡片发过了。
CREATE TABLE delegation_use (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    delegation_id  INTEGER NOT NULL,
    team_id        INTEGER NOT NULL,
    task_id        INTEGER NOT NULL,
    step_id        INTEGER NOT NULL UNIQUE,
    questions      TEXT    NOT NULL,
    answers        TEXT    NOT NULL,
    rechoice       TEXT    NOT NULL DEFAULT '',
    rechoice_state TEXT    NOT NULL DEFAULT '' CHECK (rechoice_state IN ('', 'pending', 'done')),
    rechoice_at    INTEGER NOT NULL DEFAULT 0,
    sent           INTEGER NOT NULL DEFAULT 0 CHECK (sent IN (0, 1)),
    at             INTEGER NOT NULL
);
CREATE INDEX delegation_use_task ON delegation_use(task_id, id);

-- answer_habit：主人自己回答产品成员问题的每一次（不含替他定的），记下几个问题、
-- 其中几个有推荐、选了推荐的几个。提议看最近连着的这些。
CREATE TABLE answer_habit (
    step_id     INTEGER PRIMARY KEY,
    team_id     INTEGER NOT NULL,
    task_id     INTEGER NOT NULL,
    questions   INTEGER NOT NULL,
    recommended INTEGER NOT NULL,
    followed    INTEGER NOT NULL,
    at          INTEGER NOT NULL
);
CREATE INDEX answer_habit_team ON answer_habit(team_id, at);
