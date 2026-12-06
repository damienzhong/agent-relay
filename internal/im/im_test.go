package im

import (
	"sync"
	"testing"
)

var bound = Binding{ID: 7, Channel: "lark", AppID: "cli_synthetic", Tenant: "tenant_synthetic", OwnerID: "ou_owner", ChatID: "oc_owner"}

func ownerMessage() Event {
	return Event{Kind: EventMessage, Channel: "lark", AppID: "cli_synthetic", Tenant: "tenant_synthetic", SenderID: "ou_owner",
		ChatID: "oc_owner", ChatType: ChatDirect, MessageID: "om_1", Text: "synthetic", DedupKey: DedupKey("lark", "cli_synthetic", "om_1")}
}

// TestCheckOnlyOwnersPrivateChat covers R6.3: group chats, other accounts,
// other apps or organizations, unbound sessions and someone else clicking
// an approval button reach nothing.
func TestCheckOnlyOwnersPrivateChat(t *testing.T) {
	button := ownerMessage()
	button.Kind, button.Text, button.MessageID = EventCallback, "", ""
	button.Callback = &Callback{Object: CallbackApproval, ID: "3", Option: OptionApprove}
	menu := Event{Kind: EventMenu, Channel: "lark", AppID: "cli_synthetic", Tenant: "tenant_synthetic", SenderID: "ou_owner",
		MenuKey: "status", DedupKey: "im:lark:cli_synthetic:menu-1"}
	cases := []struct {
		name string
		b    Binding
		ev   func(e *Event)
		base Event
		want string
	}{
		{"owner message", bound, func(*Event) {}, ownerMessage(), ""},
		{"owner button", bound, func(*Event) {}, button, ""},
		{"owner menu", bound, func(*Event) {}, menu, ""},
		{"group chat", bound, func(e *Event) { e.ChatType, e.ChatID = ChatGroup, "oc_group" }, ownerMessage(), DropGroup},
		{"group chat with the owner's chat id", bound, func(e *Event) { e.ChatType = ChatGroup }, ownerMessage(), DropGroup},
		{"other account", bound, func(e *Event) { e.SenderID = "ou_other" }, ownerMessage(), DropSender},
		{"bot echo", bound, func(e *Event) { e.SenderID = "ou_bot" }, ownerMessage(), DropSender},
		{"no sender", bound, func(e *Event) { e.SenderID = "" }, ownerMessage(), DropSender},
		{"other app", bound, func(e *Event) { e.AppID = "cli_other" }, ownerMessage(), DropApp},
		{"other tenant", bound, func(e *Event) { e.Tenant = "tenant_other" }, ownerMessage(), DropTenant},
		{"other platform", bound, func(e *Event) { e.Channel = "dingtalk" }, ownerMessage(), DropChannel},
		{"other private chat", bound, func(e *Event) { e.ChatID = "oc_other" }, ownerMessage(), DropChat},
		{"unbound binding", Binding{}, func(*Event) {}, ownerMessage(), DropUnbound},
		{"binding without chat", Binding{ID: 7, Channel: "lark", AppID: "cli_synthetic", OwnerID: "ou_owner"}, func(*Event) {}, ownerMessage(), DropUnbound},
		{"someone else clicks the approval button", bound, func(e *Event) { e.SenderID = "ou_other" }, button, DropSender},
		{"button from a group card", bound, func(e *Event) { e.ChatType, e.ChatID = ChatGroup, "oc_group" }, button, DropGroup},
		{"button without a chat type in the bound chat", bound, func(e *Event) { e.ChatType = "" }, button, ""},
		{"button without a chat type in another chat", bound, func(e *Event) { e.ChatType, e.ChatID = "", "oc_other" }, button, DropChat},
		{"message without a chat type", bound, func(e *Event) { e.ChatType = "" }, ownerMessage(), DropGroup},
		{"button without value", bound, func(e *Event) { e.Callback = nil }, button, DropMalformed},
		{"menu from someone else", bound, func(e *Event) { e.SenderID = "ou_other" }, menu, DropSender},
		{"menu from another chat", bound, func(e *Event) { e.ChatID = "oc_other" }, menu, DropChat},
		{"menu without key", bound, func(e *Event) { e.MenuKey = "" }, menu, DropMalformed},
		{"no dedup key", bound, func(e *Event) { e.DedupKey = "" }, ownerMessage(), DropNoKey},
		{"unknown kind", bound, func(e *Event) { e.Kind = "reaction" }, ownerMessage(), DropMalformed},
	}
	for _, c := range cases {
		ev := c.base
		c.ev(&ev)
		if got := Check(c.b, ev); got != c.want {
			t.Errorf("%s: Check = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestGateCountsDropsAndSetsBinding(t *testing.T) {
	var g Gate
	ev := ownerMessage()
	if !g.Admit(bound, &ev) || ev.BindingID != bound.ID {
		t.Fatalf("owner message: admitted=%v binding=%d", false, ev.BindingID)
	}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			e := ownerMessage()
			if i%2 == 0 {
				e.SenderID = "ou_other"
			} else {
				e.ChatType = ChatGroup
			}
			if g.Admit(bound, &e) || e.BindingID != 0 {
				t.Errorf("event %d admitted", i)
			}
		}(i)
	}
	wg.Wait()
	got := g.Dropped()
	if got[DropSender] != 10 || got[DropGroup] != 10 || len(got) != 2 {
		t.Errorf("dropped = %v", got)
	}
}
