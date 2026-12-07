package lark

import "time"

// Platform limits the adapter keeps itself (internal/card paces too; these
// are the last line): a message may be updated 5 times a second and only
// within 14 days of sending (更新应用发送的消息卡片), and the app may send 5
// messages a second to one user or chat (发送消息).
const (
	updatesPerSecond = 5
	sendsPerSecond   = 5
	updateWindow     = 14 * 24 * time.Hour
	// maxTextBody is the platform's limit for a text message's body.
	maxTextBody = 150 * 1024
	// maxImage and maxFile are the upload limits (上传图片, 上传文件).
	maxImage = 10 << 20
	maxFile  = 30 << 20
)

// window remembers the times of the latest requests of one message or chat
// within a second.
type window struct {
	at []time.Time
}

// take records a request at now when fewer than n happened within per
// before it, and returns 0; otherwise it records nothing and returns how
// long until one may.
func (w *window) take(now time.Time, n int, per time.Duration) time.Duration {
	keep := w.at[:0]
	for _, t := range w.at {
		if now.Sub(t) < per {
			keep = append(keep, t)
		}
	}
	w.at = keep
	if len(w.at) >= n {
		return w.at[len(w.at)-n].Add(per).Sub(now)
	}
	w.at = append(w.at, now)
	return 0
}

// idle reports whether the window has no request within per of now.
func (w *window) idle(now time.Time, per time.Duration) bool {
	return len(w.at) == 0 || now.Sub(w.at[len(w.at)-1]) >= per
}

// takeSlot is take on the window of key in m, which it prunes now and then.
func takeSlot(m map[string]*window, key string, now time.Time, n int, per time.Duration) time.Duration {
	w := m[key]
	if w == nil {
		if len(m) >= 256 {
			for k, x := range m {
				if x.idle(now, per) {
					delete(m, k)
				}
			}
		}
		w = &window{}
		m[key] = w
	}
	return w.take(now, n, per)
}
