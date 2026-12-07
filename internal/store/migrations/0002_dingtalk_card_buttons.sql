-- DingTalk card buttons (task 22, design「钉钉企业应用机器人」卡片): the
-- interactive card template a DingTalk line sends its cards with ('' is
-- the StandardCard fallback without buttons), and which API each DingTalk
-- card was created with, so its updates use the same one.
ALTER TABLE binding ADD COLUMN card_template_id TEXT NOT NULL DEFAULT '';

CREATE TABLE dingtalk_card (
	biz_id      TEXT    PRIMARY KEY, -- cardBizId, also the advanced card's outTrackId
	template_id TEXT    NOT NULL,    -- the advanced card's template; StandardCard cards have no row
	created_at  INTEGER NOT NULL
);
