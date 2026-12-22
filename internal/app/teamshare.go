package app

import (
	"context"
	"database/sql"
	"strings"

	"agentrelay/internal/attachments"
	"agentrelay/internal/im"
	"agentrelay/internal/setup"
	"agentrelay/internal/team"
)

// ownerRecipient is where the files of a product version may go (P2.3.3
// 04A, 04D): the notification chat, only when it is a binding whose owner
// was verified (an effective, verified line, with the owner, the app and
// the owner's private chat recorded) and its channel can send files. tap,
// when not 0, is the binding a 重新发送原件 tap came through: it must be
// the notification binding (the gate already checked the tap's sender
// and chat against it). Anything it cannot confirm: nil and why; nothing
// is sent then. It is read again for every send.
func ownerRecipient(ctx context.Context, db *sql.DB, reg *im.Registry, notify, tap int64) (*team.Recipient, string) {
	if notify == 0 {
		return nil, "还没有设置接收通知的私聊"
	}
	if tap != 0 && tap != notify {
		return nil, "这个按钮不是在接收通知的私聊里点的"
	}
	var channel, app, owner, chat string
	var verified int
	err := db.QueryRowContext(ctx, `SELECT b.channel, b.app_id, b.owner_user_id, b.owner_chat_id,
		(SELECT COUNT(*) FROM setup_profile p WHERE p.binding_id=b.id AND p.effective=1 AND p.verify_state='verified')
		FROM binding b WHERE b.id=?`, notify).Scan(&channel, &app, &owner, &chat, &verified)
	switch {
	case err != nil:
		return nil, "确认不了接收通知的私聊"
	case app == "" || owner == "" || chat == "" || verified == 0:
		return nil, "接收通知的私聊还没有完成本人验证"
	}
	ad, ok := reg.Get(im.ID(channel))
	if !ok {
		return nil, "通知渠道现在没有连上"
	}
	files, ok := ad.(im.Files)
	if !ok {
		return nil, "这个渠道发不了文件"
	}
	limits := attachments.LimitsFor(im.ID(channel))
	return &team.Recipient{
		Refuse: func(name, kind string) string {
			switch {
			case attachments.CredentialName(name):
				return "的文件名像密钥或凭据文件"
			case channel == "dingtalk" && attachmentKind(kind) != im.AttachmentImage:
				return "是录屏，钉钉私聊收不了这类文件"
			}
			return ""
		},
		Send: func(ctx context.Context, name string, data []byte, kind string) error {
			_, err := files.SendFile(ctx, im.FileMessage{ChatID: chat, Kind: attachmentKind(kind), Name: name, Data: data})
			return err
		},
		Limit: func(kind string) int64 {
			if attachmentKind(kind) == im.AttachmentImage {
				return limits.Image
			}
			return limits.File
		},
	}, ""
}

// attachmentKind is how a media type goes out: a picture as an image
// message, a recording as a file.
func attachmentKind(mediaType string) string {
	if strings.HasPrefix(mediaType, "image/") && mediaType != "image/svg+xml" {
		return im.AttachmentImage
	}
	return im.AttachmentFile
}

// shareProduct sends the files of a product card's version and returns
// the cards to post (the product card first). Without the team's
// environment the card goes alone, saying nothing was sent.
func shareProduct(ctx context.Context, db *sql.DB, s *setup.Service, reg *im.Registry, notify int64, c team.Card, logf func(string, ...any)) []team.Card {
	tid, err := team.TeamOf(ctx, db, c.Task)
	if err != nil {
		logf("app: product files %s: %v", team.Code(c.Task), err)
		return []team.Card{c}
	}
	env, err := s.TeamEnv(ctx, tid)
	if err != nil {
		logf("app: product files %s: %v", team.Code(c.Task), err)
		return []team.Card{c}
	}
	rcpt, why := ownerRecipient(ctx, db, reg, notify, 0)
	cards, err := team.ShareProduct(ctx, db, env, c, rcpt, why)
	if err != nil {
		logf("app: product files %s: %v", team.Code(c.Task), err)
	}
	return cards
}
