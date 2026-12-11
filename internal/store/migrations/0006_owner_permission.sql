-- The console (控制台) lets the owner turn four 先问你 actions into 直接做
-- per folder, and decide approvals on the Mac.
--
-- owner_permission: one row per folder (workspace_root) and permission the
-- owner changed; no row means 先问你. Rows of a removed folder stay and no
-- longer apply. perm_key:
--   push           ask.push performed by PushProxy (current branch, PR)
--   delete_merged  git branch -d/-D and git worktree remove of branches
--                  already merged into the default branch
--   dependency     ask.dependency
--   discard        ask.discard (switch branch, discard changes, rewrite
--                  local commits)
CREATE TABLE owner_permission (
	root_id    INTEGER NOT NULL REFERENCES workspace_root(id),
	perm_key   TEXT    NOT NULL CHECK (perm_key IN ('push', 'delete_merged', 'dependency', 'discard')),
	allowed    INTEGER NOT NULL CHECK (allowed IN (0, 1)),
	updated_at INTEGER NOT NULL,
	PRIMARY KEY (root_id, perm_key)
);

-- approval.via says how an approved or declined approval was decided
-- beyond its source:
--   console     the owner pressed 同意 / 不同意 in the console (source button)
--   owner_rule  a push the owner allowed for the folder: recorded as
--               approved at once, without a card, so PushProxy has an
--               approval to run under (source button)
-- NULL for everything decided in the chat or by the system. (A new column
-- because SQLite cannot widen the CHECK of approval.source, and the table
-- cannot be rebuilt inside the migration transaction while foreign keys
-- point at it.)
ALTER TABLE approval ADD COLUMN via TEXT CHECK (via IN ('console', 'owner_rule'));
