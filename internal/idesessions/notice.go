package idesessions

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"agentrelay/internal/im"
	"agentrelay/internal/machine"
	"agentrelay/internal/scheduler"
	"agentrelay/internal/task"
)

// pushTimeout bounds the work on one hook event.
const pushTimeout = time.Minute

// IDENotify is app.Components.IDENotify: the input `agentrelay ide-notify`
// read from the IDE's Stop hook, handed over by control.sock. It returns
// at once and pushes in the background, so the hook (and the IDE) never
// waits for IM.
func (s *Service) IDENotify(_ context.Context, event []byte, _ bool) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errors.New("idesessions: stopping")
	}
	s.wg.Add(1)
	s.mu.Unlock()
	ev := append([]byte(nil), event...)
	go func() {
		defer s.wg.Done()
		s.pushes <- struct{}{}
		defer func() { <-s.pushes }()
		ctx, cancel := context.WithTimeout(context.Background(), pushTimeout)
		defer cancel()
		if err := s.Push(ctx, ev); err != nil {
			s.logf("idesessions: push: %v", err)
		}
	}()
	return nil
}

// Push sends the IDE push for one hook event (R9.3) to the notification
// chat: 「IDE 里的「<标题>」做完了：<结论>」, the conclusion being the session's
// last assistant reply. A session and reply content are pushed once
// (ide_notice.dedup_key: the session ID and the reply's SHA-256), however
// many workspace roots fired the hook. Only sessions of added workspaces
// are pushed, and only while the push is on.
func (s *Service) Push(ctx context.Context, event []byte) error {
	set := s.cfg.Settings()
	if !set.IDEPush || set.NotifyBinding == 0 {
		return nil
	}
	ks, err := s.noticeSession(event)
	if errors.Is(err, ErrNoSession) {
		s.logf("idesessions: push: no session for the hook event")
		return nil
	}
	if err != nil {
		return err
	}
	w, ok, err := s.liveWorkspace(ctx, task.Kiro, ks.WorkspacePaths) // the hook files are in Kiro workspaces
	if err != nil {
		return err
	}
	if !ok {
		s.logf("idesessions: push: the session is not in an added workspace")
		return nil
	}
	reply, err := ks.LastReply()
	if err != nil || reply == "" {
		return err
	}
	c, err := s.store.Chat(ctx, set.NotifyBinding)
	if errors.Is(err, task.ErrNotFound) || err == nil && c.ChatID == "" {
		s.logf("idesessions: push: notification chat %d is not bound", set.NotifyBinding)
		return nil
	}
	if err != nil {
		return err
	}
	pct, known := ks.ContextPct()
	quota := ""
	if s.cfg.Quota != nil {
		quota = s.cfg.Quota()
	}
	id, first, err := s.store.NoteIDEReply(ctx, task.IDEReply{SessionID: ks.ID, Reply: reply, WorkspaceID: w.ID})
	if err != nil || !first {
		return err
	}
	// Where it goes (kiro-bridge's lark-notify.target): the private chat,
	// a Lark group the bot is in, or both. A group set but not usable
	// falls back to the private chat, so the push is never lost.
	toGroup := (set.PushTo == PushGroup || set.PushTo == PushBoth) && set.PushGroupChat != "" && c.Channel == "lark"
	toDM := !toGroup || set.PushTo == PushBoth
	notice := scheduler.IDENotice{SessionID: ks.ID, Workspace: w.Name, Title: displayTitle(ks.Title, ks.ID), Conclusion: reply,
		Model: ks.Model, Host: machine.ComputerName(), ContextPct: pct, ContextKnown: known, Quota: quota, At: s.now()}
	var dmCard int64
	for _, group := range []bool{false, true} {
		if group && !toGroup || !group && !toDM {
			continue
		}
		chatID := c.ChatID
		if group {
			chatID = set.PushGroupChat
		}
		card, err := s.store.RegisterCard(ctx, task.CardInput{Kind: task.CardIDENotice, IDESession: ks.ID,
			Channel: c.Channel, ChatID: chatID})
		if err != nil {
			return err
		}
		if !group || dmCard == 0 { // the notice's card is the private chat's when there is one: replies come from there
			if _, err := s.db.ExecContext(ctx, `UPDATE ide_notice SET card_id=?, sent_at=? WHERE id=?`, card, s.now().UnixMilli(), id); err != nil {
				return err
			}
		}
		if !group {
			dmCard = card
		}
		n := notice
		n.Chat = scheduler.Chat{BindingID: set.NotifyBinding, Channel: im.ID(c.Channel), ChatID: chatID}
		n.CardID, n.Group = card, group
		s.cfg.Notifier.Notify(ctx, n)
	}
	return nil
}

// noticeSession finds the session of a hook event: its sess_ ID (the
// event's session_id, else the first one anywhere in the raw input, as the
// old bridge does), else the most recently updated session whose
// workspacePaths contain the event's cwd or a folder above it.
func (s *Service) noticeSession(event []byte) (KiroSession, error) {
	var ev struct {
		SessionID string `json:"session_id"`
		Cwd       string `json:"cwd"`
	}
	_ = json.Unmarshal(event, &ev) // a truncated or other input still gets the search below
	id := ideSessionID.FindString(ev.SessionID)
	if id == "" || id != ev.SessionID {
		id = ideSessionID.FindString(string(event))
	}
	if id != "" {
		if ks, err := s.owner.Find(id); err == nil || !errors.Is(err, ErrNoSession) {
			return ks, err
		}
	}
	if ev.Cwd == "" || !filepath.IsAbs(ev.Cwd) {
		return KiroSession{}, ErrNoSession
	}
	cwd := filepath.Clean(ev.Cwd)
	all, err := s.owner.All()
	if err != nil {
		return KiroSession{}, err
	}
	for _, ks := range all { // newest first
		for _, p := range ks.WorkspacePaths {
			if cwd == p || strings.HasPrefix(cwd, strings.TrimSuffix(p, "/")+"/") {
				return ks, nil
			}
		}
	}
	return KiroSession{}, ErrNoSession
}
