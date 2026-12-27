-- 新角色「运维&支持」（ops）：放宽 team_member.role 的限制，不动数据。
-- 0048 加 research 时用同样的办法（原地改表定义），迁移引擎会补 schema_version 并做完整性检查。
PRAGMA writable_schema = ON;
UPDATE sqlite_schema SET sql = replace(sql, 'CHECK(role IN (''product'',''dev'',''qa'',''research'',''custom''))', 'CHECK(role IN (''product'',''dev'',''qa'',''research'',''ops'',''custom''))')
	WHERE type = 'table' AND name = 'team_member';
PRAGMA writable_schema = OFF;
