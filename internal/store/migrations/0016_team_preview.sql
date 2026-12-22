-- AI 团队「成品预览与体验送测」（P2.3.3）：研发交付的每一版成品（研发步骤）
-- 记下它的内容摘要；主人看成品、在截图上圈选反馈、让研发出新的一版，或通过
-- 体验交给独立测试。这里的行都不会启动、唤醒或调用 AI；旧任务不变，升级后
-- 不会被重新派发。
--
-- team_product: one product version (成品第 n 版) per develop step, recorded
-- when the developer's report is accepted with 已完成: the content digest
-- of the developer's copy relative to what was exported (the version the
-- owner experiences, and the one handed to the tester), the copy and the
-- approved design version it was built from.
CREATE TABLE team_product (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    task_id INTEGER NOT NULL REFERENCES team_task(id),
    step_id INTEGER NOT NULL UNIQUE REFERENCES team_step(id),
    n INTEGER NOT NULL,
    digest TEXT NOT NULL,
    copy TEXT NOT NULL,
    design INTEGER NOT NULL,
    at INTEGER NOT NULL
);
CREATE INDEX team_product_task ON team_product(task_id, n);
-- team_mark: one piece of the owner's feedback on a product version: the
-- picture it is about (its path and SHA-256 as delivered), the marks drawn
-- on it (JSON; boxes and arrows, coordinates as fractions of the picture's
-- own width and height) and the words. A draft (sent 0) is kept until the
-- owner sends the feedback; sending turns all drafts of the version into
-- the revise decision's material.
CREATE TABLE team_mark (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    task_id INTEGER NOT NULL REFERENCES team_task(id),
    step_id INTEGER NOT NULL REFERENCES team_step(id),
    digest TEXT NOT NULL,
    path TEXT NOT NULL,
    sha256 TEXT NOT NULL,
    shapes TEXT NOT NULL DEFAULT '[]',
    text TEXT NOT NULL DEFAULT '',
    request TEXT NOT NULL UNIQUE,
    sent INTEGER NOT NULL DEFAULT 0,
    at INTEGER NOT NULL
);
CREATE INDEX team_mark_step ON team_mark(step_id, id);
-- team_resend: an attachment of a product version sent again to the phone
-- (only that version's original file, once per version and file).
CREATE TABLE team_resend (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    task_id INTEGER NOT NULL REFERENCES team_task(id),
    step_id INTEGER NOT NULL REFERENCES team_step(id),
    path TEXT NOT NULL,
    sha256 TEXT NOT NULL,
    request TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('sending', 'sent', 'failed', 'local')),
    reason TEXT NOT NULL DEFAULT '',
    at INTEGER NOT NULL,
    UNIQUE (step_id, path)
);
-- team_decision.kind is widened in place (see 0013, 0015): redesign (the
-- developer's change goes past the approved design: back to the product
-- member). A decision on a develop step is the owner's on that product
-- version: revise (反馈修改), approve (通过体验，交给测试) or redesign; one per
-- version (UNIQUE step_id, as for a design version).
-- Last: no column is added after this.
PRAGMA writable_schema = ON;
UPDATE sqlite_schema SET sql = replace(sql, 'kind IN (''approve'', ''revise'', ''answer'')', 'kind IN (''approve'', ''revise'', ''answer'', ''redesign'')')
	WHERE type = 'table' AND name = 'team_decision';
PRAGMA writable_schema = OFF;
