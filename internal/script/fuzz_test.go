package script

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// FuzzParse checks that no input makes Parse panic, and that every script
// it accepts is well formed.
func FuzzParse(f *testing.F) {
	for _, seed := range []string{
		"title: T\nvoice: Rachel\n---\nBody",
		"\xef\xbb\xbftitle: T\r\n---\r\nBody\r\n",
		"no header at all\n---\nstill body",
		"title:\n---\nx",
		"whatsapp: +8801712345678, 017\nemail: a@b.c\n---\n।॥",
		"language: hindi\n---\nx",
		"---\n---\n---",
		"\x00",
		"\xff\xfe t\x00i",
		"titl: misspelled\n---\nbody",
		strings.Repeat("a", 5000),
	} {
		f.Add([]byte(seed), "ep.txt")
	}
	f.Fuzz(func(t *testing.T, data []byte, name string) {
		s, err := Parse(name, data)
		if err != nil {
			if s != nil {
				t.Fatal("a script and an error")
			}
			return
		}
		if len(data) > MaxBytes {
			t.Fatal("accepted a script over MaxBytes")
		}
		if strings.TrimSpace(s.Title) == "" || strings.TrimSpace(s.Text) == "" {
			t.Fatalf("empty title or text: %+v", s)
		}
		if !utf8.ValidString(s.Text) || !utf8.ValidString(s.Title) {
			t.Fatal("invalid UTF-8 accepted")
		}
		if strings.ContainsAny(s.Text, "\r\x00") || strings.HasPrefix(s.Text, "\xef\xbb\xbf") {
			t.Fatalf("text not normalised: %q", s.Text)
		}
		if s.Characters != utf8.RuneCountInString(s.Text) {
			t.Fatalf("characters %d, text has %d", s.Characters, utf8.RuneCountInString(s.Text))
		}
		if s.Text != strings.TrimSpace(s.Text) {
			t.Fatal("text not trimmed")
		}
		for _, l := range append(append([]string{}, s.WhatsApp...), s.Email...) {
			if l == "" || strings.Contains(l, ",") {
				t.Fatalf("bad list item %q", l)
			}
		}
	})
}
