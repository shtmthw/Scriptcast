package eleven

import (
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// FuzzSplit checks the chunker's promises on any text: every chunk fits,
// none is empty or padded with whitespace, and no text is lost or reordered.
func FuzzSplit(f *testing.F) {
	for _, seed := range []string{
		"Hello. World!",
		"पहला वाक्य। दूसरा वाक्य। तीसरा॥",
		"para one\n\npara two\n\n\npara three",
		strings.Repeat("word ", 300),
		strings.Repeat("x", 700),
		"क्षि" + strings.Repeat("्", 50),
		"3.14 and https://example.com/a.b?c=d.",
	} {
		f.Add(seed, 100)
	}
	f.Fuzz(func(t *testing.T, text string, limit int) {
		if !utf8.ValidString(text) {
			return
		}
		if limit < 0 {
			limit = -limit
		}
		limit = limit % (MaxChunkChars + 50)
		chunks := Split(text, limit)
		want := limit
		if want <= 0 || want > MaxChunkChars {
			want = MaxChunkChars
		}
		var joined strings.Builder
		for _, c := range chunks {
			if c == "" {
				t.Fatal("empty chunk")
			}
			if utf8.RuneCountInString(c) > want {
				t.Fatalf("chunk of %d runes, limit %d", utf8.RuneCountInString(c), want)
			}
			if c != strings.TrimSpace(c) {
				t.Fatalf("chunk has outer whitespace: %q", c)
			}
			joined.WriteString(c)
		}
		if noSpace(joined.String()) != noSpace(text) {
			t.Fatalf("text lost or reordered:\n in  %q\n out %q", text, chunks)
		}
	})
}

func noSpace(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}
