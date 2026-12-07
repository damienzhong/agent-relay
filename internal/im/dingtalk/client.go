package dingtalk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Open platform API paths (服务端 API: 获取企业内部应用的 accessToken, 机器人发送
// 互动卡片（普通版）, 更新机器人发送互动卡片（普通版）, 批量发送人与机器人会话中机器
// 人消息, 下载机器人接收消息的文件内容; the old API's 上传媒体文件).
const (
	pathToken        = "/v1.0/oauth2/accessToken"
	pathCardSend     = "/v1.0/im/v1.0/robot/interactiveCards/send"
	pathCardUpdate   = "/v1.0/im/robots/interactiveCards"
	pathCardDeliver  = "/v1.0/card/instances/createAndDeliver"
	pathCardInstance = "/v1.0/card/instances"
	pathOTOSend      = "/v1.0/robot/oToMessages/batchSend"
	pathFileDownload = "/v1.0/robot/messageFiles/download"
	pathMediaUpload  = "/media/upload"
)

// tokenHeader carries the access token of the new API.
const tokenHeader = "x-acs-dingtalk-access-token"

// maxAnswer bounds a JSON answer read into memory.
const maxAnswer = 1 << 20

// tokenMargin is how long before its expiry an access token is replaced
// (the official SDKs keep 5 minutes).
const tokenMargin = 5 * time.Minute

// apiClient calls the open platform as one app with its access token. Bodies
// are sent exactly as given. It retries nothing except once after the
// platform says the token is invalid (the request was refused, so nothing
// was done twice).
type apiClient struct {
	base   string // the new API
	oapi   string // the old API (media upload)
	appKey string // Client ID
	secret string
	hc     *http.Client // JSON requests
	bulk   *http.Client // uploads: no overall timeout, the ctx bounds them
	now    func() time.Time

	mu      sync.Mutex
	token   string
	expires time.Time
}

// accessToken returns the cached token or asks for a new one (POST
// /v1.0/oauth2/accessToken with appKey and appSecret), kept until 5
// minutes before expireIn says it expires.
func (c *apiClient) accessToken(ctx context.Context) (string, error) {
	c.mu.Lock()
	if c.token != "" && c.now().Before(c.expires) {
		t := c.token
		c.mu.Unlock()
		return t, nil
	}
	c.mu.Unlock()
	body, err := marshal(map[string]string{"appKey": c.appKey, "appSecret": c.secret})
	if err != nil {
		return "", err
	}
	var out struct {
		AccessToken string `json:"accessToken"`
		ExpireIn    int64  `json:"expireIn"`
	}
	if err := c.do(ctx, "token", http.MethodPost, c.base+pathToken, "", body, &out); err != nil {
		return "", err
	}
	if out.AccessToken == "" {
		return "", &Error{Op: "token", Status: http.StatusOK, Err: errors.New("no access token in the answer")}
	}
	life := time.Duration(out.ExpireIn)*time.Second - tokenMargin
	if life < time.Minute {
		life = time.Minute
	}
	c.mu.Lock()
	c.token, c.expires = out.AccessToken, c.now().Add(life)
	c.mu.Unlock()
	return out.AccessToken, nil
}

// dropToken forgets token after the platform refused it.
func (c *apiClient) dropToken(token string) {
	c.mu.Lock()
	if c.token == token {
		c.token = ""
	}
	c.mu.Unlock()
}

// call sends a JSON request of the new API with the access token and
// decodes the answer into out (when not nil).
func (c *apiClient) call(ctx context.Context, op, method, path string, body []byte, out any) error {
	for try := 0; ; try++ {
		tok, err := c.accessToken(ctx)
		if err != nil {
			return err
		}
		err = c.do(ctx, op, method, c.base+path, tok, body, out)
		if try == 0 && isTokenError(err) {
			c.dropToken(tok)
			continue
		}
		return err
	}
}

func isTokenError(err error) bool {
	var de *Error
	return errors.As(err, &de) && de.Err == nil && (tokenCodes[de.Code] || de.Status == http.StatusUnauthorized)
}

// apiError is the error body of the new API.
type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// do sends one request; a 2xx answer is decoded into out.
func (c *apiClient) do(ctx context.Context, op, method, u, token string, body []byte, out any) error {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return &Error{Op: op, Err: transport(err)}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if token != "" {
		req.Header.Set(tokenHeader, token)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return &Error{Op: op, Err: transport(err)}
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if err != nil {
		return &Error{Op: op, Status: resp.StatusCode, Err: transport(err)}
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var e apiError
		_ = json.Unmarshal(data, &e)
		return &Error{Op: op, Status: resp.StatusCode, Code: e.Code, Msg: e.Message}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return &Error{Op: op, Status: resp.StatusCode, Err: errors.New("unreadable answer")}
	}
	return nil
}

// upload sends data to the old API's media upload (POST /media/upload with
// the access token in the query, multipart form field "type" and file
// "media") and returns the media_id. kind is "image" or "file".
func (c *apiClient) upload(ctx context.Context, kind, name string, data []byte) (string, error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	if err := w.WriteField("type", kind); err != nil {
		return "", err
	}
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", `form-data; name="media"; filename="`+quoteName(name)+`"`)
	ctype := mime.TypeByExtension(strings.ToLower(filepath.Ext(name)))
	if ctype == "" {
		ctype = "application/octet-stream"
	}
	h.Set("Content-Type", ctype)
	part, err := w.CreatePart(h)
	if err != nil {
		return "", err
	}
	if _, err := part.Write(data); err != nil {
		return "", err
	}
	if err := w.Close(); err != nil {
		return "", err
	}
	for try := 0; ; try++ {
		tok, err := c.accessToken(ctx)
		if err != nil {
			return "", err
		}
		id, err := c.postMedia(ctx, tok, w.FormDataContentType(), buf.Bytes())
		if try == 0 && isTokenError(err) {
			c.dropToken(tok)
			continue
		}
		return id, err
	}
}

func (c *apiClient) postMedia(ctx context.Context, token, ctype string, body []byte) (string, error) {
	u := c.oapi + pathMediaUpload + "?" + url.Values{"access_token": {token}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return "", &Error{Op: "upload", Err: transport(err)}
	}
	req.Header.Set("Content-Type", ctype)
	resp, err := c.bulk.Do(req)
	if err != nil {
		return "", &Error{Op: "upload", Err: transport(err)}
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if err != nil {
		return "", &Error{Op: "upload", Status: resp.StatusCode, Err: transport(err)}
	}
	var out struct {
		ErrCode *int   `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
		MediaID string `json:"media_id"`
	}
	if json.Unmarshal(data, &out) != nil {
		return "", &Error{Op: "upload", Status: resp.StatusCode, Err: errors.New("unreadable answer")}
	}
	switch {
	case out.ErrCode != nil && *out.ErrCode != 0:
		return "", &Error{Op: "upload", Status: resp.StatusCode, Code: strconv.Itoa(*out.ErrCode), Msg: out.ErrMsg}
	case resp.StatusCode != http.StatusOK || out.MediaID == "":
		return "", &Error{Op: "upload", Status: resp.StatusCode, Code: "no_media_id"}
	}
	return out.MediaID, nil
}

// quoteName escapes a file name for a Content-Disposition header (the
// name is already a safe file name from internal/attachments).
func quoteName(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\r", "", "\n", "").Replace(s)
}

// transport drops the URL from a transport error: it can carry the access
// token (the media upload's query) or a signed download link.
func transport(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

func marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}
