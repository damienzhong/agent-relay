-- Custom models become the fourth executor (custom, design 第 3–6 版): the
-- columns that name an executor or a team member's tool accept it, the
-- same in-place CHECK edit as 0009 (a wider CHECK changes no stored row).
-- A custom model member may set its own thinking effort (第 6 版: 也可以给
-- 这位成员单独改), like a Kiro member.
--
-- The columns custom models add are in 0036: ALTER TABLE is not run in
-- the transaction that edits the schema in place.
PRAGMA writable_schema = ON;
UPDATE sqlite_schema SET sql = replace(sql, 'executor IN (''kiro'', ''codex'', ''claude'')', 'executor IN (''kiro'', ''codex'', ''claude'', ''custom'')')
	WHERE type = 'table' AND name IN ('executor_profile', 'task', 'session_import', 'workspace');
UPDATE sqlite_schema SET sql = replace(sql, 'tool IN (''kiro'',''codex'',''claude'')', 'tool IN (''kiro'',''codex'',''claude'',''custom'')')
	WHERE type = 'table' AND name = 'team_member';
UPDATE sqlite_schema SET sql = replace(sql, 'CHECK(effort = '''' OR (tool = ''kiro'' AND model <> ''''))', 'CHECK(effort = '''' OR (tool IN (''kiro'', ''custom'') AND model <> ''''))')
	WHERE type = 'table' AND name = 'team_member';
UPDATE sqlite_schema SET sql = replace(sql, 'tool IN (''kiro'', ''codex'', ''claude'')', 'tool IN (''kiro'', ''codex'', ''claude'', ''custom'')')
	WHERE type = 'table' AND name = 'team_run';
PRAGMA writable_schema = OFF;
