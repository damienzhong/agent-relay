-- AI 团队「发布授权、执行、上线验证与回滚」（P3）：AgentRelay 只编排、核对和
-- 记录；合并、部署、验证和回滚都由团队配置的发布执行程序完成。这里的行都不会
-- 启动、唤醒或调用 AI，也不会调用发布执行程序；旧任务不变，升级后不会被重新
-- 派发，也不会补发卡片。
--
-- team_release_config: a team's release program (an absolute path to a
-- regular, executable file, not a link, with its SHA-256, size and mode
-- as checked when saved) and its environments (JSON: name, production).
-- Every call checks the file again against these.
CREATE TABLE team_release_config (
    team_id INTEGER PRIMARY KEY REFERENCES ai_team(id),
    program TEXT NOT NULL,
    sha256 TEXT NOT NULL,
    size INTEGER NOT NULL,
    mode INTEGER NOT NULL,
    envs TEXT NOT NULL DEFAULT '[]',
    updated_at INTEGER NOT NULL
);
-- team_release: one plan (发布计划 R-<task>-<n>, or a rollback plan
-- R-<task>-<n>-B with parent set) and what became of it. The plan's facts
-- (plan, JSON) are the program's plan report as recorded, and digest the
-- SHA-256 of them with the accepted commit, the environment, the actions
-- and the program's SHA-256: the owner approves exactly that. approval is
-- the approving request (UNIQUE: one authorisation, used once). held is 1
-- while the plan occupies its project and environment (one release at a
-- time: the partial unique index).
CREATE TABLE team_release (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    task_id INTEGER NOT NULL REFERENCES team_task(id),
    team_id INTEGER NOT NULL,
    code TEXT NOT NULL UNIQUE,
    kind TEXT NOT NULL CHECK (kind IN ('release', 'rollback')),
    parent INTEGER REFERENCES team_release(id),
    env TEXT NOT NULL,
    production INTEGER NOT NULL DEFAULT 0,
    commit_sha TEXT NOT NULL DEFAULT '',
    target TEXT NOT NULL DEFAULT '',
    check_step INTEGER NOT NULL DEFAULT 0,
    plan TEXT NOT NULL DEFAULT '{}',
    digest TEXT NOT NULL,
    program_sha TEXT NOT NULL,
    expires_at INTEGER NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('plan', 'void', 'cancelled', 'blocked', 'approved', 'running', 'paused', 'unclear',
        'reconfirm', 'manual', 'failed', 'verify_failed', 'live', 'rolled_back')),
    reason TEXT NOT NULL DEFAULT '',
    diff TEXT NOT NULL DEFAULT '[]',
    -- void_kind: why a plan is void, expired (it may be planned again) or
    -- changed (the facts moved: the team checks again); moved_to: the main
    -- branch's new HEAD when it moved.
    void_kind TEXT NOT NULL DEFAULT '' CHECK (void_kind IN ('', 'expired', 'changed')),
    moved_to TEXT NOT NULL DEFAULT '',
    pause_after INTEGER NOT NULL DEFAULT 0,
    held INTEGER NOT NULL DEFAULT 0,
    approval TEXT UNIQUE,
    approved_channel TEXT NOT NULL DEFAULT '',
    approved_at INTEGER NOT NULL DEFAULT 0,
    manual_note TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);
CREATE INDEX team_release_task ON team_release(task_id, id);
CREATE UNIQUE INDEX team_release_one ON team_release(team_id, env) WHERE held = 1;
-- team_release_step: one call of a write action (merge, deploy, verify,
-- rollback) or a status query, with its request code, state, the
-- program's receipt (JSON, kept as data only) and times. A write action
-- is recorded before it is called (state sending) and is never called
-- again under the same attempt: UNIQUE (release_id, action, attempt).
CREATE TABLE team_release_step (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    release_id INTEGER NOT NULL REFERENCES team_release(id),
    action TEXT NOT NULL CHECK (action IN ('plan', 'merge', 'deploy', 'status', 'verify', 'rollback')),
    attempt INTEGER NOT NULL DEFAULT 1,
    request TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('sending', 'done', 'failed', 'unclear', 'not_run')),
    receipt TEXT NOT NULL DEFAULT '{}',
    log TEXT NOT NULL DEFAULT '',
    started_at INTEGER NOT NULL,
    ended_at INTEGER NOT NULL DEFAULT 0,
    UNIQUE (release_id, action, attempt)
);
CREATE INDEX team_release_step_release ON team_release_step(release_id, id);
-- team_release_card: a phone card of a release (notice, confirm, live,
-- failure, rolled back), recorded before it is posted: a notice that did
-- not go out is posted again, nothing else is done again.
CREATE TABLE team_release_card (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    release_id INTEGER NOT NULL REFERENCES team_release(id),
    kind TEXT NOT NULL,
    sent INTEGER NOT NULL DEFAULT 0,
    at INTEGER NOT NULL,
    UNIQUE (release_id, kind)
);
-- P2.3.4's result cards of the tasks before this upgrade count as posted:
-- an upgrade never posts an assessment card again (约定 12).
INSERT OR IGNORE INTO team_card (task_id, step_id, kind, sent, at)
SELECT t.id, s.id, 'assess', 1, t.updated_at FROM team_task t JOIN team_step s ON s.id = (SELECT MAX(id) FROM team_step WHERE task_id = t.id)
WHERE t.source_kind = 'need' AND s.kind IN ('acceptance', 'fix', 'recheck');
