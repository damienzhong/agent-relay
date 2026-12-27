package setup

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// 截屏 (借鉴 Kiro Crew, 13k-states ②): the console's 截屏 asks the window
// process to let the owner drag a box on the screen; the picture comes
// back to the page, which attaches it to the message box like a pasted
// one. It is kept on this Mac only: written in the data directory, read
// back and removed.

const shotAPI = "/api/console/screenshot"

// shotLimit is how long the owner may take to drag the box.
const shotLimit = 3 * time.Minute

// ShotView is a screenshot for the page: the file name and the PNG.
type ShotView struct {
	Name string `json:"name"`
	Data string `json:"data"` // base64
}

// Screenshot lets the owner drag a box on the screen and returns the
// picture; ErrCancelled when he pressed esc.
func (s *Service) Screenshot(ctx context.Context) (ShotView, error) {
	g, ok := s.cfg.GUI.(Screenshotter)
	if !ok {
		return ShotView{}, errNoGUI
	}
	dir := filepath.Join(s.cfg.DataDir, "incoming", "shots")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return ShotView{}, err
	}
	now := s.now()
	name := fmt.Sprintf("截图-%s.png", now.Format("150405"))
	path := filepath.Join(dir, fmt.Sprintf("shot-%d.png", now.UnixNano()))
	defer os.Remove(path)
	c, cancel := context.WithTimeout(ctx, shotLimit)
	defer cancel()
	if err := g.Screenshot(c, path); err != nil {
		return ShotView{}, err
	}
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return ShotView{}, ErrCancelled
	}
	if fi.Size() > 30<<20 {
		return ShotView{}, errors.New("截图超过 30 MB")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return ShotView{}, err
	}
	return ShotView{Name: name, Data: base64.StdEncoding.EncodeToString(b)}, nil
}

func (s *Server) shot(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "不支持这个操作。"})
		return
	}
	// Dragging the box may take longer than the server's write timeout.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(shotLimit + 30*time.Second))
	v, err := s.svc.Screenshot(r.Context())
	switch {
	case errors.Is(err, ErrCancelled):
		writeJSON(w, http.StatusOK, map[string]any{"cancelled": true})
	case errors.Is(err, errNoGUI):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "这台 Mac 上没有 AgentRelay 的窗口进程，截不了屏。可以用系统截图（⌘⇧4）后粘贴进输入框。"})
	case err != nil:
		s.svc.logf("screenshot: %v", err)
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "没截成：" + err.Error() + "。第一次用要在「系统设置 → 隐私与安全性 → 屏幕录制」里允许 AgentRelay。"})
	default:
		writeJSON(w, http.StatusOK, v)
	}
}
