// Package attachments receives the owner's images and files into the
// task's inbox and sends back the files the AI's final reply names (R5.14,
// design「附件」).
//
// Receiving has two steps because a message is downloaded before it is
// routed: Stage downloads into a staging directory incoming/<id>/ (the
// message may open a new task that has no number yet) and returns a
// manifest stored on the round; Receive, just before the round's first run
// starts, moves the files into inbox/<n>/ as <round>-<seq>-<name>, records
// them and returns their paths for the prompt. The inbox is outside the
// workspace, so a received file is never committed, and the AI may only
// read it.
//
// Sending checks every path the reply names (absolute, inside the task's
// workspace or inbox, no symbolic link on the way down, a regular file within
// the platform's limit, not a credential by name or, for text, by
// content), reads the file through an O_NOFOLLOW descriptor that is the
// file it checked, and uploads those bytes.
//
// The platforms' download and upload are im.Files (tasks 16, 17); the
// credential screening of text is injected (internal/redact, task 12).
// Records and audit (file_received, file_sent: kind and size, never the
// name) go through internal/task.
package attachments

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"agentrelay/internal/im"
	"agentrelay/internal/task"
)

// Size limits per platform, in bytes, for both directions. Lark: the open
// platform's limits for message images and files (P28, 待实测); DingTalk:
// 20 MB for both until P32 is measured (待实测).
const (
	LarkImageMax     = 10 << 20
	LarkFileMax      = 30 << 20
	DingTalkImageMax = 20 << 20
	DingTalkFileMax  = 20 << 20
)

// MaxSendPerRound bounds the files one reply can send; the rest are listed
// as not sent.
const MaxSendPerRound = 20

// StagingRetention is how long a staged message's files wait for their
// round to start; older staging directories are removed daily.
const StagingRetention = 7 * 24 * time.Hour

// downloadTimeout bounds one download.
const downloadTimeout = 2 * time.Minute

// Limits are a platform's size limits.
type Limits struct{ Image, File int64 }

// LimitsFor returns the limits of channel ch; an unknown channel gets the
// smaller of each.
func LimitsFor(ch im.ID) Limits {
	switch ch {
	case "lark":
		return Limits{Image: LarkImageMax, File: LarkFileMax}
	case "dingtalk":
		return Limits{Image: DingTalkImageMax, File: DingTalkFileMax}
	}
	return Limits{Image: min(LarkImageMax, DingTalkImageMax), File: min(LarkFileMax, DingTalkFileMax)}
}

func (l Limits) of(kind string) int64 {
	if kind == im.AttachmentImage {
		return l.Image
	}
	return l.File
}

// Reasons a file is not received or not sent (Refusal.Reason, the
// attachment row's reason and the audit's rule ID).
const (
	ReasonTooLarge          = "too_large"          // over the platform's limit
	ReasonNoPermission      = "no_permission"      // Lark: the app lacks im:resource
	ReasonUnavailable       = "unavailable"        // the channel cannot fetch or send this file
	ReasonFailed            = "failed"             // the download or saving failed
	ReasonLost              = "lost"               // the staged file was gone when the round started
	ReasonNotAbsolute       = "not_absolute"       // the reply's path is not absolute
	ReasonOutside           = "outside"            // not inside the task's workspace or inbox
	ReasonSymlink           = "symlink"            // a component of the path is a symbolic link
	ReasonNotRegular        = "not_regular"        // a directory, FIFO, device or socket
	ReasonMissing           = "missing"            // no such file
	ReasonCredentialName    = "credential_name"    // the name looks like a credential file
	ReasonCredentialContent = "credential_content" // the text holds something the screening hides
	ReasonNoScreen          = "no_screen"          // no credential screening configured: text is not sent
	ReasonChanged           = "changed"            // the file changed between the checks and the read
	ReasonUploadFailed      = "upload_failed"      // the platform refused the upload or the message
	ReasonTooMany           = "too_many"           // more than MaxSendPerRound files in one reply
)

var reasonText = map[string]string{
	ReasonTooLarge:          "超过大小上限",
	ReasonNoPermission:      "机器人没有读取消息文件的权限，回到电脑在引导页按提示开通",
	ReasonUnavailable:       "这个渠道现在拿不到或发不了这个文件",
	ReasonFailed:            "下载没有成功",
	ReasonLost:              "开始处理前附件丢失了，可以再发一次",
	ReasonNotAbsolute:       "不是绝对路径",
	ReasonOutside:           "不在这个任务的文件夹或收件目录里",
	ReasonSymlink:           "路径经过符号链接",
	ReasonNotRegular:        "不是普通文件",
	ReasonMissing:           "文件不存在",
	ReasonCredentialName:    "文件名像凭据",
	ReasonCredentialContent: "内容里有像凭据的文字",
	ReasonNoScreen:          "凭据筛查没有接上，文本文件先不发",
	ReasonChanged:           "核对时文件变了",
	ReasonUploadFailed:      "上传没有成功",
	ReasonTooMany:           fmt.Sprintf("一次最多发 %d 个文件", MaxSendPerRound),
}

// ReasonText is the everyday text of a reason, for「没有发送：<文件名>：<原因>」.
func ReasonText(code string) string { return reasonText[code] }

// Refusal is a file that was not received or not sent.
type Refusal struct {
	Name   string // as the platform or the AI's reply named it (base name)
	Kind   string // image or file
	Reason string // a Reason* code
}

// File is a received or sent file.
type File struct {
	Path string // absolute: inbox/<n>/<round>-<seq>-<name> or the path the reply named
	Kind string // image or file
	Name string
}

// Config wires a Service.
type Config struct {
	Store *task.Store
	// AppData is the application data directory (real path): inbox/<n>/
	// and the staging directory incoming/ are under it.
	AppData string
	// Files returns the file API of a channel's adapter (im.Files), nil
	// when the channel cannot receive or send files.
	Files func(ch im.ID) im.Files
	// Screen reports whether text holds anything the outbound credential
	// screening would hide (the rules of the reply body, internal/redact,
	// task 12). Nil: text files are not sent (ReasonNoScreen).
	Screen func(text string) bool
	// Shots is where `agentrelay wt shot` puts screenshots (internal/wt):
	// the AI may send them back like the workspace's files. "" none.
	Shots string
	// Logf gets codes and IDs, never names, paths or content.
	Logf func(format string, args ...any)
}

// Service implements the scheduler's Attachments.
type Service struct {
	cfg Config
}

// New checks cfg.
func New(cfg Config) (*Service, error) {
	if cfg.Store == nil || !filepath.IsAbs(cfg.AppData) {
		return nil, errors.New("attachments: Store and an absolute AppData are required")
	}
	return &Service{cfg: cfg}, nil
}

func (s *Service) logf(format string, args ...any) {
	if s.cfg.Logf != nil {
		s.cfg.Logf(format, args...)
	}
}

func (s *Service) files(ch im.ID) im.Files {
	if s.cfg.Files == nil {
		return nil
	}
	return s.cfg.Files(ch)
}

// maxName bounds the name part of a saved file (the whole name, with the
// <round>-<seq>- prefix, stays well within 255 bytes).
const maxName = 160

// SafeName keeps only safe characters of a file name: letters and digits
// of any script, '.', '-' and '_'; everything else (separators, spaces,
// control, format and quoting characters) becomes '_'. It never returns a
// name that is empty or only dots, and keeps the extension when it cuts a
// long name.
func SafeName(name, kind string) string {
	var b strings.Builder
	for _, r := range name {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '.' || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := b.String()
	if strings.Trim(out, "._") == "" {
		out = kind
		if out != im.AttachmentImage {
			out = im.AttachmentFile
		}
	}
	if len(out) > maxName {
		ext := filepath.Ext(out)
		if len(ext) > 16 {
			ext = ""
		}
		stem := out[:maxName-len(ext)]
		for !utf8.ValidString(stem) {
			stem = stem[:len(stem)-1]
		}
		out = stem + ext
	}
	return out
}

// CredentialName reports whether a file name looks like a credential file
// (design「附件」): .env and .env.*, *.pem, *.key, *.p12, *.pfx, id_*,
// .netrc, credentials and credentials.*, and a few more of the kind.
// Names are compared ignoring case.
func CredentialName(name string) bool {
	n := strings.ToLower(name)
	switch {
	case n == ".env", strings.HasPrefix(n, ".env."), strings.HasPrefix(n, "id_"),
		n == ".netrc", n == "_netrc", n == ".git-credentials", n == ".npmrc", n == ".pypirc", n == ".pgpass",
		n == "credentials", strings.HasPrefix(n, "credentials."):
		return true
	}
	for _, ext := range []string{".pem", ".key", ".p12", ".pfx", ".jks", ".keystore", ".p8"} {
		if strings.HasSuffix(n, ext) {
			return true
		}
	}
	return false
}

func normKind(kind string) string {
	if kind == im.AttachmentImage {
		return im.AttachmentImage
	}
	return im.AttachmentFile
}
