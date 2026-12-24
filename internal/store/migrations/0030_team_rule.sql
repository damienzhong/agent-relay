-- 新建团队时读项目（v7 第 7 步，08-create）：建团队时主人勾选的项目知识和
-- 项目规矩，记在团队上。kind：fact 是项目知识（是什么、技术、目录、常用命令），
-- rule 是项目规矩（从 AGENTS.md、.kiro/steering 这类文件里找到的）。
-- 每次派活都带进提示词；source 是它从哪个文件来的（空是主人自己写的）。
CREATE TABLE team_rule (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    team_id    INTEGER NOT NULL REFERENCES ai_team(id) ON DELETE CASCADE,
    kind       TEXT    NOT NULL CHECK (kind IN ('fact', 'rule')),
    text       TEXT    NOT NULL,
    source     TEXT    NOT NULL DEFAULT '',
    pos        INTEGER NOT NULL,
    created_at INTEGER NOT NULL
);
CREATE INDEX team_rule_team ON team_rule(team_id, kind, pos);
