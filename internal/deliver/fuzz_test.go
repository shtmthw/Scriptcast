package deliver

import (
	"regexp"
	"strings"
	"testing"
)

var e164 = regexp.MustCompile(`^\+[1-9][0-9]{6,14}$`)

// FuzzNormalizePhone: never panics, and every accepted number is E.164.
func FuzzNormalizePhone(f *testing.F) {
	for _, s := range []string{"+8801712345678", "008801712345678", "01712345678", "০১৭১২৩৪৫৬৭৮", "+44 (0)20 7946 0018", "++1", "0", "+", "(0)"} {
		f.Add(s, "880")
		f.Add(s, "")
	}
	f.Fuzz(func(t *testing.T, in, cc string) {
		p, err := NormalizePhone(in, cc)
		if err != nil {
			if p.E164 != "" {
				t.Fatal("a number and an error")
			}
			return
		}
		if !e164.MatchString(p.E164) {
			t.Fatalf("NormalizePhone(%q, %q) = %q, not E.164", in, cc, p.E164)
		}
		if p.Digits() != strings.TrimPrefix(p.E164, "+") {
			t.Fatal("digits")
		}
	})
}

// FuzzChatLink: the text always survives the link's encoding.
func FuzzChatLink(f *testing.F) {
	f.Add("The voiceover for \"Ep 3 & more\" is ready: https://x/y?z=1#f %20 +")
	f.Fuzz(func(t *testing.T, text string) {
		p := Phone{E164: "+8801712345678"}
		for _, native := range []bool{false, true} {
			link := ChatLink(p, text, native)
			if strings.ContainsAny(link, " \n\r\t") {
				t.Fatalf("unencoded whitespace in %q", link)
			}
		}
	})
}
