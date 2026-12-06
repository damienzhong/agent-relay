package putback

import (
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// locks serialises put-backs and undos per workspace, in this process. A
// holder of a path excludes the same path and every path inside it or
// containing it, so workspaces nested in each other are serialised too.
// Paths are compared ignoring case, as macOS volumes usually do.
type locks struct {
	mu   sync.Mutex
	cond *sync.Cond
	held []string
}

// lock waits until no overlapping path is held, holds path and returns the
// function that releases it.
func (l *locks) lock(path string) (unlock func()) {
	key := strings.ToLower(filepath.Clean(path))
	l.mu.Lock()
	if l.cond == nil {
		l.cond = sync.NewCond(&l.mu)
	}
	for slices.ContainsFunc(l.held, func(h string) bool { return overlaps(h, key) }) {
		l.cond.Wait()
	}
	l.held = append(l.held, key)
	l.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			l.mu.Lock()
			i := slices.Index(l.held, key)
			l.held = slices.Delete(l.held, i, i+1)
			l.cond.Broadcast()
			l.mu.Unlock()
		})
	}
}

func overlaps(a, b string) bool {
	return a == b || strings.HasPrefix(b, a+"/") || strings.HasPrefix(a, b+"/")
}
