-- 审计记录哈希链（借鉴清单 16）：每条审计记录带上一条的哈希（prev_hash）和自己的哈希
-- （entry_hash = sha256(prev_hash 和这一条的各列)）。中间被删、被改（改本来就被触发器拦着），
-- 链就对不上，设置页的安全概览能查出来。升级前的记录没有哈希，链从升级后的第一条开始。
-- 90 天清理删掉的最后一条的哈希记在 audit_anchor，清理后剩下的第一条接得上它。
ALTER TABLE audit_event ADD COLUMN prev_hash TEXT NOT NULL DEFAULT '';
ALTER TABLE audit_event ADD COLUMN entry_hash TEXT NOT NULL DEFAULT '';
CREATE TABLE audit_anchor (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    last_id INTEGER NOT NULL,
    hash TEXT NOT NULL,
    updated_at INTEGER NOT NULL
);
