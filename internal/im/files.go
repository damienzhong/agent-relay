package im

import (
	"context"
	"errors"
	"io"
)

// Attachment kinds (Attachment.Kind, FileMessage.Kind).
const (
	AttachmentImage = "image"
	AttachmentFile  = "file"
)

// FileRequest is one attachment of the owner's message to download.
type FileRequest struct {
	ChatID string
	// MessageID is the platform message the attachment came with: Lark
	// downloads a message resource by message_id and file_key.
	MessageID  string
	Attachment Attachment
}

// FileMessage is an image or a file AgentRelay sends in the owner's chat.
// Data is read once from the file AgentRelay checked; the adapter uploads
// it as it is and never opens the path itself.
type FileMessage struct {
	ChatID  string
	ReplyTo string // the platform message it answers (the task card); empty sends a new message
	Kind    string // AttachmentImage or AttachmentFile
	Name    string // the file name shown to the owner
	Data    []byte
}

// Files receives and sends the files of R5.14. Channel adapters implement
// it (Lark: message resources with im:resource and the image and file
// uploads, task 17; DingTalk: the robot's download code and media upload,
// task 16); internal/attachments uses it. Size limits, file names, checks,
// records and audit are internal/attachments's; the adapter only moves
// bytes.
type Files interface {
	// Download opens the content of an attachment of the owner's message.
	// The caller reads at most its size limit and closes it. The error is
	// ErrNoFilePermission when the app may not read message resources
	// (Lark without im:resource) and ErrFileUnavailable when the platform
	// does not give the file (expired, or a kind it cannot download).
	Download(ctx context.Context, req FileRequest) (io.ReadCloser, error)
	// SendFile uploads m.Data and sends it as an image or file message,
	// under m.ReplyTo when it is set.
	SendFile(ctx context.Context, m FileMessage) (MessageRef, error)
}

// Errors of Files.Download.
var (
	ErrNoFilePermission = errors.New("im: the app has no permission to read message files")
	ErrFileUnavailable  = errors.New("im: the platform does not give this file")
)
