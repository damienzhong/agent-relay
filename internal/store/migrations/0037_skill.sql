-- 技能（「技能与记忆」第一个标签）：每个 skill 给哪个 AI 助手用，只管 AgentRelay
-- 自己的对话和团队，不动 skill 文件夹。没有行就是默认值（internal/skills）。
-- scope：空是全局（用户主目录里的），否则是项目文件夹的绝对路径。
CREATE TABLE skill_switch (
    scope      TEXT    NOT NULL,
    name       TEXT    NOT NULL,
    tool       TEXT    NOT NULL CHECK (tool IN ('claude', 'codex', 'kiro')),
    enabled    INTEGER NOT NULL CHECK (enabled IN (0, 1)),
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (scope, name, tool)
);
-- 同名的 skill 在几个文件夹里内容不同时，用户选了用哪个文件夹的那份。
CREATE TABLE skill_pick (
    scope      TEXT    NOT NULL,
    name       TEXT    NOT NULL,
    root       TEXT    NOT NULL,
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (scope, name)
);
