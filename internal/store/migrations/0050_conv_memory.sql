-- 从对话里自动记（技能与记忆）：你在普通对话里说过的长期要求，由这个对话自己的
-- AI 助手提取成一句话，按项目文件夹保存，这个项目的新会话开始时带上。
--
-- 和 memory 分开放：那里的规矩是你定的、你确认过的，团队派活会带上，还会写进
-- steering 文件；这里的没有经过你确认，只给同一个文件夹的对话用，不写进任何文件，
-- 也不算进「变聪明了吗」。只存在本机。时间都是 Unix 毫秒。

-- 一条记忆一行。你在记忆页删掉就是删掉这一行，不留底。
CREATE TABLE conv_memory (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,                         -- 记忆编号，不重用：模型替换或删除时用它指明是哪条
    folder     TEXT    NOT NULL,                                          -- 项目主文件夹的真实路径（workspace.real_path），各助手共用
    text       TEXT    NOT NULL CHECK (length(text) BETWEEN 1 AND 120),   -- 记忆正文，一句话，已去掉密钥
    message_id INTEGER NOT NULL REFERENCES conv_message(id),              -- 来自你的哪条消息，替换后指向新的那条
    created_at INTEGER NOT NULL,                                          -- 第一次记下的时间
    updated_at INTEGER NOT NULL,                                          -- 最近一次替换的时间，没替换过等于 created_at
    UNIQUE (folder, text)                                                 -- 同一项目不重复记；按 folder 读取也用这个索引
);

-- 每个对话读到哪里，一个对话一行。只前进，不后退：删掉的记忆不会从旧消息里再冒出来。
CREATE TABLE conv_memory_cursor (
    task_id         INTEGER PRIMARY KEY REFERENCES task(id),              -- 哪个对话
    last_message_id INTEGER NOT NULL                                      -- 已处理到的 conv_message.id，之后的才是新消息
);

-- 每次提取一行，记用量和结果，不存正文。保留 90 天。
CREATE TABLE conv_memory_batch (
    id         INTEGER PRIMARY KEY,                                       -- 提取编号
    task_id    INTEGER NOT NULL REFERENCES task(id),                      -- 哪个对话，用的助手见 task.executor
    up_to      INTEGER NOT NULL,                                          -- 这批处理到的 conv_message.id
    tokens_in  INTEGER NOT NULL DEFAULT 0,                                -- 输入 token，助手不报时是 0
    tokens_out INTEGER NOT NULL DEFAULT 0,                                -- 输出 token，助手不报时是 0
    credits    REAL    NOT NULL DEFAULT 0,                                -- 消耗的 credits，只有 Kiro 报
    changed    INTEGER NOT NULL DEFAULT 0,                                -- 新增、替换、删除的记忆条数合计
    error      TEXT    NOT NULL DEFAULT '',                               -- 失败原因代码（timeout、bad_answer、no_answer），成功时为空
    created_at INTEGER NOT NULL                                           -- 提取结束的时间
);
-- 数同一批失败了几次，满 3 次就跳过
CREATE INDEX conv_memory_batch_task ON conv_memory_batch(task_id, up_to);

-- 升级前的对话不回头提取：游标直接放到每个对话的最后一条消息
INSERT INTO conv_memory_cursor (task_id, last_message_id)
    SELECT task_id, MAX(id) FROM conv_message GROUP BY task_id;
