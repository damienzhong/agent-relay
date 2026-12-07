package dingtalk

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// Platform codes this package acts on (open platform documentation: 全局错
// 误码, 机器人发送互动卡片（普通版）, 更新机器人发送互动卡片（普通版）, 批量发送人
// 与机器人会话中机器人消息, 下载机器人接收消息的文件内容, 上传媒体文件). The new
// API answers a code string with an HTTP error status; the old API
// (oapi.dingtalk.com, the media upload) an errcode number with HTTP 200,
// kept here as its decimal string.
const (
	CodeBadCredentials   = "invalidClientIdOrSecret"                            // the token request's Client ID or Secret is wrong
	CodeTokenInvalid     = "InvalidAuthentication"                              // the access token expired or does not exist
	CodeNoPermission     = "Forbidden.AccessDenied.AccessTokenPermissionDenied" // the app lacks the API's permission
	CodeBadBizID         = "invalid.bizId"                                      // no card with this cardBizId (update)
	CodeDownloadCode     = "invalidParameter.robotCode.downloadCode"            // the download code is wrong or expired
	CodeSendTooFast      = "send.too.fast"
	CodeSystem           = "system.error"
	CodeInvalidStaff     = "invalid_staff"   // batchSend: the owner is in invalidStaffIdList
	CodeFilteredStaff    = "filtered_staff"  // batchSend: the owner is in filteredStaffIdList
	CodeFlowControlled   = "flow_controlled" // batchSend: the owner is in flowControlledStaffIdList
	CodeNoCardBizID      = "no_card_biz_id"  // refused here: a card without its cardBizId
	CodeBadRef           = "bad_ref"         // refused here: not a DingTalk card reference
	CodeEmptyFile        = "empty_file"      // refused here: nothing to upload
	CodeTooLarge         = "too_large"       // refused here: over the upload limit
	CodeUnknownKind      = "unknown_kind"    // refused here: neither image nor file
	CodeOldTokenInvalid  = "40014"           // old API: 不合法的 access_token
	CodeOldTokenExpired  = "42001"           // old API: access_token 超时
	CodeOldSecretOrToken = "40001"           // old API: Secret 错误或 access_token 无效
)

// tokenCodes say the access token must be fetched again; the request is
// sent once more (it was refused, so nothing was done twice).
var tokenCodes = map[string]bool{CodeTokenInvalid: true, "token.notExisted": true, "invalidParameter.token.invalid": true,
	CodeOldTokenInvalid: true, CodeOldTokenExpired: true, CodeOldSecretOrToken: true}

// temporaryCodes are refusals worth retrying: the platform's own failures.
var temporaryCodes = map[string]bool{CodeSystem: true, "create.cardInstance.failed": true, "send.cardMsg.failed": true,
	"cardMessage.sendFailed": true, "-1": true}

// rateLimit returns how long to wait after code, or 0 when it is not a
// rate limit: per-second limits wait a second, per-minute limits a minute.
func rateLimit(code string, status int) time.Duration {
	switch {
	case strings.Contains(code, "QpmLimit"), code == "90002", code == "90005", code == "90006":
		return time.Minute
	case strings.Contains(code, "QpsLimit"), code == CodeSendTooFast, code == "send.byToken.tooFast", code == "too.many.people",
		code == "too.many.group", code == CodeFlowControlled, status == 429:
		return time.Second
	}
	return 0
}

// Error is a failed open platform request: the HTTP status and the API's
// code, or the transport error when no answer came. Local is set when this
// package refused the request before sending it.
//
// It has two of the methods internal/card looks for, Permanent and
// RetryAfter. Error() carries the operation and the codes only, never a
// body, a URL or the platform's message, so it can be logged.
type Error struct {
	Op     string // token, card_send, card_update, send, download, fetch, upload
	Status int    // HTTP status; 0 when no response came
	Code   string // the API's code; "" when the answer had none
	Msg    string // the platform's message, for diagnostics; not in Error()
	Local  bool
	Err    error         // the transport error, without the request URL
	Wait   time.Duration // a rate limit's wait, when known
}

func (e *Error) Error() string {
	switch {
	case e.Err != nil:
		return fmt.Sprintf("dingtalk: %s: %v", e.Op, e.Err)
	case e.Local:
		return fmt.Sprintf("dingtalk: %s: refused here (%s)", e.Op, e.Code)
	default:
		return fmt.Sprintf("dingtalk: %s: code %q (HTTP %d)", e.Op, e.Code, e.Status)
	}
}

func (e *Error) Unwrap() error { return e.Err }

// Permanent reports a refusal a retry of the same request cannot change:
// the platform said no with a client error (bad parameters, a missing
// permission, an unknown card, a receiver it will not take), except the
// token, rate limit and system-failure codes. Server errors, transport
// errors and unknown answers are temporary.
func (e *Error) Permanent() bool {
	switch {
	case e.Err != nil, tokenCodes[e.Code], temporaryCodes[e.Code], rateLimit(e.Code, e.Status) > 0:
		return false
	case e.Local:
		return true
	case e.Code == CodeInvalidStaff, e.Code == CodeFilteredStaff:
		return true
	}
	return e.Status >= 400 && e.Status < 500 && e.Code != ""
}

// RetryAfter is how long to wait after a rate limit; 0 for other errors.
func (e *Error) RetryAfter() time.Duration {
	w := rateLimit(e.Code, e.Status)
	if w > 0 && e.Wait > 0 {
		return e.Wait
	}
	return w
}

// codeOf returns the platform code of err, "" when it has none.
func codeOf(err error) string {
	var de *Error
	if errors.As(err, &de) {
		return de.Code
	}
	return ""
}

// ErrBadCredentials is returned by CheckCredentials when the platform
// refuses the Client ID and Client Secret.
var ErrBadCredentials = errors.New("dingtalk: the Client ID or Client Secret is not accepted")
