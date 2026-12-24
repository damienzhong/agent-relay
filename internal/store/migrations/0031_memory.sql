-- 记忆与规矩（v7 第 8 步，12-memory）：团队记住的东西都在这里，能看、能改、能删。
--
-- scope：team_id 0 是全局（所有团队、所有对话都带上），否则只属于这个团队。
-- kind：rule 规矩、pref 你的偏好、pit 踩过的坑、fact 项目知识。
-- origin 是谁教的，带进提示词时按它排序，篇幅不够时先砍后面的：
--   owner     主人亲口说的（对话里说「记住：……」，或在记忆页里自己写的）；
--   confirmed 主人确认过的提议（建团队时勾选的、复盘提议后采纳的）；
--   inferred  AI 推断的，还没确认。
-- state：active 生效；proposed 等主人确认（一条都不自动生效）；forgotten 删掉了
-- （留着行，回执和复盘还要用，不再带进提示词）。
-- quote 是主人的原话或这条从哪来的原文；source 是出处（文件名、T-12、对话）。
-- uses 和 used_at：带进提示词的次数和最近一次。
CREATE TABLE memory (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    team_id    INTEGER NOT NULL DEFAULT 0,
    kind       TEXT    NOT NULL CHECK (kind IN ('rule', 'pref', 'pit', 'fact')),
    text       TEXT    NOT NULL,
    norm       TEXT    NOT NULL,
    origin     TEXT    NOT NULL CHECK (origin IN ('owner', 'confirmed', 'inferred')),
    state      TEXT    NOT NULL CHECK (state IN ('active', 'proposed', 'forgotten')),
    quote      TEXT    NOT NULL DEFAULT '',
    source     TEXT    NOT NULL DEFAULT '',
    why        TEXT    NOT NULL DEFAULT '',
    uses       INTEGER NOT NULL DEFAULT 0,
    used_at    INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);
CREATE INDEX memory_scope ON memory(team_id, state, kind);
-- 同一个范围里，生效和等确认的不重复（规范化后的文字一样就是同一条）。
CREATE UNIQUE INDEX memory_once ON memory(team_id, kind, norm) WHERE state <> 'forgotten';

-- 回执：每一次派活、检查、对话的新会话带进去了哪几条（事后没法重建，所以每次都记）。
-- what：run 团队派活（ref 是 team_run）、check 长期团队检查（team_check）、
-- round 对话（round）。
CREATE TABLE memory_receipt (
    id        INTEGER PRIMARY KEY AUTOINCREMENT,
    what      TEXT    NOT NULL CHECK (what IN ('run', 'check', 'round')),
    ref       INTEGER NOT NULL,
    memory_id INTEGER NOT NULL,
    at        INTEGER NOT NULL
);
CREATE INDEX memory_receipt_ref ON memory_receipt(what, ref);
CREATE INDEX memory_receipt_memory ON memory_receipt(memory_id);

-- 建团队时勾选的项目知识和规矩（0030 的 team_rule）搬进来，算主人确认过的。
INSERT INTO memory(team_id, kind, text, norm, origin, state, source, created_at, updated_at)
    SELECT team_id, kind, text, lower(replace(replace(text, ' ', ''), '　', '')), 'confirmed', 'active',
           CASE WHEN source = '' THEN '建团队时读项目' ELSE source END, created_at, created_at
    FROM team_rule WHERE id IN (SELECT MIN(id) FROM team_rule GROUP BY team_id, kind, lower(replace(replace(text, ' ', ''), '　', '')));
DROP TABLE team_rule;
