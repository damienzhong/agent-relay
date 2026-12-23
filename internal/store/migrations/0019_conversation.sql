-- 电脑端「对话」（v7 第 2 步）：每一轮你说的话和 AI 给的结论，按任务存在本机，
-- 好让控制台把任何一个旧对话完整地列出来、接着聊。手机上的消息和控制台发的
-- 消息都记在这里。文字先打过密钥的码（redact）；只留在这台 Mac 的数据目录里，
-- 不发到别处。以前的任务没有这些行，控制台用卡片里留下的标题和第一页代替。
--
-- role: owner (你说的), ai (AI 的结论). source: phone or console (owner);
-- ai rows carry the round's end (done, not_done, needs_owner and why) and
-- the evidence AgentRelay itself saw (tests, files, branch, pushes and PRs)
-- as JSON.
CREATE TABLE conv_message (
    id         INTEGER PRIMARY KEY,
    task_id    INTEGER NOT NULL REFERENCES task(id),
    round_id   INTEGER REFERENCES round(id),
    role       TEXT    NOT NULL CHECK (role IN ('owner', 'ai')),
    source     TEXT    NOT NULL DEFAULT '' CHECK (source IN ('', 'phone', 'console')),
    text       TEXT    NOT NULL,
    state      TEXT    NOT NULL DEFAULT '',
    reason     TEXT    NOT NULL DEFAULT '',
    evidence   TEXT    NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL
);
CREATE INDEX conv_message_task ON conv_message(task_id, id);
CREATE UNIQUE INDEX conv_message_round ON conv_message(round_id, role) WHERE round_id IS NOT NULL;
