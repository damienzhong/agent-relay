package dingtalktest

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
)

// cardSend is POST /v1.0/im/v1.0/robot/interactiveCards/send: the card
// with this cardBizId exists afterwards.
func (s *Server) cardSend(app string, body []byte) (int, any) {
	var in struct {
		CardTemplateID     string `json:"cardTemplateId"`
		CardBizID          string `json:"cardBizId"`
		RobotCode          string `json:"robotCode"`
		CardData           string `json:"cardData"`
		SingleChatReceiver string `json:"singleChatReceiver"`
		PullStrategy       *bool  `json:"pullStrategy"`
	}
	if json.Unmarshal(body, &in) != nil || in.CardBizID == "" || in.CardTemplateID == "" || in.CardData == "" {
		return http.StatusBadRequest, map[string]string{"code": "param.error", "message": "参数无效"}
	}
	if in.RobotCode != app {
		return http.StatusBadRequest, map[string]string{"code": "invalid.robotCode", "message": "无效的机器人标识"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := "pqk-card-" + strconv.Itoa(s.next())
	s.cards = append(s.cards, Card{BizID: in.CardBizID, RobotCode: in.RobotCode, TemplateID: in.CardTemplateID,
		Receiver: in.SingleChatReceiver, CardData: in.CardData, PullStrategy: in.PullStrategy, Body: body, ProcessQueryID: key})
	s.known[in.CardBizID] = true
	return http.StatusOK, map[string]string{"processQueryKey": key}
}

// cardUpdate is PUT /v1.0/im/robots/interactiveCards; an unknown cardBizId
// is invalid.bizId.
func (s *Server) cardUpdate(_ string, body []byte) (int, any) {
	var in struct {
		CardBizID string `json:"cardBizId"`
		CardData  string `json:"cardData"`
	}
	if json.Unmarshal(body, &in) != nil || in.CardBizID == "" {
		return http.StatusBadRequest, map[string]string{"code": "param.error", "message": "参数无效"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.known[in.CardBizID] {
		return http.StatusBadRequest, map[string]string{"code": "invalid.bizId", "message": "互动卡片BIZID无效"}
	}
	key := "pqk-update-" + strconv.Itoa(s.next())
	s.updates = append(s.updates, Card{BizID: in.CardBizID, CardData: in.CardData, Body: body, ProcessQueryID: key})
	return http.StatusOK, map[string]string{"processQueryKey": key}
}

// batchSend is POST /v1.0/robot/oToMessages/batchSend.
func (s *Server) batchSend(app string, body []byte) (int, any) {
	var in struct {
		RobotCode string   `json:"robotCode"`
		UserIDs   []string `json:"userIds"`
		MsgKey    string   `json:"msgKey"`
		MsgParam  string   `json:"msgParam"`
	}
	if json.Unmarshal(body, &in) != nil || len(in.UserIDs) == 0 || in.MsgKey == "" || !json.Valid([]byte(in.MsgParam)) {
		return http.StatusBadRequest, map[string]string{"code": "invalidParameter.param.invalid", "message": "参数不合法"}
	}
	if in.RobotCode != app {
		return http.StatusBadRequest, map[string]string{"code": "invalidParameter.robotCode.invalid", "message": "无效的robotCode"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	m := OTO{RobotCode: in.RobotCode, UserIDs: in.UserIDs, MsgKey: in.MsgKey, MsgParam: in.MsgParam, Body: body,
		Key: "pqk-oto-" + strconv.Itoa(s.next())}
	out := map[string]any{"processQueryKey": m.Key, "invalidStaffIdList": []string{}, "flowControlledStaffIdList": []string{}}
	if s.otoResult != nil {
		for k, v := range s.otoResult(m) {
			out[k] = v
		}
	}
	s.messages = append(s.messages, m)
	return http.StatusOK, out
}

// download is POST /v1.0/robot/messageFiles/download: a known code gives
// a temporary link on /files/.
func (s *Server) download(app string, body []byte) (int, any) {
	var in DownloadRequest
	_ = json.Unmarshal(body, &struct {
		DownloadCode *string `json:"downloadCode"`
		RobotCode    *string `json:"robotCode"`
	}{&in.DownloadCode, &in.RobotCode})
	s.mu.Lock()
	defer s.mu.Unlock()
	s.downloads = append(s.downloads, in)
	if s.noDLPerm {
		return http.StatusForbidden, map[string]string{"code": "Forbidden.AccessDenied.AccessTokenPermissionDenied", "message": "没有调用该接口的权限"}
	}
	if in.RobotCode != app {
		return http.StatusBadRequest, map[string]string{"code": "invalidParameter.robotCode.auth", "message": "此downloadCode和机器人robotCode不匹配"}
	}
	if _, ok := s.files[in.DownloadCode]; !ok {
		return http.StatusBadRequest, map[string]string{"code": "invalidParameter.robotCode.downloadCode", "message": "下载码有误或者已经过期"}
	}
	id := strconv.Itoa(s.next())
	s.files["link-"+id] = s.files[in.DownloadCode]
	return http.StatusOK, map[string]string{"downloadUrl": s.URL + "/files/link-" + id + "?Expires=1&Signature=synthetic"}
}

// fetch is GET /files/<link>: the temporary link.
func (s *Server) fetch(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/files/")
	leaked := r.Header.Get("x-acs-dingtalk-access-token") != "" || r.Header.Get("Authorization") != "" ||
		r.URL.Query().Get("access_token") != ""
	s.mu.Lock()
	s.fetches = append(s.fetches, Fetch{Path: r.URL.Path, Leaked: leaked})
	f, ok := s.files[name]
	s.mu.Unlock()
	switch {
	case !ok || !strings.HasPrefix(name, "link-"):
		http.NotFound(w, r)
	case f.Status != 0 && f.Status != http.StatusOK:
		w.WriteHeader(f.Status)
	default:
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(f.Data)
	}
}

// mediaUpload is the old API's POST /media/upload?access_token=…: form
// field type and file media; the answer has errcode and media_id.
func (s *Server) mediaUpload(w http.ResponseWriter, r *http.Request) {
	tok := r.URL.Query().Get("access_token")
	s.mu.Lock()
	s.requests = append(s.requests, Request{Method: r.Method, Path: r.URL.Path, Token: tok})
	_, ok := s.tokens[tok]
	var f *Failure
	if q := s.fail[r.URL.Path]; ok && len(q) > 0 {
		f, s.fail[r.URL.Path] = &q[0], q[1:]
	}
	s.mu.Unlock()
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"errcode": 40014, "errmsg": "不合法的access_token"})
		return
	}
	if f != nil && !f.Hang {
		code, _ := strconv.Atoi(f.Code)
		writeJSON(w, http.StatusOK, map[string]any{"errcode": code, "errmsg": f.Message})
		return
	}
	if err := r.ParseMultipartForm(64 << 20); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"errcode": 40004, "errmsg": "不合法的媒体文件类型"})
		return
	}
	file, hdr, err := r.FormFile("media")
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"errcode": 40004, "errmsg": "缺少媒体文件"})
		return
	}
	data, _ := io.ReadAll(file)
	file.Close()
	kind := r.FormValue("type")
	s.mu.Lock()
	u := Upload{Type: kind, Name: hdr.Filename, ContentType: hdr.Header.Get("Content-Type"), Data: data,
		MediaID: "@synthetic-media-" + strconv.Itoa(s.next())}
	s.uploads = append(s.uploads, u)
	s.mu.Unlock()
	if f != nil && f.Hang {
		hang(w)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"errcode": 0, "errmsg": "ok", "media_id": u.MediaID, "type": kind, "created_at": 1})
}
