package wt

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base32"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// 二次验证 of an account (Account.TwoFactor): what the automatic login does
// on a page that asks for a one-time code (OTP) after the password.
const (
	TwoFactorNone = ""     // stop there and tell the owner
	TwoFactorAsk  = "ask"  // ask the owner for the code (notification chat, console 等你处理)
	TwoFactorTOTP = "totp" // work it out from the account's OTP secret
)

// otpService is the secret file's service of the accounts' OTP secrets.
const otpService = "agentrelay-wt-otp"

// otpConfig is an OTP secret as kept (JSON in the secret file).
type otpConfig struct {
	Secret    string `json:"secret"` // base32, upper case, no padding
	Algorithm string `json:"algorithm"`
	Digits    int    `json:"digits"`
	Period    int    `json:"period"`
}

var otpB32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// ParseOTP reads what the owner pasted: an otpauth://totp/… address (what
// the QR code holds) or its secret alone.
func ParseOTP(raw string) (otpConfig, error) {
	raw = strings.TrimSpace(raw)
	c := otpConfig{Algorithm: "SHA1", Digits: 6, Period: 30}
	secret := raw
	if strings.HasPrefix(strings.ToLower(raw), "otpauth://") {
		u, err := url.Parse(raw)
		if err != nil {
			return c, ErrInvalid{"otpauth:// 链接写得不对"}
		}
		if strings.ToLower(u.Host) != "totp" {
			return c, ErrInvalid{"只支持按时间变化的验证码（otpauth://totp/…），这个是 " + u.Host}
		}
		q := u.Query()
		secret = q.Get("secret")
		if a := strings.ToUpper(q.Get("algorithm")); a != "" {
			c.Algorithm = a
		}
		if d := q.Get("digits"); d != "" {
			c.Digits, _ = strconv.Atoi(d)
		}
		if p := q.Get("period"); p != "" {
			c.Period, _ = strconv.Atoi(p)
		}
	}
	secret = strings.ToUpper(strings.NewReplacer(" ", "", "-", "", "\t", "", "\n", "").Replace(strings.TrimRight(secret, "=")))
	if secret == "" {
		return c, ErrInvalid{"没找到 OTP 密钥：粘贴二维码里的 otpauth://totp/… 链接，或者其中 secret= 后面那串字母数字"}
	}
	if b, err := otpB32.DecodeString(secret); err != nil || len(b) < 10 {
		return c, ErrInvalid{"OTP 密钥不对：应该是一串大写字母和数字 2–7（base32），至少 16 个字"}
	}
	switch {
	case c.Algorithm != "SHA1" && c.Algorithm != "SHA256" && c.Algorithm != "SHA512":
		return c, ErrInvalid{"不支持的算法 " + c.Algorithm}
	case c.Digits < 6 || c.Digits > 8:
		return c, ErrInvalid{"验证码位数要在 6 到 8 位之间"}
	case c.Period < 15 || c.Period > 300:
		return c, ErrInvalid{"验证码的有效时间不对（period）"}
	}
	c.Secret = secret
	return c, nil
}

// code is the one-time code at t (RFC 6238).
func (c otpConfig) code(t time.Time) string {
	key, _ := otpB32.DecodeString(c.Secret)
	var h func() hash.Hash
	switch c.Algorithm {
	case "SHA256":
		h = sha256.New
	case "SHA512":
		h = sha512.New
	default:
		h = sha1.New
	}
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(t.Unix()/int64(c.Period)))
	m := hmac.New(h, key)
	m.Write(msg[:])
	sum := m.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	v := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	mod := uint32(1)
	for i := 0; i < c.Digits; i++ {
		mod *= 10
	}
	return fmt.Sprintf("%0*d", c.Digits, v%mod)
}

// otpOf is the account's kept OTP secret.
func (s *Service) otpOf(id string) (otpConfig, bool) {
	if s.cfg.Secrets == nil {
		return otpConfig{}, false
	}
	raw, err := s.cfg.Secrets.Get(otpService, id)
	if err != nil || raw == "" {
		return otpConfig{}, false
	}
	var c otpConfig
	if json.Unmarshal([]byte(raw), &c) != nil || c.Secret == "" {
		return otpConfig{}, false
	}
	return c, true
}

// totpNow is the account's code now; one about to change (2 seconds or
// less left) waits for the next.
func (s *Service) totpNow(ctx context.Context, id string) (string, error) {
	c, ok := s.otpOf(id)
	if !ok {
		return "", ErrLoginStuck{Where: "账号的二次验证选了「用密钥自动算」，但还没存 OTP 密钥：在控制台编辑这个账号，粘贴 otpauth:// 链接或密钥"}
	}
	now := time.Now()
	if left := time.Duration(int64(c.Period)-now.Unix()%int64(c.Period)) * time.Second; left <= 2*time.Second {
		select {
		case <-time.After(left + 300*time.Millisecond):
		case <-ctx.Done():
			return "", ctx.Err()
		}
		now = time.Now()
	}
	return c.code(now), nil
}

// askKey marks a context whose login may ask the owner for a code: an
// AI's command or the owner's own click, not a background check.
type askKey struct{}

func withAsk(ctx context.Context) context.Context { return context.WithValue(ctx, askKey{}, true) }

func canAsk(ctx context.Context) bool { v, _ := ctx.Value(askKey{}).(bool); return v }

// CodeWait is how long a login waits for the owner's code.
var CodeWait = 3 * time.Minute

// PendingCode is a login waiting for the owner's one-time code (the
// console's 等你处理 lists it).
type PendingCode struct {
	ID    int64  `json:"id"`
	Site  string `json:"site"`
	Name  string `json:"name"`
	Where string `json:"where"`
	Since int64  `json:"since"` // ms
}

type codeAsk struct {
	PendingCode
	ch chan string
}

// askCode asks the owner for site's code (the notification chat and the
// console) and waits for it, CodeWait at most (and 15 seconds before ctx
// ends).
func (s *Service) askCode(ctx context.Context, site Site, where string) (string, error) {
	wait := CodeWait
	if d, ok := ctx.Deadline(); ok && time.Until(d)-15*time.Second < wait {
		wait = time.Until(d) - 15*time.Second
	}
	if wait < 10*time.Second {
		return "", ErrLoginStuck{Where: "要 OTP 验证码（停在了 " + where + "），但这次剩下的时间不够等你回复"}
	}
	s.mu.Lock()
	if s.codes == nil {
		s.codes = map[int64]*codeAsk{}
	}
	s.lastCode++
	a := &codeAsk{PendingCode: PendingCode{ID: s.lastCode, Site: site.ID, Name: site.Name, Where: where, Since: time.Now().UnixMilli()},
		ch: make(chan string, 1)}
	s.codes[a.ID] = a
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.codes, a.ID)
		s.mu.Unlock()
	}()
	if s.cfg.AskCode != nil {
		go s.cfg.AskCode(context.WithoutCancel(ctx), "工作站点「"+site.Name+"」（"+site.ID+"）自动登录要 OTP 验证码。直接回复验证码（只发数字），或者在电脑上的 AgentRelay 控制台「等你处理」里填；"+
			strconv.Itoa(int(wait.Round(time.Minute).Minutes()))+" 分钟内有效。")
	}
	s.logf("wt: %s waits for the owner's one-time code", site.ID)
	select {
	case c := <-a.ch:
		return c, nil
	case <-time.After(wait):
		return "", ErrLoginStuck{Where: "要 OTP 验证码（停在了 " + where + "），" + waitWords(wait) + "内没收到你的验证码"}
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// waitWords says a wait: 「3 分钟」, 「45 秒」.
func waitWords(d time.Duration) string {
	if d >= time.Minute {
		return strconv.Itoa(int(d.Round(time.Minute).Minutes())) + " 分钟"
	}
	return strconv.Itoa(int(d.Round(time.Second).Seconds())) + " 秒"
}

var codeRE = regexp.MustCompile(`^\s*(?:验证码|code|otp)?[\s:：]*([0-9]{4,8})\s*$`)

// CodeWanted reports whether text is a one-time code a login is waiting
// for (the scheduler takes the owner's message as one then).
func (s *Service) CodeWanted(text string) bool {
	if !codeRE.MatchString(strings.ToLower(text)) {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.codes) > 0
}

// AnswerCode gives the owner's code from the phone to the login that has
// waited longest, and says so.
func (s *Service) AnswerCode(text string) string {
	m := codeRE.FindStringSubmatch(strings.ToLower(text))
	if m == nil {
		return "没认出验证码：只发数字。"
	}
	s.mu.Lock()
	var oldest *codeAsk
	for _, a := range s.codes {
		if oldest == nil || a.ID < oldest.ID {
			oldest = a
		}
	}
	s.mu.Unlock()
	if oldest == nil {
		return "现在没有在等验证码的登录了。"
	}
	return s.give(oldest, m[1])
}

// answerCode is the console's: the code for one waiting login.
func (s *Service) answerCode(id int64, code string) (string, error) {
	m := codeRE.FindStringSubmatch(code)
	if m == nil {
		return "", ErrInvalid{"验证码只填数字（4 到 8 位）"}
	}
	s.mu.Lock()
	a := s.codes[id]
	s.mu.Unlock()
	if a == nil {
		return "", ErrInvalid{"这个登录已经不等验证码了"}
	}
	return s.give(a, m[1]), nil
}

func (s *Service) give(a *codeAsk, code string) string {
	select {
	case a.ch <- code:
		return "收到，正在用这个验证码登录「" + a.Name + "」。登录好了 AI 就接着做；没登上会再告诉你。"
	default:
		return "「" + a.Name + "」已经收到过一个验证码，正在用它登录。"
	}
}

// Codes are the logins waiting for the owner's code, oldest first.
func (s *Service) Codes() []PendingCode {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []PendingCode{}
	for _, a := range s.codes {
		out = append(out, a.PendingCode)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
