-- 写回项目文件（v7 第 8 步，需求 84，13c-config-project、手机 ㉓～㉖）：主人在配置页
-- 改了项目里的 steering、AGENTS.md 这类文件，或者把团队规矩写进项目，AgentRelay 在
-- 本机用 git 底层命令把新内容提交到新分支（不动工作区、暂存区和当前分支，不调用
-- AI），核对提交只动了这个文件、内容一字不差，再按团队的「合进 main 前问我」推分支、
-- 开 PR、合进 main。
--
-- state：waiting 已提交到本地分支，等主人批；merging 在推分支、开 PR、合并；merged
-- 合进 main 了；failed 没合进去（problem 是原因）；rejected 主人不要。
-- kind：file 改一个文件；rules 团队规矩写进 .kiro/steering/agentrelay-rules.md。
-- remove：这次是删掉这个文件。old_text、existed 是 base 上原来的内容（撤回用）。
CREATE TABLE config_change (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    team_id    INTEGER NOT NULL,
    project    TEXT    NOT NULL,
    path       TEXT    NOT NULL,
    kind       TEXT    NOT NULL CHECK (kind IN ('file', 'rules')),
    text       TEXT    NOT NULL DEFAULT '',
    remove     INTEGER NOT NULL DEFAULT 0 CHECK (remove IN (0, 1)),
    old_text   TEXT    NOT NULL DEFAULT '',
    existed    INTEGER NOT NULL DEFAULT 0 CHECK (existed IN (0, 1)),
    base       TEXT    NOT NULL DEFAULT '',
    base_name  TEXT    NOT NULL DEFAULT '',
    branch     TEXT    NOT NULL DEFAULT '',
    commit_sha TEXT    NOT NULL DEFAULT '',
    state      TEXT    NOT NULL CHECK (state IN ('preparing', 'waiting', 'merging', 'merged', 'failed', 'rejected')),
    auto       INTEGER NOT NULL DEFAULT 0 CHECK (auto IN (0, 1)),
    channel    TEXT    NOT NULL DEFAULT '',
    pr_url     TEXT    NOT NULL DEFAULT '',
    pr_number  INTEGER NOT NULL DEFAULT 0,
    merged_sha TEXT    NOT NULL DEFAULT '',
    problem    TEXT    NOT NULL DEFAULT '',
    request    TEXT    NOT NULL UNIQUE,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);
CREATE INDEX config_change_project ON config_change(project, id);
-- 同一个文件同时只有一件在路上。
CREATE UNIQUE INDEX config_change_open ON config_change(project, path) WHERE state IN ('preparing', 'waiting', 'merging');
