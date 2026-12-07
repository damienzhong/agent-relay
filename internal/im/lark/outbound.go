package lark

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"time"

	cardlark "agentrelay/internal/card/lark"
	"agentrelay/internal/im"
)

// maxUUID is the platform's limit for a send's uuid.
const maxUUID = 50

// uuidOf is the uuid of a send with idempotency key key: the key itself
// (card keys are UUIDs), or a digest of a longer one.
func uuidOf(key string) string {
	if len(key) <= maxUUID {
		return key
	}
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:16])
}

// SendCard sends a card (msg_type interactive, card JSON 2.0 with
// update_multi, internal/card/lark's body as it is) into the chat, or as
// a reply to m.ReplyTo, with m.Key as the uuid: the platform posts one
// message per uuid within an hour. When the message it answers was
// recalled or deleted, the card goes out as a new message.
func (c *Channel) SendCard(ctx context.Context, m im.CardMessage) (im.MessageRef, error) {
	cl, app, err := c.clientForChat(ctx, m.ChatID)
	if err != nil {
		return im.MessageRef{}, err
	}
	key := uuidOf(m.Key)
	newBody := func() ([]byte, error) { return cardlark.CreateBody(m.ChatID, key, m.Card) }
	body, err := newBody()
	if m.ReplyTo != "" && err == nil {
		body, err = cardlark.ReplyBody(key, m.Card)
	}
	if err != nil {
		return im.MessageRef{}, &Error{Op: "send", Code: CodeCardFailed, Local: true}
	}
	id, err := c.post(ctx, cl, m.ChatID, m.ReplyTo, body, newBody, cardlark.MaxBodyBytes)
	if err != nil {
		return im.MessageRef{}, err
	}
	c.created(id, app)
	return im.MessageRef{Channel: ID, ID: id}, nil
}

// UpdateCard updates a card message in place (PATCH, body as
// internal/card/lark makes it). It refuses here, with the platform's codes,
// a message this channel sent 14 days ago or more (230031, TooOld), a sixth
// update of the message within a second (230020, RetryAfter) and a body
// over 30 KB (230025, Permanent).
func (c *Channel) UpdateCard(ctx context.Context, ref im.MessageRef, card im.Card) error {
	if ref.Channel != ID || ref.ID == "" {
		return &Error{Op: "update", Code: CodeInvalidParam, Local: true}
	}
	app, err := c.appForMessage(ctx, ref.ID)
	if err != nil {
		return err
	}
	cl, err := c.clientFor(app)
	if err != nil {
		return err
	}
	if c.tooOld(ref.ID) {
		return &Error{Op: "update", Code: CodeTooOld, Local: true}
	}
	body, err := cardlark.PatchBody(card)
	if err != nil {
		return &Error{Op: "update", Code: CodeCardFailed, Local: true}
	}
	if len(body) > cardlark.MaxBodyBytes {
		return &Error{Op: "update", Code: CodeTooLong, Local: true}
	}
	if wait := c.updateSlot(ref.ID); wait > 0 {
		return &Error{Op: "update", Code: CodeRateLimit, Local: true, Wait: wait}
	}
	return cl.patch(ctx, ref.ID, body)
}

type textContent struct {
	Text string `json:"text"`
}

type createBody struct {
	ReceiveID string `json:"receive_id"`
	MsgType   string `json:"msg_type"`
	Content   string `json:"content"`
	UUID      string `json:"uuid,omitempty"`
}

type replyBody struct {
	Content string `json:"content"`
	MsgType string `json:"msg_type"`
	UUID    string `json:"uuid,omitempty"`
}

// SendText sends a text message (msg_type text) into the chat or as a
// reply, with m.Key as the uuid, like SendCard.
func (c *Channel) SendText(ctx context.Context, m im.TextMessage) (im.MessageRef, error) {
	cl, app, err := c.clientForChat(ctx, m.ChatID)
	if err != nil {
		return im.MessageRef{}, err
	}
	content, err := marshal(textContent{Text: m.Text})
	if err != nil {
		return im.MessageRef{}, err
	}
	key := uuidOf(m.Key)
	newBody := func() ([]byte, error) {
		return marshal(createBody{ReceiveID: m.ChatID, MsgType: "text", Content: string(content), UUID: key})
	}
	body, err := newBody()
	if m.ReplyTo != "" && err == nil {
		body, err = marshal(replyBody{Content: string(content), MsgType: "text", UUID: key})
	}
	if err != nil {
		return im.MessageRef{}, err
	}
	id, err := c.post(ctx, cl, m.ChatID, m.ReplyTo, body, newBody, maxTextBody)
	if err != nil {
		return im.MessageRef{}, err
	}
	c.created(id, app)
	return im.MessageRef{Channel: ID, ID: id}, nil
}

// post sends body as a reply to replyTo, or as a new message when replyTo
// is empty or the message it answers is gone (recalled, deleted). It keeps
// the chat's 5 sends a second and the body limit.
func (c *Channel) post(ctx context.Context, cl *client, chatID, replyTo string, body []byte, newBody func() ([]byte, error), max int) (string, error) {
	op := "send"
	if replyTo != "" {
		op = "reply"
	}
	if len(body) > max {
		return "", &Error{Op: op, Code: CodeTooLong, Local: true}
	}
	if wait := c.chatSlot(chatID); wait > 0 {
		return "", &Error{Op: op, Code: CodeRateLimit, Local: true, Wait: wait}
	}
	if replyTo == "" {
		return cl.send(ctx, body)
	}
	id, err := cl.reply(ctx, replyTo, body)
	if code := codeOf(err); code != CodeRecalled && code != CodeDeleted {
		return id, err
	}
	nb, err := newBody()
	if err != nil {
		return "", err
	}
	if len(nb) > max {
		return "", &Error{Op: "send", Code: CodeTooLong, Local: true}
	}
	if wait := c.chatSlot(chatID); wait > 0 {
		return "", &Error{Op: "send", Code: CodeRateLimit, Local: true, Wait: wait}
	}
	return cl.send(ctx, nb)
}

// Download opens an attachment of the owner's message: the message
// resource (GET .../messages/:message_id/resources/:file_key, type image
// for images, file otherwise). The platform's refusal for a missing scope
// is im.ErrNoFilePermission (the app lacks im:resource, or the scope the
// platform names); a file the platform does not give (not in the message,
// over 100 MB, restricted, an unsupported kind, deleted) is
// im.ErrFileUnavailable. The body streams; the caller reads at most its
// limit and closes it.
func (c *Channel) Download(ctx context.Context, req im.FileRequest) (io.ReadCloser, error) {
	if req.MessageID == "" || req.Attachment.ResourceKey == "" {
		return nil, im.ErrFileUnavailable
	}
	cl, _, err := c.clientForChat(ctx, req.ChatID)
	if err != nil {
		return nil, err
	}
	kind := "file"
	if req.Attachment.Kind == im.AttachmentImage {
		kind = "image"
	}
	rc, err := cl.download(ctx, req.MessageID, req.Attachment.ResourceKey, kind)
	if err != nil {
		return nil, downloadError(err)
	}
	return rc, nil
}

// unavailable are the resource codes of a file the platform does not give.
var unavailable = map[int]bool{234003: true, 234004: true, 234009: true, 234037: true, 234038: true, 234040: true,
	234043: true, CodeDeleted: true, CodeRecalled: true}

func downloadError(err error) error {
	var le *Error
	if !errors.As(err, &le) {
		return err
	}
	switch {
	case le.Code == CodeScopeMissing || le.Code == CodeNoPermission:
		return fmt.Errorf("%w (%v)", im.ErrNoFilePermission, err)
	case unavailable[le.Code] || le.Code == 0 && le.Status == 404:
		return fmt.Errorf("%w (%v)", im.ErrFileUnavailable, err)
	}
	return err
}

// SendFile uploads m.Data (an image for message use, at most 10 MB, or a
// file, at most 30 MB; never empty) and sends it as an image or file
// message, as a reply to m.ReplyTo when set. When the chat had its 5
// sends this second it waits for the next.
func (c *Channel) SendFile(ctx context.Context, m im.FileMessage) (im.MessageRef, error) {
	cl, app, err := c.clientForChat(ctx, m.ChatID)
	if err != nil {
		return im.MessageRef{}, err
	}
	var msgType string
	var content []byte
	switch m.Kind {
	case im.AttachmentImage:
		if len(m.Data) == 0 || len(m.Data) > maxImage {
			return im.MessageRef{}, &Error{Op: "upload", Code: CodeTooLong, Local: true}
		}
		key, err := cl.uploadImage(ctx, m.Name, m.Data)
		if err != nil {
			return im.MessageRef{}, err
		}
		msgType = "image"
		content, err = marshal(map[string]string{"image_key": key})
		if err != nil {
			return im.MessageRef{}, err
		}
	case im.AttachmentFile:
		if len(m.Data) == 0 || len(m.Data) > maxFile {
			return im.MessageRef{}, &Error{Op: "upload", Code: CodeTooLong, Local: true}
		}
		key, err := cl.uploadFile(ctx, m.Name, m.Data)
		if err != nil {
			return im.MessageRef{}, err
		}
		msgType = "file"
		content, err = marshal(map[string]string{"file_key": key})
		if err != nil {
			return im.MessageRef{}, err
		}
	default:
		return im.MessageRef{}, &Error{Op: "upload", Code: CodeInvalidParam, Local: true}
	}
	newBody := func() ([]byte, error) {
		return marshal(createBody{ReceiveID: m.ChatID, MsgType: msgType, Content: string(content)})
	}
	body, err := newBody()
	if m.ReplyTo != "" && err == nil {
		body, err = marshal(replyBody{Content: string(content), MsgType: msgType})
	}
	if err != nil {
		return im.MessageRef{}, err
	}
	for try := 0; try < 2; try++ {
		id, err := c.post(ctx, cl, m.ChatID, m.ReplyTo, body, newBody, maxTextBody)
		var le *Error
		if errors.As(err, &le) && le.Local && le.Code == CodeRateLimit && try == 0 {
			t := time.NewTimer(le.Wait)
			select {
			case <-ctx.Done():
				t.Stop()
				return im.MessageRef{}, ctx.Err()
			case <-t.C:
			}
			continue
		}
		if err != nil {
			return im.MessageRef{}, err
		}
		c.created(id, app)
		return im.MessageRef{Channel: ID, ID: id}, nil
	}
	return im.MessageRef{}, &Error{Op: "send", Code: CodeRateLimit, Local: true, Wait: time.Second}
}
