-- AI 团队「验证已有成果」（P2.3.1）：选一个本地提交，写一句验收目标，交给
-- 独立验收；团队可以要求在 IDE 里看得到过程（只用手动交接）；验收报告的逐项
-- 证据缺项时，主人可以手动补交证据。这里的行都不会启动、唤醒或调用 AI。
--
-- ide_visible: the owner wants to watch the work in the IDE as it goes;
-- AgentRelay then only makes the handoff instruction (a manual attempt),
-- never dispatches by itself.
ALTER TABLE ai_team ADD COLUMN ide_visible INTEGER NOT NULL DEFAULT 0 CHECK (ide_visible IN (0, 1));
-- source_kind: note (an imported handoff note, P2.1) or commit (a local
-- commit the owner picked: the source snapshot is generated from these
-- columns, the reviewer works in an exported copy of the commit).
ALTER TABLE team_task ADD COLUMN source_kind TEXT NOT NULL DEFAULT 'note' CHECK (source_kind IN ('note', 'commit'));
-- goal: what the owner wants checked, as typed (basis is its first 200
-- characters on one line). branch and commit_at describe the commit.
ALTER TABLE team_task ADD COLUMN goal TEXT NOT NULL DEFAULT '';
ALTER TABLE team_task ADD COLUMN branch TEXT NOT NULL DEFAULT '';
ALTER TABLE team_task ADD COLUMN commit_at INTEGER NOT NULL DEFAULT 0;
-- mode: how the task's attempts are carried: auto (AgentRelay dispatches
-- them) or manual (the owner copies the instruction into the IDE).
ALTER TABLE team_task ADD COLUMN mode TEXT NOT NULL DEFAULT 'auto' CHECK (mode IN ('auto', 'manual'));
-- Evidence the owner handed in by hand for a check the report left
-- unverified (安排补验). The report itself is never changed; these rows
-- are shown next to it, marked 手动提交.
CREATE TABLE team_evidence (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    task_id INTEGER NOT NULL REFERENCES team_task(id),
    attempt_id INTEGER,
    item TEXT NOT NULL,
    result TEXT NOT NULL CHECK (result IN ('measured', 'failed')),
    record TEXT NOT NULL,
    file TEXT NOT NULL DEFAULT '',
    sha256 TEXT NOT NULL DEFAULT '',
    at INTEGER NOT NULL
);
CREATE INDEX team_evidence_task ON team_evidence(task_id, id);
-- team_artifact.kind is widened in place (see 0013): material (a file the
-- owner attached to the goal) and evidence (a file handed in by hand).
-- Last: no column is added after this.
PRAGMA writable_schema = ON;
UPDATE sqlite_schema SET sql = replace(sql, 'kind IN (''source'', ''package'', ''report'')', 'kind IN (''source'', ''package'', ''report'', ''material'', ''evidence'')')
	WHERE type = 'table' AND name = 'team_artifact';
PRAGMA writable_schema = OFF;
