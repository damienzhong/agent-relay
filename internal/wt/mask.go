package wt

import "regexp"

// Production output is masked before the AI sees it (design「读写管控」:
// prod 输出默认对邮箱、手机号打码): e-mail addresses keep their first
// character and domain (a***@corp.com), mainland mobile numbers their
// first three and last four digits (138****1234).
var (
	emailRE = regexp.MustCompile(`([A-Za-z0-9])[A-Za-z0-9._%+\-]*@([A-Za-z0-9\-]+(?:\.[A-Za-z0-9\-]+)*\.[A-Za-z]{2,})`)
	// A number of 11 digits starting 13–19 (spaces or dashes after the
	// third and seventh allowed, +86 before), not inside a longer number.
	phoneRE = regexp.MustCompile(`(^|[^0-9])((?:\+?86[ \-]?)?)(1[3-9][0-9])[ \-]?([0-9]{4})[ \-]?([0-9]{4})([^0-9]|$)`)
)

// Mask hides the e-mail addresses and mobile numbers in s.
func Mask(s string) string {
	s = emailRE.ReplaceAllString(s, "$1***@$2")
	// Twice: a match takes the character after a number, which may be the
	// one before the next number ("13800001111,13900002222").
	for i := 0; i < 2; i++ {
		s = phoneRE.ReplaceAllStringFunc(s, func(m string) string {
			p := phoneRE.FindStringSubmatch(m)
			return p[1] + p[2] + p[3] + "****" + p[5] + p[6]
		})
	}
	return s
}
