-- Initial schema (design.md「数据模型」). Times are Unix milliseconds (INTEGER).
-- Foreign keys may point at tables created further down; SQLite checks them
-- when rows are written.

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

-- Real-run verification is recorded per workspace kind: a kind that was
-- never verified takes no tasks.
CREATE TABLE executor_profile (
	id                   INTEGER PRIMARY KEY,
	executor             TEXT    NOT NULL CHECK (executor IN ('kiro', 'codex')),
	config_version       INTEGER NOT NULL DEFAULT 1,
	cli_path             TEXT    NOT NULL,
	cli_version          TEXT    NOT NULL,
	model                TEXT    NOT NULL DEFAULT '',
	effort               TEXT    NOT NULL DEFAULT '', -- Kiro only
	home_dir             TEXT    NOT NULL,            -- KIRO_HOME or CODEX_HOME
	login_state          TEXT    NOT NULL DEFAULT 'unverified' CHECK (login_state IN ('unverified', 'passed', 'failed')),
	git_run_check        TEXT    NOT NULL DEFAULT 'unverified' CHECK (git_run_check IN ('unverified', 'passed', 'failed')),
	git_run_checked_at   INTEGER,
	plain_run_check      TEXT    NOT NULL DEFAULT 'unverified' CHECK (plain_run_check IN ('unverified', 'passed', 'failed')),
	plain_run_checked_at INTEGER,
	updated_at           INTEGER NOT NULL
);

CREATE TABLE workspace (
	id                INTEGER PRIMARY KEY,
	name              TEXT    NOT NULL,
	real_path         TEXT    NOT NULL,
	detected_kind     TEXT    NOT NULL CHECK (detected_kind IN ('git', 'plain')),
	treat_as_plain    INTEGER NOT NULL DEFAULT 0 CHECK (treat_as_plain IN (0, 1)),
	kind              TEXT    NOT NULL CHECK (kind IN ('git', 'plain')),
	default_branch    TEXT,    -- git only
	copy_root         TEXT    NOT NULL,
	login_path        TEXT    NOT NULL DEFAULT '',
	build_cache_dir   TEXT    NOT NULL DEFAULT '',
	plain_file_count  INTEGER, -- plain only
	plain_total_bytes INTEGER, -- plain only
	ide_hook_written  INTEGER NOT NULL DEFAULT 0 CHECK (ide_hook_written IN (0, 1)),
	added_at          INTEGER NOT NULL,
	removed_at        INTEGER, -- marked only; copies and branches stay
	CHECK (kind = CASE WHEN treat_as_plain = 1 THEN 'plain' ELSE detected_kind END),
	CHECK (kind <> 'git' OR default_branch IS NOT NULL)
);
CREATE UNIQUE INDEX workspace_live_path ON workspace(real_path) WHERE removed_at IS NULL;

-- One row per line (channel binding + executor). effective=0 is a draft
-- that replaces the effective row atomically after verification.
CREATE TABLE setup_profile (
	id                  INTEGER PRIMARY KEY,
	binding_id          INTEGER REFERENCES binding(id),
	executor_profile_id INTEGER REFERENCES executor_profile(id),
	effective           INTEGER NOT NULL DEFAULT 0 CHECK (effective IN (0, 1)),
	verify_state        TEXT    NOT NULL DEFAULT 'unverified', -- channel verification
	line_state          TEXT    NOT NULL DEFAULT 'draft'
		CHECK (line_state IN ('draft', 'waiting_for_owner', 'verifying', 'active', 'paused')),
	pause_reason        TEXT, -- login_expired, version_unverified, guard_selfcheck_failed, config_check_failed, dependency_missing, ...
	paused_at           INTEGER,
	updated_at          INTEGER NOT NULL,
	CHECK ((line_state = 'paused') = (pause_reason IS NOT NULL AND pause_reason <> '' AND paused_at IS NOT NULL)),
	CHECK (effective = 0 OR (binding_id IS NOT NULL AND executor_profile_id IS NOT NULL))
);
CREATE UNIQUE INDEX setup_profile_one_effective ON setup_profile(binding_id) WHERE effective = 1;

-- One row per bound private chat. new_task_next is consumed with a
-- conditional update so that only one message opens the new task.
-- workspace_moved: the current workspace was removed and the chat moved to
-- the first remaining one; the next message's reply says so (consumed the
-- same way).
CREATE TABLE chat_state (
	binding_id           INTEGER PRIMARY KEY REFERENCES binding(id),
	current_task_id      INTEGER REFERENCES task(id),
	new_task_next        INTEGER NOT NULL DEFAULT 0 CHECK (new_task_next IN (0, 1)),
	current_workspace_id INTEGER REFERENCES workspace(id),
	workspace_moved      INTEGER NOT NULL DEFAULT 0 CHECK (workspace_moved IN (0, 1)),
	list_cache           TEXT    NOT NULL DEFAULT '', -- /list: number -> session ID
	list_cached_at       INTEGER,
	updated_at           INTEGER NOT NULL
);

CREATE TABLE inbound_event (
	id          INTEGER PRIMARY KEY,
	dedup_key   TEXT    NOT NULL UNIQUE,
	kind        TEXT    NOT NULL,
	result      TEXT    NOT NULL, -- includes 'refused' (intake or line paused)
	task_id     INTEGER REFERENCES task(id),
	round_id    INTEGER REFERENCES round(id),
	approval_id INTEGER REFERENCES approval(id),
	received_at INTEGER NOT NULL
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
	workspace_id            INTEGER NOT NULL REFERENCES workspace(id),
	source                  TEXT    NOT NULL CHECK (source IN ('message', 'session_import')),
	branch                  TEXT    UNIQUE, -- git workspaces only; NULL for plain
	base_commit             TEXT,           -- git: default branch commit; NULL for plain
	copy_path               TEXT,
	copy_state              TEXT    NOT NULL DEFAULT 'none' CHECK (copy_state IN ('none', 'ready', 'cleaned')),
	session_id              TEXT,
	put_back_state          TEXT    NOT NULL DEFAULT 'none'
		CHECK (put_back_state IN ('none', 'offered', 'requested', 'not_now', 'done', 'partly_done')),
	cancel_requested_at     INTEGER,
	last_activity_at        INTEGER NOT NULL,
	created_at              INTEGER NOT NULL
);

-- Timing: active_ms is the accumulated run time. last_output_at is set only
-- while the clock runs (a running run that is not held on an approval); it
-- is the anchor of the running segment and moves on every output line.
CREATE TABLE round (
	id                INTEGER PRIMARY KEY,
	task_id           INTEGER NOT NULL REFERENCES task(id),
	kind              TEXT    NOT NULL CHECK (kind IN ('initial', 'follow_up')),
	inbound_event_id  INTEGER REFERENCES inbound_event(id),
	prompt            TEXT, -- cleared when the round ends
	attachments       TEXT    NOT NULL DEFAULT '', -- attachment references from the message
	state             TEXT    NOT NULL
		CHECK (state IN ('queued', 'accepted', 'running', 'waiting_approval', 'done', 'not_done', 'needs_owner')),
	-- On an active round a non-NULL reason is a requested stop (cancelled or
	-- timed_out); on a not_done round it is the outcome.
	reason            TEXT CHECK (reason IN ('failed', 'timed_out', 'cancelled', 'interrupted', 'invalid_config')),
	replay_count      INTEGER NOT NULL DEFAULT 0 CHECK (replay_count IN (0, 1)),
	grant_approval_id INTEGER REFERENCES approval(id), -- round grant; cleared on replay
	active_ms         INTEGER NOT NULL DEFAULT 0,
	last_output_at    INTEGER,
	credits           REAL    NOT NULL DEFAULT 0,
	card_id           INTEGER REFERENCES card(id),
	started_at        INTEGER,
	ended_at          INTEGER,
	created_at        INTEGER NOT NULL
);
CREATE UNIQUE INDEX round_one_active_per_task ON round(task_id)
	WHERE state IN ('accepted', 'running', 'waiting_approval');
CREATE INDEX round_queued ON round(task_id, id) WHERE state = 'queued';

CREATE TABLE run (
	id              INTEGER PRIMARY KEY,
	round_id        INTEGER NOT NULL REFERENCES round(id),
	task_id         INTEGER NOT NULL REFERENCES task(id),
	kind            TEXT    NOT NULL CHECK (kind IN ('start', 'resume', 'approval_continue', 'replay')),
	approval_id     INTEGER UNIQUE REFERENCES approval(id),
	state           TEXT    NOT NULL
		CHECK (state IN ('pending', 'running', 'succeeded', 'failed', 'timed_out', 'cancelled', 'interrupted', 'paused_for_approval')),
	pid             INTEGER,
	proc_started_at INTEGER,
	started_at      INTEGER,
	ended_at        INTEGER,
	error_code      TEXT, -- redacted
	credits         REAL    NOT NULL DEFAULT 0,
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
	proxied             INTEGER NOT NULL DEFAULT 0 CHECK (proxied IN (0, 1)), -- push or PR run by PushProxy
	rule_id             TEXT    NOT NULL DEFAULT '',
	summary             TEXT    NOT NULL DEFAULT '', -- redacted
	state               TEXT    NOT NULL CHECK (state IN ('pending', 'approved', 'declined', 'expired')),
	decided_at          INTEGER,
	source              TEXT CHECK (source IN ('button', 'reply', 'timeout', 'stop', 'restart')),
	expires_at          INTEGER NOT NULL,
	reply_pending       INTEGER NOT NULL DEFAULT 0 CHECK (reply_pending IN (0, 1)), -- Codex: decision to send once
	card_id             INTEGER REFERENCES card(id),
	created_at          INTEGER NOT NULL,
	CHECK ((state = 'pending') = (decided_at IS NULL AND source IS NULL))
);
CREATE UNIQUE INDEX approval_one_pending_per_round ON approval(round_id) WHERE state = 'pending';

CREATE TABLE proxy_action (
	id          INTEGER PRIMARY KEY,
	task_id     INTEGER NOT NULL REFERENCES task(id),
	round_id    INTEGER NOT NULL REFERENCES round(id),
	approval_id INTEGER NOT NULL REFERENCES approval(id), -- the approval or round grant that allowed it
	kind        TEXT    NOT NULL CHECK (kind IN ('push', 'pr')),
	remote      TEXT    NOT NULL,
	branch      TEXT    NOT NULL,
	state       TEXT    NOT NULL CHECK (state IN ('running', 'succeeded', 'failed', 'unknown')),
	result      TEXT    NOT NULL DEFAULT '', -- redacted: PR link or error code
	started_at  INTEGER NOT NULL,
	ended_at    INTEGER
);

CREATE TABLE put_back (
	id               INTEGER PRIMARY KEY,
	task_id          INTEGER NOT NULL REFERENCES task(id),
	round_id         INTEGER REFERENCES round(id),
	kind             TEXT    NOT NULL CHECK (kind IN ('put_back', 'undo')),
	undo_of          INTEGER REFERENCES put_back(id),
	source           TEXT    NOT NULL CHECK (source IN ('button', 'reply')),
	state            TEXT    NOT NULL CHECK (state IN ('writing', 'waiting_choice', 'done', 'rolled_back', 'failed')),
	choice           TEXT CHECK (choice IN ('ai', 'mine')),
	backup_dir       TEXT    NOT NULL DEFAULT '',
	decided_at       INTEGER NOT NULL,
	done_at          INTEGER,
	undo_deadline    INTEGER,
	conflict_card_id INTEGER REFERENCES card(id),
	CHECK ((kind = 'undo') = (undo_of IS NOT NULL))
);
CREATE UNIQUE INDEX put_back_one_live_per_task ON put_back(task_id)
	WHERE state IN ('writing', 'waiting_choice');

CREATE TABLE put_back_file (
	id          INTEGER PRIMARY KEY,
	put_back_id INTEGER NOT NULL REFERENCES put_back(id),
	path        TEXT    NOT NULL,
	change      TEXT    NOT NULL CHECK (change IN ('added', 'modified', 'deleted')),
	base_hash   TEXT, -- NULL: file absent
	before_hash TEXT,
	after_hash  TEXT,
	state       TEXT    NOT NULL CHECK (state IN ('safe', 'conflict', 'written', 'kept_mine', 'restored')),
	UNIQUE (put_back_id, path)
);

CREATE TABLE attachment (
	id          INTEGER PRIMARY KEY,
	task_id     INTEGER NOT NULL REFERENCES task(id),
	round_id    INTEGER REFERENCES round(id),
	direction   TEXT    NOT NULL CHECK (direction IN ('in', 'out')),
	kind        TEXT    NOT NULL CHECK (kind IN ('image', 'file')),
	resource_id TEXT    NOT NULL DEFAULT '', -- platform resource key
	rel_path    TEXT    NOT NULL DEFAULT '',
	size        INTEGER NOT NULL DEFAULT 0,
	sha256      TEXT    NOT NULL DEFAULT '',
	state       TEXT    NOT NULL CHECK (state IN ('saved', 'sent', 'refused')),
	reason      TEXT    NOT NULL DEFAULT '',
	created_at  INTEGER NOT NULL
);

CREATE TABLE session_import (
	id                  INTEGER PRIMARY KEY,
	task_id             INTEGER NOT NULL UNIQUE REFERENCES task(id),
	executor            TEXT    NOT NULL CHECK (executor IN ('kiro', 'codex')),
	source_session_id   TEXT    NOT NULL,
	source_workspace_id INTEGER NOT NULL REFERENCES workspace(id),
	copied_session_id   TEXT,
	method              TEXT    NOT NULL DEFAULT 'resume' CHECK (method IN ('resume', 'summary')),
	imported_at         INTEGER NOT NULL
);

CREATE TABLE ide_notice (
	id           INTEGER PRIMARY KEY,
	dedup_key    TEXT    NOT NULL UNIQUE, -- session ID + SHA-256 of the reply
	session_id   TEXT    NOT NULL,
	workspace_id INTEGER REFERENCES workspace(id),
	card_id      INTEGER REFERENCES card(id),
	sent_at      INTEGER,
	created_at   INTEGER NOT NULL
);

CREATE TABLE intake_state (
	id         INTEGER PRIMARY KEY CHECK (id = 1),
	state      TEXT    NOT NULL CHECK (state IN ('open', 'paused')),
	source     TEXT    NOT NULL CHECK (source IN ('setup', 'command')), -- setup page or /pause, /resume
	updated_at INTEGER NOT NULL
);
INSERT INTO intake_state (id, state, source, updated_at) VALUES (1, 'open', 'setup', 0);

CREATE TABLE ops_state (
	id                  INTEGER PRIMARY KEY CHECK (id = 1),
	heartbeat_at        INTEGER,
	missing_key         TEXT    NOT NULL DEFAULT '',
	missing_notified_at INTEGER,
	daily_sent_on       TEXT    NOT NULL DEFAULT '' -- local date of the last daily status, YYYY-MM-DD
);
INSERT INTO ops_state (id) VALUES (1);

CREATE TABLE card (
	id             INTEGER PRIMARY KEY,
	channel        TEXT    NOT NULL CHECK (channel IN ('lark', 'dingtalk')),
	kind           TEXT    NOT NULL
		CHECK (kind IN ('task', 'page', 'approval', 'conflict', 'verify', 'reminder', 'ide_notice')),
	task_id        INTEGER REFERENCES task(id),
	ide_session_id TEXT,
	platform_id    TEXT    UNIQUE, -- Lark message_id or DingTalk cardBizId; NULL until known
	chat_id        TEXT    NOT NULL,
	desired_rev    INTEGER NOT NULL DEFAULT 0,
	sent_rev       INTEGER NOT NULL DEFAULT 0,
	delivery_state TEXT    NOT NULL DEFAULT 'pending',
	content        TEXT    NOT NULL DEFAULT '', -- redacted
	updated_at     INTEGER NOT NULL
);

-- Append-only: UPDATE is refused; whole rows older than 90 days are deleted.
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
	target          TEXT, -- redacted description only
	decision        TEXT,
	decision_source TEXT
);
CREATE INDEX audit_event_at ON audit_event(at);
CREATE TRIGGER audit_event_no_update BEFORE UPDATE ON audit_event
BEGIN
	SELECT RAISE(ABORT, 'audit_event is append-only');
END;
