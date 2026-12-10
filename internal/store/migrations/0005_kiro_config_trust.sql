-- Kiro hook and MCP configuration files the owner let run (design「Kiro
-- 执行器」工作区里的钩子和 MCP 配置). A non-interactive kiro-cli run loads
-- every file in a workspace folder's .kiro/hooks/ and .kiro/settings/ and
-- runs those hooks and MCP servers outside the sandbox; the Kiro executor
-- starts only when each such file is a row here with its current content.
--
-- path is the file's absolute path (the folder's real path joined with the
-- file's path below it); sha256 is the hex SHA-256 of the content the owner
-- read on the setup page. A changed file no longer matches and has to be
-- let run again. Rows are written and deleted only by the setup page.
CREATE TABLE kiro_config_trust (
	path       TEXT    PRIMARY KEY,
	sha256     TEXT    NOT NULL CHECK (length(sha256) = 64),
	trusted_at INTEGER NOT NULL
);
