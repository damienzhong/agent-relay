package dingtalk

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"

	"agentrelay/internal/im"
)

// Upload limits of the media upload (上传媒体文件: images and files up to
// 20 MB; P32 not measured). internal/attachments keeps the same limits.
const (
	maxImage = 20 << 20
	maxFile  = 20 << 20
)

// Robot message templates of batchSend (机器人发送消息的消息类型).
const (
	msgText  = "sampleText"
	msgImage = "sampleImageMsg"
	msgFile  = "sampleFile"
)

var (
	_ im.Adapter = (*Channel)(nil)
	_ im.Files   = (*Channel)(nil)
)

// SendCard sends m to the owner of m.ChatID with m.Key as the cardBizId:
// the card renderer made it before the first send and keeps it for every
// retry and update, so the reference is the cardBizId. A line with a card
// template gets an advanced card with buttons (createAndDeliver, cards.go);
// when the platform refuses it for the template or a permission, the app
// falls back to StandardCards for this run and this card is sent again as
// one at once. Others get a StandardCard (POST
// /v1.0/im/v1.0/robot/interactiveCards/send). m.ReplyTo has no counterpart
// and is ignored.
func (c *Channel) SendCard(ctx context.Context, m im.CardMessage) (im.MessageRef, error) {
	if m.Key == "" {
		return im.MessageRef{}, &Error{Op: "card_send", Code: CodeNoCardBizID, Local: true}
	}
	o, cl, err := c.ownerOf(ctx, m.ChatID)
	if err != nil {
		return im.MessageRef{}, err
	}
	sent := false
	if o.tmpl != "" && !c.isPlain(o.client) {
		err := c.sendButtons(ctx, o, cl, m)
		switch {
		case err == nil:
			sent = true
		case templateError(err):
			c.fallBack(o.client, codeOf(err))
		default:
			return im.MessageRef{}, err
		}
	}
	if !sent {
		if err := c.sendStandard(ctx, o, cl, m); err != nil {
			return im.MessageRef{}, err
		}
	}
	c.created(m.Key, o.client)
	return im.MessageRef{Channel: ID, ID: m.Key}, nil
}

// UpdateCard replaces the content of card ref.ID, a cardBizId, with the
// API that created it: PUT /v1.0/card/instances for an advanced card, PUT
// /v1.0/im/robots/interactiveCards for a StandardCard. A cardBizId the platform does not know
// is refused (invalid.bizId); after an unsure send the card renderer takes
// that to send the card again with the same cardBizId.
func (c *Channel) UpdateCard(ctx context.Context, ref im.MessageRef, card im.Card) error {
	if ref.Channel != ID || ref.ID == "" {
		return &Error{Op: "card_update", Code: CodeBadRef, Local: true}
	}
	app, err := c.appForCard(ctx, ref.ID)
	if err != nil {
		return err
	}
	cl, err := c.clientFor(app)
	if err != nil {
		return err
	}
	return c.updateCard(ctx, cl, ref.ID, card)
}

// otoBody is the body of batchSend (批量发送人与机器人会话中机器人消息).
type otoBody struct {
	RobotCode string   `json:"robotCode"`
	UserIDs   []string `json:"userIds"`
	MsgKey    string   `json:"msgKey"`
	MsgParam  string   `json:"msgParam"`
}

// otoAnswer is its answer: the message ID and the receivers it did not
// send to.
type otoAnswer struct {
	ProcessQueryKey           string   `json:"processQueryKey"`
	InvalidStaffIDList        []string `json:"invalidStaffIdList"`
	FlowControlledStaffIDList []string `json:"flowControlledStaffIdList"`
	FilteredStaffIDList       []string `json:"filteredStaffIdList"`
}

func has(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// sendOTO sends one robot message to the owner of the private chat.
func (c *Channel) sendOTO(ctx context.Context, o chatOwner, cl *apiClient, key string, param any) (im.MessageRef, error) {
	p, err := marshal(param)
	if err != nil {
		return im.MessageRef{}, err
	}
	body, err := marshal(otoBody{RobotCode: o.client, UserIDs: []string{o.staff}, MsgKey: key, MsgParam: string(p)})
	if err != nil {
		return im.MessageRef{}, err
	}
	var out otoAnswer
	if err := cl.call(ctx, "send", http.MethodPost, pathOTOSend, body, &out); err != nil {
		return im.MessageRef{}, err
	}
	switch {
	case has(out.InvalidStaffIDList, o.staff):
		return im.MessageRef{}, &Error{Op: "send", Status: http.StatusOK, Code: CodeInvalidStaff}
	case has(out.FilteredStaffIDList, o.staff):
		return im.MessageRef{}, &Error{Op: "send", Status: http.StatusOK, Code: CodeFilteredStaff}
	case has(out.FlowControlledStaffIDList, o.staff):
		return im.MessageRef{}, &Error{Op: "send", Status: http.StatusOK, Code: CodeFlowControlled}
	}
	return im.MessageRef{Channel: ID, ID: out.ProcessQueryKey}, nil
}

// SendText sends a text message (msgKey sampleText) to the owner of
// m.ChatID; the reference is the processQueryKey. The platform has no
// idempotency field for these sends, so m.Key is not sent: a send whose
// outcome was unsure and that is retried can show twice. m.ReplyTo has no
// counterpart and is ignored.
func (c *Channel) SendText(ctx context.Context, m im.TextMessage) (im.MessageRef, error) {
	o, cl, err := c.ownerOf(ctx, m.ChatID)
	if err != nil {
		return im.MessageRef{}, err
	}
	return c.sendOTO(ctx, o, cl, msgText, map[string]string{"content": m.Text})
}

// Download opens an attachment of the owner's message: the download code
// is exchanged for a temporary link (POST /v1.0/robot/messageFiles/download
// with the robot code), which is fetched without the access token. A
// missing permission is im.ErrNoFilePermission; a wrong or expired download
// code, a link that no longer works or one that is not http(s) is
// im.ErrFileUnavailable. The body streams; the caller reads at most its
// limit and closes it.
func (c *Channel) Download(ctx context.Context, req im.FileRequest) (io.ReadCloser, error) {
	if req.Attachment.ResourceKey == "" {
		return nil, im.ErrFileUnavailable
	}
	o, cl, err := c.ownerOf(ctx, req.ChatID)
	if err != nil {
		return nil, err
	}
	body, err := marshal(map[string]string{"downloadCode": req.Attachment.ResourceKey, "robotCode": o.client})
	if err != nil {
		return nil, err
	}
	var out struct {
		DownloadURL string `json:"downloadUrl"`
	}
	if err := cl.call(ctx, "download", http.MethodPost, pathFileDownload, body, &out); err != nil {
		return nil, downloadError(err)
	}
	u, err := url.Parse(out.DownloadURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, im.ErrFileUnavailable
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, im.ErrFileUnavailable
	}
	resp, err := c.bulk.Do(r)
	if err != nil {
		return nil, &Error{Op: "fetch", Err: transport(err)}
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
			return nil, im.ErrFileUnavailable
		}
		return nil, &Error{Op: "fetch", Status: resp.StatusCode}
	}
	return resp.Body, nil
}

func downloadError(err error) error {
	var de *Error
	if !errors.As(err, &de) || de.Err != nil {
		return err
	}
	switch {
	case de.Code == CodeNoPermission:
		return fmt.Errorf("%w (%v)", im.ErrNoFilePermission, err)
	case strings.HasPrefix(de.Code, "invalidParameter."):
		return fmt.Errorf("%w (%v)", im.ErrFileUnavailable, err)
	}
	return err
}

// SendFile uploads m.Data with the media upload (an image or a file, at
// most 20 MB, never empty) and sends it to the owner of m.ChatID as an
// image (sampleImageMsg with the media_id as photoURL) or a file
// (sampleFile with the media_id, the name and its extension). The platform
// documents the file types it takes (doc, docx, xls, xlsx, ppt, pptx, zip,
// pdf, rar); others are left for it to refuse. m.ReplyTo has no
// counterpart and is ignored.
func (c *Channel) SendFile(ctx context.Context, m im.FileMessage) (im.MessageRef, error) {
	var kind string
	limit := maxFile
	switch m.Kind {
	case im.AttachmentImage:
		kind, limit = "image", maxImage
	case im.AttachmentFile:
		kind = "file"
	default:
		return im.MessageRef{}, &Error{Op: "upload", Code: CodeUnknownKind, Local: true}
	}
	switch {
	case len(m.Data) == 0:
		return im.MessageRef{}, &Error{Op: "upload", Code: CodeEmptyFile, Local: true}
	case len(m.Data) > limit:
		return im.MessageRef{}, &Error{Op: "upload", Code: CodeTooLarge, Local: true}
	}
	o, cl, err := c.ownerOf(ctx, m.ChatID)
	if err != nil {
		return im.MessageRef{}, err
	}
	media, err := cl.upload(ctx, kind, m.Name, m.Data)
	if err != nil {
		return im.MessageRef{}, err
	}
	if kind == "image" {
		return c.sendOTO(ctx, o, cl, msgImage, map[string]string{"photoURL": media})
	}
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(m.Name)), ".")
	return c.sendOTO(ctx, o, cl, msgFile, map[string]string{"mediaId": media, "fileName": m.Name, "fileType": ext})
}
