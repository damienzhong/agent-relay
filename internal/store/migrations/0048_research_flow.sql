-- 先认清交出来的是什么（v27 17a）：新角色「调研」（research）和新流程「调研整理」（research）：
-- 调研成员读代码、文档和资料，交一份报告给用户看结论；只读，不进测试，也不合进 main。
-- 只放宽 team_member.role 和 team_task.need_flow 的两条限制，不动数据。
-- team_task.member_models：交活时给这件活的成员挑的模型和思考强度（JSON，按角色），
-- 例如 {"dev":{"model":"claude-sonnet-4.5","effort":"low"}}；空的就用成员自己的设置。
-- 只对这一件活生效，不改成员本身的配置。
-- 先加列（ALTER TABLE 按读进来的表定义算位置），再改限制。
ALTER TABLE team_task ADD COLUMN member_models TEXT NOT NULL DEFAULT '';
PRAGMA writable_schema = ON;
UPDATE sqlite_schema SET sql = replace(sql, 'CHECK(role IN (''product'',''dev'',''qa'',''custom''))', 'CHECK(role IN (''product'',''dev'',''qa'',''research'',''custom''))')
	WHERE type = 'table' AND name = 'team_member';
UPDATE sqlite_schema SET sql = replace(sql, 'CHECK (need_flow IN (''feature'', ''small'', ''fix'', ''solo''))', 'CHECK (need_flow IN (''feature'', ''small'', ''fix'', ''solo'', ''research''))')
	WHERE type = 'table' AND name = 'team_task';
PRAGMA writable_schema = OFF;
