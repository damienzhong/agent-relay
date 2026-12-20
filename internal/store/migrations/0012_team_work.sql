-- AI 团队协作任务（P2.1）：接收已有送验单，手动交接给独立验收。
-- No row here starts, wakes or calls an AI. Copying an instruction is an
-- event, never a run. History outlives a removed team or member, so the
-- team and module are plain IDs and the member is a snapshot.
CREATE TABLE team_task (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    team_id INTEGER NOT NULL,
    module_id INTEGER NOT NULL,
    title TEXT NOT NULL,
    source TEXT NOT NULL,
    source_file TEXT NOT NULL,
    source_sha TEXT NOT NULL,
    version TEXT NOT NULL,
    version_kind TEXT NOT NULL CHECK (version_kind IN ('commit', 'digest')),
    version_check TEXT NOT NULL CHECK (version_check IN ('pending', 'local')),
    basis TEXT NOT NULL,
    round INTEGER NOT NULL CHECK (round BETWEEN 1 AND 999),
    flow INTEGER NOT NULL,
    deliverables TEXT NOT NULL,
    dedupe TEXT NOT NULL,
    -- The cancelled task of the same acceptance this one sends again.
    replaces INTEGER,
    state TEXT NOT NULL CHECK (state IN ('draft', 'review', 'ready', 'waiting', 'pending', 'paused', 'cancelled', 'closed')),
    paused_from TEXT NOT NULL DEFAULT '',
    reason TEXT NOT NULL DEFAULT '',
    revision INTEGER NOT NULL DEFAULT 1,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);
CREATE INDEX team_task_team ON team_task(team_id, id);
-- One live task per acceptance; a cancelled one may be sent again.
CREATE UNIQUE INDEX team_task_dedupe ON team_task(dedupe) WHERE state <> 'cancelled';
CREATE TABLE team_step (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    task_id INTEGER NOT NULL REFERENCES team_task(id),
    kind TEXT NOT NULL CHECK (kind IN ('acceptance')),
    member_id INTEGER NOT NULL,
    member TEXT NOT NULL,
    round INTEGER NOT NULL,
    input_version TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('waiting_start', 'waiting_report', 'reported', 'stopped')),
    UNIQUE (task_id, kind, round, input_version)
);
CREATE INDEX team_step_member ON team_step(member_id);
CREATE TABLE team_attempt (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    step_id INTEGER NOT NULL REFERENCES team_step(id),
    n INTEGER NOT NULL,
    mode TEXT NOT NULL CHECK (mode IN ('manual')),
    state TEXT NOT NULL CHECK (state IN ('prepared', 'started', 'reported', 'abandoned')),
    created_at INTEGER NOT NULL,
    UNIQUE (step_id, n)
);
-- One live attempt per step: a retry abandons the old one first.
CREATE UNIQUE INDEX team_attempt_live ON team_attempt(step_id) WHERE state IN ('prepared', 'started');
CREATE TABLE team_event (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    task_id INTEGER NOT NULL REFERENCES team_task(id),
    step_id INTEGER,
    attempt_id INTEGER,
    kind TEXT NOT NULL,
    source_event TEXT UNIQUE,
    text TEXT NOT NULL,
    at INTEGER NOT NULL
);
CREATE INDEX team_event_task ON team_event(task_id, id);
CREATE TABLE team_artifact (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    task_id INTEGER NOT NULL REFERENCES team_task(id),
    step_id INTEGER,
    attempt_id INTEGER,
    kind TEXT NOT NULL CHECK (kind IN ('source', 'package', 'report')),
    path TEXT NOT NULL,
    sha256 TEXT NOT NULL,
    size INTEGER NOT NULL,
    origin TEXT NOT NULL CHECK (origin IN ('imported', 'generated', 'manual')),
    late INTEGER NOT NULL DEFAULT 0,
    at INTEGER NOT NULL,
    UNIQUE (task_id, kind, sha256)
);
