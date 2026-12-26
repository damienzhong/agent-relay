package lark

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"agentrelay/internal/im"
)

// A button as a line of text (两台电脑平级, v29): the other computer's
// AgentRelay cannot tap a card for the owner, so it sends, as the owner,
// a text naming the button and its callback value:
//
//	点了「按 A 做」 [ar: action=bn-0 team_task=13]
//
// This AgentRelay reads such a text in its private chat as that button's
// callback (ParseButtonText). Only the shapes Value makes are accepted, so
// the text can do nothing a tap on one of this AgentRelay's own buttons
// could not; the gate still checks that the owner sent it in the bound
// chat.

// buttonTextRE is the value at the end of a button text: one to three
// key=value pairs.
var buttonTextRE = regexp.MustCompile(`\[ar:((?: [a-z_]{1,16}=[^\s\[\]]{1,128}){1,3})\]\s*$`)

// ButtonText is the text that taps the button labelled label with the
// callback cb; an error when cb is no button value of this package or a
// value has a space or a bracket.
func ButtonText(label string, cb im.Callback) (string, error) {
	v, err := Value(cb)
	if err != nil {
		return "", err
	}
	keys := make([]string, 0, len(v))
	for k := range v {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	label = strings.Join(strings.Fields(label), " ")
	if label != "" {
		b.WriteString("点了「" + label + "」 ")
	}
	b.WriteString("[ar:")
	for _, k := range keys {
		if strings.ContainsAny(v[k], " \t\r\n[]") {
			return "", fmt.Errorf("lark: button value %q cannot be written as text", v[k])
		}
		b.WriteString(" " + k + "=" + v[k])
	}
	b.WriteString("]")
	return b.String(), nil
}

// ParseButtonText reads a text that ButtonText made back into the
// callback; ok is false for any other text.
func ParseButtonText(text string) (im.Callback, bool) {
	m := buttonTextRE.FindStringSubmatch(strings.TrimSpace(text))
	if m == nil {
		return im.Callback{}, false
	}
	v := map[string]any{}
	for _, kv := range strings.Fields(m[1]) {
		k, x, _ := strings.Cut(kv, "=")
		if _, dup := v[k]; dup {
			return im.Callback{}, false
		}
		v[k] = x
	}
	cb, err := ParseValue(v)
	return cb, err == nil
}
