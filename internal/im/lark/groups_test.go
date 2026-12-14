package lark

import (
	"context"
	"errors"
	"testing"
)

// Groups lists the bot's group chats; without the scope it says so.
func TestGroups(t *testing.T) {
	f := newFixture(t)
	if _, err := f.ch.Groups(context.Background(), appA, SecretRef(appA)); !errors.Is(err, ErrNoGroupScope) {
		t.Fatalf("without the scope: %v", err)
	}
	f.srv.Groups = map[string][]map[string]string{appA: {{"chat_id": "oc_group_1", "name": "研发群"}, {"chat_id": "", "name": "坏的"}}}
	gs, err := f.ch.Groups(context.Background(), appA, SecretRef(appA))
	if err != nil || len(gs) != 1 || gs[0] != (Group{ChatID: "oc_group_1", Name: "研发群"}) {
		t.Fatalf("groups %+v %v", gs, err)
	}
}
