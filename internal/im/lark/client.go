package lark

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Open platform API paths (服务端 API: 自建应用获取 tenant_access_token, 发送
// 消息, 回复消息, 更新应用发送的消息卡片, 获取消息中的资源文件, 上传图片, 上传
// 文件).
const (
	pathToken    = "/open-apis/auth/v3/tenant_access_token/internal"
	pathMessages = "/open-apis/im/v1/messages"
	pathImages   = "/open-apis/im/v1/images"
	pathFiles    = "/open-apis/im/v1/files"
)

// maxAnswer bounds a JSON answer read into memory.
const maxAnswer = 1 << 20

// tokenMargin is how long before its expiry a tenant token is replaced.
const tokenMargin = 5 * time.Minute

// client calls the open platform API as one app with its tenant access
// token. Bodies are sent exactly as given, so the sizes checked are the
// sizes sent. It retries nothing except once after the platform says the
// token is invalid (the request was refused, so nothing was done twice).
type client struct {
	base   string
	appID  string
	secret string
	hc     *http.Client
	now    func() time.Time

	mu      sync.Mutex
	token   string
	expires time.Time
}

func (c *client) tenantToken(ctx context.Context) (string, error) {
	c.mu.Lock()
	if c.token != "" && c.now().Before(c.expires) {
		t := c.token
		c.mu.Unlock()
		return t, nil
	}
	c.mu.Unlock()
	body, err := marshal(map[string]string{"app_id": c.appID, "app_secret": c.secret})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+pathToken, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	resp, err := c.hc.Do(req)
	if err != nil {
		return "", &Error{Op: "token", Err: transport(err)}
	}
	defer resp.Body.Close()
	var out struct {
		Code   int    `json:"code"`
		Msg    string `json:"msg"`
		Token  string `json:"tenant_access_token"`
		Expire int    `json:"expire"`
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if err != nil {
		return "", &Error{Op: "token", Status: resp.StatusCode, Err: transport(err)}
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return "", &Error{Op: "token", Status: resp.StatusCode, Err: errors.New("unreadable answer")}
	}
	if out.Code != 0 || out.Token == "" {
		return "", &Error{Op: "token", Status: resp.StatusCode, Code: out.Code, Msg: out.Msg}
	}
	life := time.Duration(out.Expire)*time.Second - tokenMargin
	if life < time.Minute {
		life = time.Minute
	}
	c.mu.Lock()
	c.token, c.expires = out.Token, c.now().Add(life)
	c.mu.Unlock()
	return out.Token, nil
}

// dropToken forgets token after the platform refused it.
func (c *client) dropToken(token string) {
	c.mu.Lock()
	if c.token == token {
		c.token = ""
	}
	c.mu.Unlock()
}

// request sends one API request; the caller closes the body.
func (c *client) request(ctx context.Context, op, method, path string, query url.Values, ctype string, body []byte) (*http.Response, string, error) {
	tok, err := c.tenantToken(ctx)
	if err != nil {
		return nil, "", err
	}
	u := c.base + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, "", &Error{Op: op, Err: transport(err)}
	}
	return resp, tok, nil
}

// answer is the envelope of every JSON answer.
type answer struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

// readAnswer decodes a JSON answer. It returns the token-invalid code
// separately so the caller can try once more.
func readAnswer(op string, resp *http.Response) (answer, error) {
	var a answer
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if err != nil {
		return a, &Error{Op: op, Status: resp.StatusCode, Err: transport(err)}
	}
	if err := json.Unmarshal(data, &a); err != nil {
		if resp.StatusCode/100 != 2 {
			return a, &Error{Op: op, Status: resp.StatusCode, Wait: resetAfter(resp)}
		}
		return a, &Error{Op: op, Status: resp.StatusCode, Err: errors.New("unreadable answer")}
	}
	if a.Code != 0 {
		return a, &Error{Op: op, Status: resp.StatusCode, Code: a.Code, Msg: a.Msg, Wait: resetAfter(resp)}
	}
	if resp.StatusCode/100 != 2 {
		return a, &Error{Op: op, Status: resp.StatusCode, Wait: resetAfter(resp)}
	}
	return a, nil
}

// call sends a request with a JSON answer and decodes its data into out
// (nil: ignore it).
func (c *client) call(ctx context.Context, op, method, path string, query url.Values, ctype string, body []byte, out any) error {
	for attempt := 0; ; attempt++ {
		resp, tok, err := c.request(ctx, op, method, path, query, ctype, body)
		if err != nil {
			return err
		}
		a, err := readAnswer(op, resp)
		resp.Body.Close()
		if err != nil {
			if attempt == 0 && tokenCodes[codeOf(err)] {
				c.dropToken(tok)
				continue
			}
			return err
		}
		if out != nil && len(a.Data) > 0 {
			if err := json.Unmarshal(a.Data, out); err != nil {
				return &Error{Op: op, Status: resp.StatusCode, Err: errors.New("unreadable answer")}
			}
		}
		return nil
	}
}

const jsonType = "application/json; charset=utf-8"

type messageData struct {
	MessageID string `json:"message_id"`
}

// send posts a new message into a chat (receive_id_type chat_id).
func (c *client) send(ctx context.Context, body []byte) (string, error) {
	var d messageData
	err := c.call(ctx, "send", http.MethodPost, pathMessages, url.Values{"receive_id_type": {"chat_id"}}, jsonType, body, &d)
	if err == nil && d.MessageID == "" {
		err = &Error{Op: "send", Err: errors.New("no message_id in the answer")}
	}
	return d.MessageID, err
}

// reply posts a message as a reply to msgID.
func (c *client) reply(ctx context.Context, msgID string, body []byte) (string, error) {
	var d messageData
	err := c.call(ctx, "reply", http.MethodPost, pathMessages+"/"+url.PathEscape(msgID)+"/reply", nil, jsonType, body, &d)
	if err == nil && d.MessageID == "" {
		err = &Error{Op: "reply", Err: errors.New("no message_id in the answer")}
	}
	return d.MessageID, err
}

// patch updates the card message msgID.
func (c *client) patch(ctx context.Context, msgID string, body []byte) error {
	return c.call(ctx, "update", http.MethodPatch, pathMessages+"/"+url.PathEscape(msgID), nil, jsonType, body, nil)
}

// uploadImage uploads an image for a message (image_type message).
func (c *client) uploadImage(ctx context.Context, name string, data []byte) (string, error) {
	body, ctype, err := multipartBody([][2]string{{"image_type", "message"}}, "image", name, data)
	if err != nil {
		return "", err
	}
	var d struct {
		ImageKey string `json:"image_key"`
	}
	if err := c.call(ctx, "upload", http.MethodPost, pathImages, nil, ctype, body, &d); err != nil {
		return "", err
	}
	if d.ImageKey == "" {
		return "", &Error{Op: "upload", Err: errors.New("no image_key in the answer")}
	}
	return d.ImageKey, nil
}

// uploadFile uploads a file for a message.
func (c *client) uploadFile(ctx context.Context, name string, data []byte) (string, error) {
	body, ctype, err := multipartBody([][2]string{{"file_type", fileType(name)}, {"file_name", name}}, "file", name, data)
	if err != nil {
		return "", err
	}
	var d struct {
		FileKey string `json:"file_key"`
	}
	if err := c.call(ctx, "upload", http.MethodPost, pathFiles, nil, ctype, body, &d); err != nil {
		return "", err
	}
	if d.FileKey == "" {
		return "", &Error{Op: "upload", Err: errors.New("no file_key in the answer")}
	}
	return d.FileKey, nil
}

// download opens a resource of a message: type image for images (also
// those in rich text), file for files, audio and video. A JSON answer is
// an error; anything else is the file.
func (c *client) download(ctx context.Context, msgID, key, kind string) (io.ReadCloser, error) {
	path := pathMessages + "/" + url.PathEscape(msgID) + "/resources/" + url.PathEscape(key)
	for attempt := 0; ; attempt++ {
		resp, tok, err := c.request(ctx, "download", http.MethodGet, path, url.Values{"type": {kind}}, "", nil)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode == http.StatusOK && !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
			return resp.Body, nil
		}
		_, err = readAnswer("download", resp)
		resp.Body.Close()
		if err == nil {
			err = &Error{Op: "download", Status: resp.StatusCode, Err: errors.New("no file in the answer")}
		}
		if attempt == 0 && tokenCodes[codeOf(err)] {
			c.dropToken(tok)
			continue
		}
		return nil, err
	}
}

// fileType is the upload's file_type: the document types the platform
// previews, stream for everything else (also audio and video, which as
// opus and mp4 would ask for audio and media messages).
func fileType(name string) string {
	ext := strings.ToLower(name)
	if i := strings.LastIndexByte(ext, '.'); i >= 0 {
		ext = ext[i+1:]
	} else {
		ext = ""
	}
	switch ext {
	case "pdf":
		return "pdf"
	case "doc", "docx":
		return "doc"
	case "xls", "xlsx":
		return "xls"
	case "ppt", "pptx":
		return "ppt"
	}
	return "stream"
}

// multipartBody builds a multipart/form-data body: the fields, then the
// file part.
func multipartBody(fields [][2]string, part, name string, data []byte) ([]byte, string, error) {
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	for _, f := range fields {
		if err := w.WriteField(f[0], f[1]); err != nil {
			return nil, "", err
		}
	}
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", `form-data; name="`+part+`"; filename="`+quoteName(name)+`"`)
	h.Set("Content-Type", "application/octet-stream")
	pw, err := w.CreatePart(h)
	if err != nil {
		return nil, "", err
	}
	if _, err := pw.Write(data); err != nil {
		return nil, "", err
	}
	if err := w.Close(); err != nil {
		return nil, "", err
	}
	return b.Bytes(), w.FormDataContentType(), nil
}

// quoteName escapes a file name for a Content-Disposition parameter.
func quoteName(s string) string {
	return strings.NewReplacer("\\", "\\\\", `"`, "\\\"", "\r", "", "\n", "").Replace(s)
}

// resetAfter reads the gateway's rate limit reset header (seconds).
func resetAfter(resp *http.Response) time.Duration {
	if v := resp.Header.Get("x-ogw-ratelimit-reset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n < 3600 {
			return time.Duration(n) * time.Second
		}
	}
	return 0
}

// transport strips a transport error of its URL (it could carry a query)
// and keeps its kind.
func transport(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		if ue.Timeout() {
			return errors.New("timeout")
		}
		return errors.New(ue.Op + ": " + innermost(ue.Err))
	}
	return err
}

func innermost(err error) string {
	for {
		u := errors.Unwrap(err)
		if u == nil {
			return err.Error()
		}
		err = u
	}
}

// marshal encodes v as JSON without escaping <, > and &: the platform reads
// them as they are and bodies stay as small as the card renderer sized
// them.
func marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}
