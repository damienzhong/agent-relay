-- 成员可以单独设模型和思考强度：Claude Code 和 Codex 都能设，只设强度、不指定模型也行。
-- Kiro 和以前一样，要先指定模型才能选强度。只去掉 team_member 上的两条限制，不动数据。
PRAGMA writable_schema = ON;
UPDATE sqlite_schema SET sql = replace(sql, 'CHECK(tool <> ''codex'' OR model = ''''),
    CHECK(effort = '''' OR (tool = ''kiro'' AND model <> ''''))', 'CHECK(effort = '''' OR tool <> ''kiro'' OR model <> '''')')
	WHERE type = 'table' AND name = 'team_member';
PRAGMA writable_schema = OFF;
