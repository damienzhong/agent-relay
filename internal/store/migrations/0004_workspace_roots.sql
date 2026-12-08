-- Workspaces per executor, Kiro workspaces with several folders (task 24,
-- design「工作区」and「数据模型」).
--
-- workspace.executor is kiro or codex; the two lists are separate. A
-- workspace's folders are workspace_root rows, numbered in the order they
-- were added (the live one with the lowest ordinal is the primary folder,
-- the executor's working directory). Each folder has its own kind,
-- default branch, PATH, build cache directory and IDE hook mark. Among
-- live folders of live workspaces, a real path is unique per executor;
-- setup checks that in its write transaction (the executor lives on
-- workspace, so no partial index can say it).
--
-- The single-folder columns of workspace stay, read and never written:
-- new rows put placeholders in the NOT NULL ones (real_path '', kind
-- plain, copy_root ''), so the live-path index of 0001 goes. Old
-- workspaces do not know their executor: they are all marked removed (the
-- folders are not touched) and keep their columns, which history cards of
-- their tasks read. The owner adds workspaces again on the setup page
-- (2026-12-08). Chats lose their current workspace; their next message
-- opens a new task once a workspace of the line's executor is added.
ALTER TABLE workspace ADD COLUMN executor TEXT CHECK (executor IN ('kiro', 'codex'));
CREATE TABLE workspace_root (
	id               INTEGER PRIMARY KEY,
	workspace_id     INTEGER NOT NULL REFERENCES workspace(id),
	ordinal          INTEGER NOT NULL, -- 0 is the first folder added
	real_path        TEXT    NOT NULL,
	kind             TEXT    NOT NULL CHECK (kind IN ('git', 'plain')),
	default_branch   TEXT,    -- git only
	login_path       TEXT    NOT NULL DEFAULT '',
	build_cache_dir  TEXT    NOT NULL DEFAULT '',
	ide_hook_written INTEGER NOT NULL DEFAULT 0 CHECK (ide_hook_written IN (0, 1)),
	added_at         INTEGER NOT NULL,
	removed_at       INTEGER, -- the folder was taken out of its workspace; files stay
	CHECK (kind <> 'git' OR default_branch IS NOT NULL),
	UNIQUE (workspace_id, ordinal)
);
DROP INDEX workspace_live_path;
UPDATE workspace SET removed_at = CAST(strftime('%s', 'now') AS INTEGER) * 1000 WHERE removed_at IS NULL;
UPDATE chat_state SET current_workspace_id = NULL, workspace_moved = 0, new_task_next = 1
	WHERE current_workspace_id IS NOT NULL;
