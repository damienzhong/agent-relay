-- Configuration only. A dedicated session is reserved by member identity.
-- Saving a team never creates a task, a grant, or a model invocation.
CREATE TABLE ai_team (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL COLLATE NOCASE UNIQUE,
    project TEXT NOT NULL,
    handoff TEXT NOT NULL DEFAULT '',
    revision INTEGER NOT NULL DEFAULT 1
);
CREATE TABLE team_module (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    team_id INTEGER NOT NULL REFERENCES ai_team(id) ON DELETE CASCADE,
    name TEXT NOT NULL COLLATE NOCASE,
    UNIQUE(team_id, name)
);
CREATE TABLE team_member (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    module_id INTEGER NOT NULL REFERENCES team_module(id) ON DELETE CASCADE,
    name TEXT NOT NULL COLLATE NOCASE,
    role TEXT NOT NULL CHECK(role IN ('product','dev','qa','custom')),
    deliverable TEXT NOT NULL,
    prompt TEXT NOT NULL,
    tool TEXT NOT NULL CHECK(tool IN ('kiro','codex','claude')),
    session_id TEXT NOT NULL DEFAULT '',
    model TEXT NOT NULL DEFAULT '',
    effort TEXT NOT NULL DEFAULT '',
    per_task INTEGER NOT NULL CHECK(per_task >= 0),
    daily INTEGER NOT NULL CHECK(daily >= 0 AND (daily = 0 OR daily >= per_task)),
    UNIQUE(module_id, name),
    CHECK(session_id = '' OR tool = 'kiro'),
    CHECK(tool <> 'codex' OR model = ''),
    CHECK(effort = '' OR (tool = 'kiro' AND model <> ''))
);
CREATE UNIQUE INDEX team_bound_session ON team_member(tool,session_id) WHERE session_id <> '';
