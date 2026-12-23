-- AI 团队「全局测试、隔离修复、复验与上线评估」（P2.3.4）：测试报告里的问题
-- 分成可修复、需要决定、缺条件、交研发四类；可修复的由质量成员在新的独立
-- 会话里修（fix 步骤，只写本轮修复副本和修复说明），修好后复验（recheck
-- 步骤）。轮次从步骤记录里数，重启不清零。这里的行都不会启动、唤醒或调用
-- AI；旧任务不变，升级后不会被重新派发。
--
-- team_issue: one problem a test or recheck report lists (发现的问题), as
-- written: its code, words, kind (fix 可修复, decide 需要决定, missing 缺条件,
-- dev 交研发), the checks it affects and how to reproduce it; for decide
-- the options (JSON) and the tester's advice. The owner's choice on a
-- decide problem is kept here (one per problem: choice_request UNIQUE, the
-- first tap wins) and only goes into the acceptance requirements, never
-- into a permission. handed is the develop step a decision went to.
CREATE TABLE team_issue (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    task_id INTEGER NOT NULL REFERENCES team_task(id),
    step_id INTEGER NOT NULL REFERENCES team_step(id),
    code TEXT NOT NULL,
    title TEXT NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('fix', 'decide', 'missing', 'dev')),
    checks TEXT NOT NULL DEFAULT '[]',
    repro TEXT NOT NULL DEFAULT '',
    options TEXT NOT NULL DEFAULT '[]',
    advice TEXT NOT NULL DEFAULT '',
    choice TEXT NOT NULL DEFAULT '',
    choice_text TEXT NOT NULL DEFAULT '',
    choice_channel TEXT NOT NULL DEFAULT '',
    choice_request TEXT UNIQUE,
    choice_at INTEGER NOT NULL DEFAULT 0,
    handed INTEGER NOT NULL DEFAULT 0,
    at INTEGER NOT NULL,
    UNIQUE (step_id, code)
);
CREATE INDEX team_issue_task ON team_issue(task_id, id);
-- team_stop: automatic fixing stopped for a need after a check step (达到
-- 上限, 同一问题连续两轮没解决, 越界, 预算不足, 结果不明), or could not start
-- (isolation not verified, no tester, no independent reviewer: held). One
-- per step: replaying the step's end, a restart or a second tap records
-- nothing more. Every round's evidence and copy stay where they are.
CREATE TABLE team_stop (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    task_id INTEGER NOT NULL REFERENCES team_task(id),
    step_id INTEGER NOT NULL UNIQUE REFERENCES team_step(id),
    code TEXT NOT NULL CHECK (code IN ('limit', 'same', 'outside', 'budget', 'unclear', 'isolation', 'tester', 'reviewer')),
    text TEXT NOT NULL,
    at INTEGER NOT NULL
);
CREATE INDEX team_stop_task ON team_stop(task_id, id);
-- team_card: a phone card to post for a step (the product card, a result
-- card), kept until it was posted: after a restart a card still pending
-- for the step the need waits on is posted once (sent 1 after posting).
CREATE TABLE team_card (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    task_id INTEGER NOT NULL REFERENCES team_task(id),
    step_id INTEGER NOT NULL REFERENCES team_step(id),
    kind TEXT NOT NULL,
    sent INTEGER NOT NULL DEFAULT 0,
    at INTEGER NOT NULL,
    UNIQUE (step_id, kind)
);
-- The CHECK constraints of team_step.kind and team_decision.kind are
-- widened in place (see 0013, 0015, 0016): fix and recheck steps; the
-- owner's handoff to the developer (交给研发处理) and supplement (安排补验)
-- on a check step, one per step.
-- Last: no column is added after this.
PRAGMA writable_schema = ON;
UPDATE sqlite_schema SET sql = replace(sql, 'kind IN (''acceptance'', ''design'', ''develop'')', 'kind IN (''acceptance'', ''design'', ''develop'', ''fix'', ''recheck'')')
	WHERE type = 'table' AND name = 'team_step';
UPDATE sqlite_schema SET sql = replace(sql, 'kind IN (''approve'', ''revise'', ''answer'', ''redesign'')', 'kind IN (''approve'', ''revise'', ''answer'', ''redesign'', ''handoff'', ''supplement'')')
	WHERE type = 'table' AND name = 'team_decision';
PRAGMA writable_schema = OFF;
