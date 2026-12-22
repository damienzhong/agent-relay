-- AI 团队「从一句需求到研发接手」（P2.3.2）：主人写一句需求，交给产品成员
-- 整理方案和设计稿；主人审核（提出修改、回答问题或批准），批准的那一版才交给
-- 研发成员在独立副本里实现。这里的行都不会启动、唤醒或调用 AI；旧任务不变。
--
-- A need (team_task.source_kind 'need') has several steps, one after the
-- other: design steps (the product member, one per design version) and a
-- develop step (the dev member, after an approval). The task's current
-- step is its latest one.
--
-- team_decision: the owner's decision on one design version, shared by
-- the phone and the console. One per version (UNIQUE step_id): a second
-- approval of the same version, an old version's button, a replayed or
-- repeated tap never makes a second develop step.
CREATE TABLE team_decision (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    task_id INTEGER NOT NULL REFERENCES team_task(id),
    step_id INTEGER NOT NULL UNIQUE REFERENCES team_step(id),
    kind TEXT NOT NULL CHECK (kind IN ('approve', 'revise', 'answer')),
    channel TEXT NOT NULL,
    request TEXT NOT NULL UNIQUE,
    -- The design report decided on (its SHA-256): the approved version.
    report_sha TEXT NOT NULL,
    -- revise: the feedback and the screen it is about; answer: the
    -- answers (JSON).
    text TEXT NOT NULL DEFAULT '',
    screen TEXT NOT NULL DEFAULT '',
    answers TEXT NOT NULL DEFAULT '',
    at INTEGER NOT NULL
);
CREATE INDEX team_decision_task ON team_decision(task_id, id);
-- team_screen: the design screens of one design version as delivered, each
-- with its path and SHA-256 at delivery. The basis for showing a screen
-- and for approving the version: a screen replaced, missing or not
-- recorded here is not approved. One row per version and path, so a
-- screen kept unchanged in a new version folder, or two screens with the
-- same content, each have their own row (team_artifact keeps one per
-- content).
CREATE TABLE team_screen (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    task_id INTEGER NOT NULL REFERENCES team_task(id),
    step_id INTEGER NOT NULL REFERENCES team_step(id),
    attempt_id INTEGER NOT NULL,
    path TEXT NOT NULL,
    sha256 TEXT NOT NULL,
    at INTEGER NOT NULL,
    UNIQUE (step_id, path)
);
CREATE INDEX team_screen_task ON team_screen(task_id, path);
-- The CHECK constraints of team_task.source_kind, team_step.kind and
-- team_artifact.kind are widened in place (see 0013): design (a design
-- screen the product member drew) and delivery (the developer's copy).
-- Last: no column is added after this.
PRAGMA writable_schema = ON;
UPDATE sqlite_schema SET sql = replace(sql, 'source_kind IN (''note'', ''commit'')', 'source_kind IN (''note'', ''commit'', ''need'')')
	WHERE type = 'table' AND name = 'team_task';
UPDATE sqlite_schema SET sql = replace(sql, 'kind IN (''acceptance'')', 'kind IN (''acceptance'', ''design'', ''develop'')')
	WHERE type = 'table' AND name = 'team_step';
UPDATE sqlite_schema SET sql = replace(sql, '''material'', ''evidence'')', '''material'', ''evidence'', ''design'', ''delivery'')')
	WHERE type = 'table' AND name = 'team_artifact';
PRAGMA writable_schema = OFF;
