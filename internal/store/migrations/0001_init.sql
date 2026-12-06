-- Initial schema. Times are Unix milliseconds (INTEGER).

CREATE TABLE binding (
	id               INTEGER PRIMARY KEY,
	channel          TEXT    NOT NULL CHECK (channel IN ('lark', 'dingtalk')),
	platform         TEXT    NOT NULL,
	app_id           TEXT    NOT NULL,
	keychain_ref     TEXT    NOT NULL,
	tenant_id        TEXT    NOT NULL DEFAULT '',
	owner_user_id    TEXT    NOT NULL,
	owner_chat_id    TEXT    NOT NULL DEFAULT '',
	identity_version INTEGER NOT NULL DEFAULT 1,
	created_at       INTEGER NOT NULL
);

CREATE TABLE executor_profile (
	id             INTEGER PRIMARY KEY,
	executor       TEXT    NOT NULL CHECK (executor IN ('kiro', 'codex')),
	config_version INTEGER NOT NULL DEFAULT 1,
	cli_path       TEXT    NOT NULL,
	cli_version    TEXT    NOT NULL,
	model          TEXT    NOT NULL DEFAULT '',
	home_dir       TEXT    NOT NULL,
	login_state    TEXT    NOT NULL DEFAULT 'unverified',
	guard_state    TEXT    NOT NULL DEFAULT 'unverified',
	updated_at     INTEGER NOT NULL
);

CREATE TABLE workspace (
	id              INTEGER PRIMARY KEY,
	repo_path       TEXT    NOT NULL UNIQUE,
	default_branch  TEXT    NOT NULL,
	worktree_root   TEXT    NOT NULL,
	login_path      TEXT    NOT NULL DEFAULT '',
	build_cache_dir TEXT    NOT NULL DEFAULT '',
	updated_at      INTEGER NOT NULL
);

CREATE TABLE setup_profile (
	id                  INTEGER PRIMARY KEY,
	binding_id          INTEGER REFERENCES binding(id),
	executor_profile_id INTEGER REFERENCES executor_profile(id),
	status              TEXT    NOT NULL CHECK (status IN ('draft', 'active')),
	workspace_id        INTEGER REFERENCES workspace(id),
	verify_state        TEXT    NOT NULL DEFAULT 'unverified',
	updated_at          INTEGER NOT NULL
);

CREATE TABLE card (
	id             INTEGER PRIMARY KEY,
	channel        TEXT    NOT NULL CHECK (channel IN ('lark', 'dingtalk')),
	kind           TEXT    NOT NULL CHECK (kind IN ('task', 'approval', 'reminder')),
	platform_id    TEXT    UNIQUE, -- Lark message_id or DingTalk cardBizId; NULL until sent
	chat_id        TEXT    NOT NULL,
	desired_rev    INTEGER NOT NULL DEFAULT 0,
	sent_rev       INTEGER NOT NULL DEFAULT 0,
	delivery_state TEXT    NOT NULL DEFAULT 'pending',
	content        TEXT    NOT NULL DEFAULT '',
	updated_at     INTEGER NOT NULL
);

CREATE TABLE task_counter (
	id          INTEGER PRIMARY KEY CHECK (id = 1),
	next_number INTEGER NOT NULL
);
INSERT INTO task_counter (id, next_number) VALUES (1, 1);

CREATE TABLE task (
	id                      INTEGER PRIMARY KEY,
	number                  INTEGER NOT NULL UNIQUE,
	channel                 TEXT    NOT NULL CHECK (channel IN ('lark', 'dingtalk')),
	binding_id              INTEGER NOT NULL REFERENCES binding(id),
	binding_version         INTEGER NOT NULL,
	executor                TEXT    NOT NULL CHECK (executor IN ('kiro', 'codex')),
	executor_config_version INTEGER NOT NULL,
	branch                  TEXT    NOT NULL UNIQUE,
	base_commit             TEXT,
	worktree_path           TEXT,
	worktree_state          TEXT    NOT NULL DEFAULT 'none',
	session_id              TEXT,
	cancel_requested_at     INTEGER,
	last_activity_at        INTEGER NOT NULL,
	created_at              INTEGER NOT NULL
);

CREATE TABLE inbound_event (
	id          INTEGER PRIMARY KEY,
	dedup_key   TEXT    NOT NULL UNIQUE,
	kind        TEXT    NOT NULL,
	result      TEXT    NOT NULL,
	task_id     INTEGER REFERENCES task(id),
	round_id    INTEGER REFERENCES round(id),
	approval_id INTEGER REFERENCES approval(id),
	received_at INTEGER NOT NULL
);

CREATE TABLE round (
	id               INTEGER PRIMARY KEY,
	task_id          INTEGER NOT NULL REFERENCES task(id),
	kind             TEXT    NOT NULL CHECK (kind IN ('initial', 'follow_up')),
	inbound_event_id INTEGER REFERENCES inbound_event(id),
	prompt           TEXT, -- cleared when the round ends
	state            TEXT    NOT NULL CHECK (state IN ('accepted', 'running', 'waiting_approval', 'done', 'not_done', 'needs_owner')),
	reason           TEXT CHECK (reason IN ('failed', 'timed_out', 'cancelled', 'interrupted')),
	elapsed_ms       INTEGER NOT NULL DEFAULT 0,
	clock_started_at INTEGER, -- non-NULL while the run clock is ticking
	card_id          INTEGER REFERENCES card(id),
	started_at       INTEGER,
	ended_at         INTEGER,
	created_at       INTEGER NOT NULL
);
CREATE UNIQUE INDEX round_one_active_per_task ON round(task_id)
	WHERE state IN ('accepted', 'running', 'waiting_approval');

CREATE TABLE run (
	id              INTEGER PRIMARY KEY,
	round_id        INTEGER NOT NULL REFERENCES round(id),
	task_id         INTEGER NOT NULL REFERENCES task(id),
	kind            TEXT    NOT NULL CHECK (kind IN ('start', 'resume', 'approval_continue')),
	approval_id     INTEGER UNIQUE REFERENCES approval(id),
	state           TEXT    NOT NULL CHECK (state IN ('pending', 'running', 'succeeded', 'failed', 'timed_out', 'cancelled', 'interrupted', 'paused_for_approval')),
	pid             INTEGER,
	proc_started_at INTEGER,
	started_at      INTEGER,
	ended_at        INTEGER,
	error_code      TEXT,
	usage           TEXT,
	created_at      INTEGER NOT NULL
);
CREATE UNIQUE INDEX run_one_live_per_task ON run(task_id)
	WHERE state IN ('pending', 'running');

CREATE TABLE approval (
	id                  INTEGER PRIMARY KEY,
	task_id             INTEGER NOT NULL REFERENCES task(id),
	round_id            INTEGER NOT NULL REFERENCES round(id),
	run_id              INTEGER NOT NULL REFERENCES run(id),
	executor_request_id TEXT, -- Codex JSON-RPC id
	executor_item_id    TEXT, -- Codex itemId
	fingerprint         TEXT    NOT NULL,
	rule_id             TEXT    NOT NULL DEFAULT '',
	summary             TEXT    NOT NULL DEFAULT '',
	state               TEXT    NOT NULL CHECK (state IN ('pending', 'approved', 'declined', 'expired')),
	decided_at          INTEGER,
	source              TEXT CHECK (source IN ('button', 'reply', 'timeout', 'stop', 'restart')),
	expires_at          INTEGER NOT NULL,
	grant_used_at       INTEGER,
	reply_pending       INTEGER NOT NULL DEFAULT 0, -- Codex: decision waiting to be sent once
	card_id             INTEGER REFERENCES card(id),
	created_at          INTEGER NOT NULL
);
CREATE INDEX approval_grant ON approval(task_id, fingerprint) WHERE state = 'approved' AND grant_used_at IS NULL;

CREATE TABLE audit_event (
	id              INTEGER PRIMARY KEY,
	at              INTEGER NOT NULL,
	event_type      TEXT    NOT NULL,
	channel         TEXT,
	binding_id      INTEGER,
	task_number     INTEGER,
	round_id        INTEGER,
	run_id          INTEGER,
	level           TEXT,
	rule_id         TEXT,
	target          TEXT,
	decision        TEXT,
	decision_source TEXT
);
CREATE INDEX audit_event_at ON audit_event(at);

CREATE TABLE intake_state (
	id         INTEGER PRIMARY KEY CHECK (id = 1),
	state      TEXT    NOT NULL CHECK (state IN ('open', 'paused')),
	updated_at INTEGER NOT NULL
);
INSERT INTO intake_state (id, state, updated_at) VALUES (1, 'open', 0);

CREATE TABLE control_action (
	id      INTEGER PRIMARY KEY,
	at      INTEGER NOT NULL,
	action  TEXT    NOT NULL,
	source  TEXT    NOT NULL,
	task_id INTEGER REFERENCES task(id),
	result  TEXT    NOT NULL
);
