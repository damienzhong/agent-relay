-- Approvals no longer expire: they wait until the owner answers or the
-- task stops (2026-12-12, the owner: 「我可能没空，不能直接当成不同意」).
--   expires_at    is 253402300799999 (9999-12-31) for approvals from now
--                 on and for those still pending
--   reminded_at   when the one reminder an hour after the approval was
--                 sent («#n 还在等你确认»), NULL before
ALTER TABLE approval ADD COLUMN reminded_at INTEGER;
UPDATE approval SET expires_at = 253402300799999 WHERE state = 'pending';
