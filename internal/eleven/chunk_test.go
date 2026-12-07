package eleven

import (
	"math/rand/v2"
	"reflect"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

func runes(s string) int { return utf8.RuneCountInString(s) }

func TestChunkLimit(t *testing.T) {
	tests := []struct{ model, want int }{
		{0, 5000}, {-1, 5000}, {100000, 5000}, {10000, 5000}, {5000, 5000}, {3000, 3000}, {1, 1},
	}
	for _, tc := range tests {
		if got := ChunkLimit(tc.model); got != tc.want {
			t.Errorf("ChunkLimit(%d) = %d, want %d", tc.model, got, tc.want)
		}
	}
}

func TestSplit(t *testing.T) {
	// Hindi sentences end with the danda, Bengali uses the same mark.
	hi1 := "यह पहला वाक्य है।"
	hi2 := "यह दूसरा वाक्य है।"
	hi3 := "क्या यह तीसरा वाक्य है?"
	bn1 := "আমি ভাত খাই।"
	bn2 := "তুমি কী খাও?"
	p1 := "First paragraph. It has two sentences."
	p2 := "Second paragraph here."
	p3 := "Third one. Also short."

	tests := []struct {
		name  string
		text  string
		limit int
		want  []string
	}{
		{"empty", "", 10, nil},
		{"only whitespace", " \n\n\t ", 10, nil},
		{"fits in one chunk, outer whitespace trimmed", "\n  Hello world.  \n", 12, []string{"Hello world."}},
		{
			"Hindi danda splits",
			hi1 + " " + hi2 + " " + hi3, runes(hi1) + 1 + runes(hi2),
			[]string{hi1 + " " + hi2, hi3},
		},
		{
			"Hindi danda splits, one sentence per chunk",
			hi1 + " " + hi2 + " " + hi3, runes(hi3) + 1,
			[]string{hi1, hi2, hi3},
		},
		{
			"Hindi danda with no space after it",
			hi1 + hi2 + hi3, runes(hi1) + runes(hi2) + runes(hi3) - 1,
			[]string{hi1 + hi2, hi3},
		},
		{
			"Hindi double danda",
			"पहली पंक्ति॥ दूसरी पंक्ति॥", 13,
			[]string{"पहली पंक्ति॥", "दूसरी पंक्ति॥"},
		},
		{
			"Bengali danda and question mark",
			bn1 + " " + bn2, runes(bn2) + 1,
			[]string{bn1, bn2},
		},
		{
			"paragraphs win over a later sentence end",
			p1 + "\n\n" + p2 + "\n\n" + p3, runes(p1) + 2 + runes(p2) + 2 + runes("Third one.") + 1,
			[]string{p1 + "\n\n" + p2, p3},
		},
		{
			"paragraphs packed greedily",
			"Aaaa.\n\nBbbb.\n\nCccc.\n\nDddd.", 12,
			[]string{"Aaaa.\n\nBbbb.", "Cccc.\n\nDddd."},
		},
		{
			"blank line with spaces is still a paragraph break",
			"One two.\n  \t\nThree four. Five six.", 21,
			[]string{"One two.", "Three four. Five six."},
		},
		{
			"long paragraph splits at sentence ends",
			"One is here. Two is here! Three is here? Four.", 26,
			[]string{"One is here. Two is here!", "Three is here? Four."},
		},
		{
			"a line break counts as a sentence end",
			"Part one heading\nThe body goes on and on", 30,
			[]string{"Part one heading", "The body goes on and on"},
		},
		{
			"closing quotes stay with their sentence",
			`He said "Stop." Then he left the room.`, 22,
			[]string{`He said "Stop."`, "Then he left the room."},
		},
		{
			"a full stop inside a number is not a sentence end",
			"Pi is 3.14 and e is 2.71 roughly so.", 20,
			[]string{"Pi is 3.14 and e is", "2.71 roughly so."},
		},
		{
			"falls back to words",
			"one two three four five six", 10,
			[]string{"one two", "three four", "five six"},
		},
		{
			"hard cut when a word is longer than the limit",
			strings.Repeat("a", 25), 10,
			[]string{strings.Repeat("a", 10), strings.Repeat("a", 10), strings.Repeat("a", 5)},
		},
		{
			"limit at or below zero means the 5,000 cap",
			"Short text.", 0,
			[]string{"Short text."},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := Split(tc.text, tc.limit)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("Split(limit %d)\n got  %q\n want %q", tc.limit, got, tc.want)
			}
			checkChunks(t, tc.text, ChunkLimit(tc.limit), got)
		})
	}
}

func TestSplitHardCutKeepsCombiningMarks(t *testing.T) {
	// No spaces at all, so every cut is a hard cut. A cut must never leave a
	// vowel sign or virama at the start of a chunk.
	text := strings.Repeat("नमस्ते", 30)
	for limit := 2; limit <= 12; limit++ {
		chunks := Split(text, limit)
		checkChunks(t, text, limit, chunks)
		for i, c := range chunks {
			if r, _ := utf8.DecodeRuneInString(c); unicode.Is(unicode.M, r) {
				t.Fatalf("limit %d: chunk %d starts with combining mark %U: %q", limit, i, r, c)
			}
		}
	}
}

func TestSplitLongHindiScriptUsesTheCap(t *testing.T) {
	sentences := []string{
		"आज हम टूल कॉलिंग के बारे में बात करेंगे।",
		"एक एजेंट पहले यह तय करता है कि किस टूल की ज़रूरत है।",
		"फिर वह टूल को सही इनपुट के साथ बुलाता है।",
		"क्या यह हर बार काम करता है?",
		"नहीं, इसलिए नतीजे की जाँच ज़रूरी है!",
	}
	var b strings.Builder
	for p := 0; b.Len() < 40000; p++ {
		para := make([]string, 6)
		for s := range para {
			para[s] = sentences[(p+s)%len(sentences)]
		}
		b.WriteString(strings.Join(para, " ") + "\n\n")
	}
	text := b.String()
	limit := ChunkLimit(10000) // eleven_multilingual_v2
	chunks := Split(text, limit)
	checkChunks(t, text, limit, chunks)
	if min := (runes(strings.TrimSpace(text)) + limit - 1) / limit; len(chunks) < min || len(chunks) > min+1 {
		t.Errorf("%d chunks for %d characters, want about %d", len(chunks), runes(text), min)
	}
	for i, c := range chunks[:len(chunks)-1] {
		if !strings.HasSuffix(c, "।") && !strings.HasSuffix(c, "?") && !strings.HasSuffix(c, "!") {
			t.Errorf("chunk %d does not end at a sentence end: ...%q", i, lastRunes(c, 20))
		}
		if !strings.Contains(text, c+"\n\n") {
			t.Errorf("chunk %d does not end at a paragraph break: ...%q", i, lastRunes(c, 20))
		}
	}
}

// TestSplitInvariants runs generated text through many limits and checks
// that no text is lost or reordered and every chunk fits.
func TestSplitInvariants(t *testing.T) {
	words := []string{
		"the", "voice", "agent", "tool", "3.14", "e.g.", `"quoted."`, "(aside)", "https://example.com/a?b=c",
		"नमस्ते", "दुनिया।", "क्या?", "हाँ!", "আমি", "খাই।", "end.", "wow!", "why?", "पंक्ति॥",
		"supercalifragilisticexpialidocious", "👍🏽",
	}
	seps := []string{" ", " ", " ", " ", "\n", "\n\n", "  ", "\n \n"}
	rng := rand.New(rand.NewPCG(1, 2))
	for range 40 {
		var b strings.Builder
		n := rng.IntN(400)
		for range n {
			b.WriteString(words[rng.IntN(len(words))])
			b.WriteString(seps[rng.IntN(len(seps))])
		}
		text := b.String()
		for _, limit := range []int{1, 2, 3, 7, 16, 50, 333, 5000} {
			checkChunks(t, text, limit, Split(text, limit))
		}
	}
}

// checkChunks verifies the properties every split must have.
func checkChunks(t *testing.T, text string, limit int, chunks []string) {
	t.Helper()
	for i, c := range chunks {
		if c == "" {
			t.Fatalf("limit %d: chunk %d is empty", limit, i)
		}
		if n := runes(c); n > limit {
			t.Fatalf("limit %d: chunk %d has %d characters: %q", limit, i, n, c)
		}
		if c != strings.TrimSpace(c) {
			t.Fatalf("limit %d: chunk %d has outer whitespace: %q", limit, i, c)
		}
		if !utf8.ValidString(c) {
			t.Fatalf("limit %d: chunk %d is not valid UTF-8", limit, i)
		}
	}
	if got, want := dropSpace(strings.Join(chunks, "")), dropSpace(text); got != want {
		t.Fatalf("limit %d: chunks do not add up to the text\n got  %q\n want %q", limit, got, want)
	}
}

func dropSpace(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}

func lastRunes(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		r = r[len(r)-n:]
	}
	return string(r)
}
