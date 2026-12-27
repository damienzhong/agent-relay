-- 成员表现和分工提议（v7 第 8 步，需求 27、29、33，13g-members、手机 ㉛～㉝）。
-- 成员表现每次从派活记录里现算，不存。这里只存分工提议：同一类活（kind：design、
-- develop、fix），别的团队或别的成员用另一个工具（to_tool）做得明显好，才提议把这个
-- 成员换过去。from_*、to_* 是提议时两边的数（n 是需求数，v 是平均返工）。
--
-- state：proposed 等主人定；accepted 主人点了换，成员手上还有活，做完再换；applied
-- 换好了；declined 主人不换（30 天内不再提同一条）；reverted 主人换回去了。
-- old 是换之前成员的工具、模型、会话和预算（JSON），换回去用；旧会话不删。
CREATE TABLE member_proposal (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    team_id    INTEGER NOT NULL,
    member_id  INTEGER NOT NULL,
    kind       TEXT    NOT NULL CHECK (kind IN ('design', 'develop', 'fix')),
    from_tool  TEXT    NOT NULL,
    to_tool    TEXT    NOT NULL,
    from_n     INTEGER NOT NULL,
    from_v     REAL    NOT NULL,
    to_n       INTEGER NOT NULL,
    to_v       REAL    NOT NULL,
    to_team    TEXT    NOT NULL DEFAULT '',
    state      TEXT    NOT NULL CHECK (state IN ('proposed', 'accepted', 'applied', 'declined', 'reverted')),
    old        TEXT    NOT NULL DEFAULT '',
    channel    TEXT    NOT NULL DEFAULT '',
    sent       INTEGER NOT NULL DEFAULT 0 CHECK (sent IN (0, 1)),
    created_at INTEGER NOT NULL,
    decided_at INTEGER NOT NULL DEFAULT 0,
    applied_at INTEGER NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX member_proposal_open ON member_proposal(member_id) WHERE state IN ('proposed', 'accepted');
