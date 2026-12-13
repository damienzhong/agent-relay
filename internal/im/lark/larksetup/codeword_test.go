package larksetup

import "testing"

// The page shows the code alone, so a message that is the code is a code;
// the form with the word in front, which older pages showed, still is. Text
// that cannot be a code is not, and goes on to the rest of the flow.
func TestParseWordTakesTheCodeAloneOrWithTheWord(t *testing.T) {
	for _, c := range []struct {
		text, word, want string
		ok               bool
	}{
		{"4M8D-R2", codeWord, "4M8D-R2", true},
		{"  4m8d-r2。 ", codeWord, "4M8D-R2", true},
		{"4M8D R2", codeWord, "4M8DR2", true}, // a typed space is dropped, the dash is the sender's
		{"验证 4M8D-R2", codeWord, "4M8D-R2", true},
		{"验证4m8d-r2", codeWord, "4M8D-R2", true},
		{"7KQ2", verifyWord, "7KQ2", true},
		{"验通 7KQ2", verifyWord, "7KQ2", true},
		{"验通 7KQ2", codeWord, "", false}, // the other word is not this code's
		{"你好", codeWord, "", false},
		{"看看这个项目是做什么的", verifyWord, "", false},
		{"hello world", codeWord, "", false}, // L and O are not in the alphabet
		{"", codeWord, "", false},
		{"验证", codeWord, "", false},
		{"ABCDEFGHJKMNPQRSTUVW", codeWord, "", false}, // longer than a code
	} {
		got, ok := parseWord(c.text, c.word)
		if got != c.want || ok != c.ok {
			t.Errorf("parseWord(%q, %q) = %q, %v; want %q, %v", c.text, c.word, got, ok, c.want, c.ok)
		}
	}
}

// A four-letter first message such as "test" is a first message, not a stray
// verification token; a code of the one-time shape never is.
func TestSetupMessageIsNotAFirstMessage(t *testing.T) {
	p := &Provider{trials: map[int64]*trial{1: {token: "7KQ2"}}}
	for text, want := range map[string]bool{
		"4M8D-R2":     true, // a one-time code, live or expired
		"验证 4M8D-R2":  true,
		"7KQ2":        true, // the token of a running trial
		"验通 7KQ2":     true,
		"test":        false,
		"ping":        false,
		"看看这个项目是做什么的": false,
	} {
		if got := p.setupMessage(text); got != want {
			t.Errorf("setupMessage(%q) = %v, want %v", text, got, want)
		}
	}
}
