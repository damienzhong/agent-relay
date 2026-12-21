-- AI 团队协作任务自动开工（P2.2）：确认后 AgentRelay 用成员的工具在成员的
-- 会话里接着做。每次派发先落库（team_run）再执行；同一会话、同一写目录同时
-- 只有一个在跑的派发，由下面两个部分唯一索引保证。
--

-- hold: a task in 自动开始 that could not start waits for the owner
-- (再试一次) instead of being tried again by the next event.
ALTER TABLE team_task ADD COLUMN hold INTEGER NOT NULL DEFAULT 0 CHECK (hold IN (0, 1));

-- The session AgentRelay made for a member without a bound one (专属会话),
-- continued by its next tasks. Cleared when the member changes tool or role.
ALTER TABLE team_member ADD COLUMN own_session TEXT NOT NULL DEFAULT '';

-- One dispatch of an attempt's package. recorded: written, nothing sent
-- yet; sent: the CLI got the prompt; ended: the turn ended and the report
-- was read; not_sent: confirmed not sent (may be tried again, at most
-- twice automatically); unclear: sent but the outcome is unknown (the
-- process was lost or AgentRelay stopped): never sent again by itself;
-- stopped: the owner stopped it, or it failed after it was sent.
CREATE TABLE team_run (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    task_id INTEGER NOT NULL REFERENCES team_task(id),
    attempt_id INTEGER NOT NULL REFERENCES team_attempt(id),
    member_id INTEGER NOT NULL,
    tool TEXT NOT NULL CHECK (tool IN ('kiro', 'codex', 'claude')),
    session_id TEXT NOT NULL DEFAULT '',
    -- What one dispatch holds: the member's session and the write folder.
    session_key TEXT NOT NULL,
    write_dir TEXT NOT NULL,
    auto INTEGER NOT NULL DEFAULT 0 CHECK (auto IN (0, 1)),
    state TEXT NOT NULL CHECK (state IN ('recorded', 'sent', 'ended', 'not_sent', 'unclear', 'stopped')),
    pid INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL,
    started_at INTEGER NOT NULL DEFAULT 0,
    last_at INTEGER NOT NULL DEFAULT 0,
    last_step TEXT NOT NULL DEFAULT '',
    ended_at INTEGER NOT NULL DEFAULT 0,
    credits REAL NOT NULL DEFAULT 0,
    outcome TEXT NOT NULL DEFAULT '',
    error TEXT NOT NULL DEFAULT '',
    -- The owner asked to stop after this turn (暂停) or at once (停止).
    pause_after INTEGER NOT NULL DEFAULT 0 CHECK (pause_after IN (0, 1)),
    stop_now INTEGER NOT NULL DEFAULT 0 CHECK (stop_now IN (0, 1)),
    -- The session was taken from the Kiro IDE, and whether it went back.
    took_ide INTEGER NOT NULL DEFAULT 0 CHECK (took_ide IN (0, 1)),
    gave_back INTEGER NOT NULL DEFAULT 0 CHECK (gave_back IN (0, 1))
);
CREATE INDEX team_run_task ON team_run(task_id, id);
CREATE INDEX team_run_member ON team_run(member_id, created_at);
CREATE UNIQUE INDEX team_run_session ON team_run(session_key) WHERE state IN ('recorded', 'sent');
CREATE UNIQUE INDEX team_run_dir ON team_run(write_dir) WHERE state IN ('recorded', 'sent');

-- The IDE push's global hook file was written from this data directory
-- (idesessions.Hooks): only then may a start rewrite one that differs.
ALTER TABLE ops_state ADD COLUMN ide_hook_global INTEGER NOT NULL DEFAULT 0;

-- The CHECK constraints of team_task.state, team_attempt.mode and
-- team_artifact.origin are widened in place (see 0009): a wider CHECK
-- changes no stored row. Last: ALTER TABLE ADD COLUMN edits the stored
-- definition by its old length, so no column is added after this.
PRAGMA writable_schema = ON;
UPDATE sqlite_schema SET sql = replace(sql, '''pending'', ''paused'', ''cancelled''', '''pending'', ''paused'', ''running'', ''unclear'', ''cancelled''')
	WHERE type = 'table' AND name = 'team_task';
UPDATE sqlite_schema SET sql = replace(sql, 'mode IN (''manual'')', 'mode IN (''manual'', ''auto'')')
	WHERE type = 'table' AND name = 'team_attempt';
UPDATE sqlite_schema SET sql = replace(sql, 'origin IN (''imported'', ''generated'', ''manual'')', 'origin IN (''imported'', ''generated'', ''manual'', ''executed'')')
	WHERE type = 'table' AND name = 'team_artifact';
PRAGMA writable_schema = OFF;
