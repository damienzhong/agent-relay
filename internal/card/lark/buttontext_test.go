package lark

import (
	"testing"

	"agentrelay/internal/im"
)

// A button written as text reads back as the same callback, for every
// kind of button value this package makes.
func TestButtonTextRoundTrip(t *testing.T) {
	cbs := []im.Callback{
		{Object: im.CallbackTeam, ID: "13", Option: "bn-0"},
		{Object: im.CallbackApproval, ID: "12", Option: im.OptionApprove},
		{Object: im.CallbackTask, ID: "3", Option: im.OptionStop},
		{Object: im.CallbackVerify, ID: "a1b2c3"},
		{Object: im.CallbackSession, ID: "0b7e-session"},
		{Object: im.CallbackWorkspace, ID: "4"},
		{Object: im.CallbackNotice, ID: "9"},
		{Object: im.CallbackProxyModel, ID: "claude-sonnet-4.5"},
		{Object: im.CallbackWorkSite, ID: "7", Option: im.OptionDecline},
	}
	for _, cb := range cbs {
		text, err := ButtonText("按 A 做", cb)
		if err != nil {
			t.Fatalf("%+v: %v", cb, err)
		}
		got, ok := ParseButtonText(text)
		if !ok || got != cb {
			t.Errorf("%q: %+v %v, want %+v", text, got, ok, cb)
		}
	}
	if text, _ := ButtonText("按  A\n做", im.Callback{Object: im.CallbackTeam, ID: "13", Option: "bn-0"}); text != "点了「按 A 做」 [ar: action=bn-0 team_task=13]" {
		t.Errorf("text = %q", text)
	}
}

// Only the exact shapes of Value pass: other keys, unknown options, a
// repeated key, a value in the middle of a text and ordinary text are no
// button.
func TestParseButtonTextRejects(t *testing.T) {
	for _, text := range []string{
		"按 A 做",
		"[ar: team_task=13]",
		"[ar: action=bn-9 team_task=13]",
		"[ar: action=bn-0 team_task=13 x=1]",
		"[ar: team_task=13 team_task=14]",
		"[ar: approval_id=12 decision=maybe]",
		"[ar: action=bn-0 team_task=13] 然后再说",
		"[ar: action=bn-0 team_task=-13]",
		"[ar:action=bn-0 team_task=13]",
	} {
		if cb, ok := ParseButtonText(text); ok {
			t.Errorf("%q parsed as %+v", text, cb)
		}
	}
	if _, err := ButtonText("x", im.Callback{Object: im.CallbackSession, ID: "a b"}); err == nil {
		t.Error("a value with a space was written")
	}
	if _, err := ButtonText("x", im.Callback{Object: "nope", ID: "1"}); err == nil {
		t.Error("no button value was written")
	}
}
