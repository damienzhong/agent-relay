-- Claude Code becomes the third executor (claude). The four columns that
-- name an executor (executor_profile, task, session_import, workspace)
-- accept it too.
--
-- SQLite cannot alter a CHECK constraint, and rebuilding task and
-- workspace would mean rebuilding every table that references them. A
-- wider CHECK changes no stored row, so the table definitions are edited in
-- place (sqlite.org/lang_altertable.html, "Making Other Kinds Of Table
-- Schema Changes"); store.applyMigration bumps schema_version and runs an
-- integrity check after it.
PRAGMA writable_schema = ON;
UPDATE sqlite_schema SET sql = replace(sql, 'executor IN (''kiro'', ''codex'')', 'executor IN (''kiro'', ''codex'', ''claude'')')
	WHERE type = 'table' AND name IN ('executor_profile', 'task', 'session_import', 'workspace');
PRAGMA writable_schema = OFF;
