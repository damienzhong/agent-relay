package lark

import (
	"errors"
	"fmt"
	"time"
)

// Platform codes this package acts on (open platform documentation: 发送
// 消息, 回复消息, 更新应用发送的消息卡片, 获取消息中的资源文件, 上传图片, 上传
// 文件, 通用错误码).
const (
	CodeInvalidParam   = 230001   // invalid request parameter
	CodeBotOff         = 230006   // the app has no bot ability
	CodeRecalled       = 230011   // the message was recalled
	CodeNoAvailability = 230013   // the bot is not available to this user
	CodeRateLimit      = 230020   // this operation triggers the frequency limit
	CodeTooLong        = 230025   // the body is longer than the platform takes
	CodeNoPermission   = 230027   // lack of necessary permissions
	CodeTooOld         = 230031   // a message can be updated within 14 days only
	CodeBeingSent      = 230049   // the message is being sent
	CodeCardFailed     = 230099   // the card content could not be created
	CodeDeleted        = 230110   // the message was deleted
	CodeScopeMissing   = 99991672 // the app has not been granted the API's scope
	CodeTooFrequent    = 99991400 // generic rate limit
)

// tokenCodes say the tenant access token is missing or invalid: the token
// is fetched again and the request sent once more.
var tokenCodes = map[int]bool{99991661: true, 99991663: true, 99991665: true, 99991671: true, 99991677: true}

// permanentCodes are refusals a retry of the same request cannot change.
var permanentCodes = map[int]bool{
	CodeInvalidParam: true, 230002: true, CodeBotOff: true, CodeRecalled: true, CodeNoAvailability: true, 230015: true,
	230017: true, 230018: true, 230019: true, 230022: true, CodeTooLong: true, CodeNoPermission: true, 230028: true,
	230029: true, 230034: true, 230035: true, 230036: true, 230038: true, 230053: true, 230054: true, 230055: true,
	230075: true, CodeCardFailed: true, CodeDeleted: true, 232009: true, CodeScopeMissing: true, 99991662: true,
	99991673: true, 234001: true,
}

// Error is a failed open platform request: the HTTP status and the API's
// code, or the transport error when no answer came. Local is set when this
// package refused the request before sending it (rate limit, 14 days, body
// size), with the code the platform would have answered.
//
// It has the three methods internal/card looks for: Permanent, TooOld and
// RetryAfter. Error() carries the operation and the codes only, never a
// body or the platform's message, so it can be logged.
type Error struct {
	Op     string // token, send, reply, update, upload, download, endpoint
	Status int    // HTTP status; 0 when no response came
	Code   int    // the API's code; 0 when the answer had none
	Msg    string // the platform's message, for diagnostics; not in Error()
	Local  bool
	Err    error         // the transport error
	Wait   time.Duration // rate limits: how long to wait before the next try
}

func (e *Error) Error() string {
	switch {
	case e.Err != nil:
		return fmt.Sprintf("lark: %s: %v", e.Op, e.Err)
	case e.Local:
		return fmt.Sprintf("lark: %s: refused here with code %d", e.Op, e.Code)
	default:
		return fmt.Sprintf("lark: %s: code %d (HTTP %d)", e.Op, e.Code, e.Status)
	}
}

func (e *Error) Unwrap() error { return e.Err }

// Permanent reports a refusal that a retry cannot change: bad content, a
// recalled or deleted message, a missing permission, a body too large.
func (e *Error) Permanent() bool {
	if e.Err != nil || e.Code == CodeTooOld {
		return false
	}
	return permanentCodes[e.Code]
}

// TooOld reports a message older than 14 days (230031).
func (e *Error) TooOld() bool { return e.Code == CodeTooOld }

// RetryAfter is how long to wait after a rate limit; 0 for other errors.
func (e *Error) RetryAfter() time.Duration {
	if e.Code == CodeRateLimit || e.Code == CodeTooFrequent || e.Status == 429 {
		if e.Wait > 0 {
			return e.Wait
		}
		return time.Second
	}
	return 0
}

// codeOf returns the platform code of err, 0 when it has none.
func codeOf(err error) int {
	var le *Error
	if errors.As(err, &le) {
		return le.Code
	}
	return 0
}

// ErrBadCredentials is returned by CheckCredentials when the platform
// refuses the App ID and App Secret (on the Lark international domain, so
// a Feishu app is refused too).
var ErrBadCredentials = errors.New("lark: the App ID or App Secret is not accepted")
