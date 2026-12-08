package pipeline

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/shtmthw/scriptcast/internal/config"
)

func TestSafeFileName(t *testing.T) {
	cases := map[string]string{
		"Agentic AI Ep 3 - Tool Calling": "Agentic AI Ep 3 - Tool Calling",
		"AC/DC: Live":                    "AC-DC- Live",
		"../../etc/passwd":               "-..-etc-passwd",
		"..":                             "voiceover",
		"a\x00b\tc\nd":                   "a b c d",
		"  spaced   out  ":               "spaced out",
		`back\slash`:                     "back-slash",
		"এজেন্টিক এআই পর্ব ৩": "এজেন্টিক এআই পর্ব ৩",
		"":        "voiceover",
		".hidden": "hidden",
	}
	for in, want := range cases {
		if got := SafeFileName(in); got != want {
			t.Errorf("SafeFileName(%q) = %q, want %q", in, got, want)
		}
	}
	long := SafeFileName(strings.Repeat("পর্ব", 100))
	if len(long) > 200 || !utf8.ValidString(long) {
		t.Errorf("long name: %d bytes, valid %v", len(long), utf8.ValidString(long))
	}
	// The local path never leaves the script's folder.
	for _, title := range []string{"../../x", "/abs/path", "a/../../b"} {
		p := LocalMP3Path("/scripts/ep.txt", title)
		if filepath.Dir(p) != "/scripts" {
			t.Errorf("LocalMP3Path(%q) = %q", title, p)
		}
	}
}

func TestEstimate(t *testing.T) {
	n := 82000
	if got := Estimate(4213, 1, &n); got != "4,213 characters · 1 request · 82,000 credits left" {
		t.Errorf("Estimate = %q", got)
	}
	if got := Estimate(12, 3, nil); got != "12 characters · 3 requests" {
		t.Errorf("Estimate = %q", got)
	}
	for in, want := range map[int]string{0: "0", 999: "999", 1000: "1,000", 1234567: "1,234,567", -4500: "-4,500"} {
		if got := thousands(in); got != want {
			t.Errorf("thousands(%d) = %q", in, got)
		}
	}
}

func TestSampleEpisodeParses(t *testing.T) {
	_, file, _, _ := runtime.Caller(0)
	sample := filepath.Join(filepath.Dir(file), "..", "..", "examples", "Sample Episode.txt")
	cfg := config.Defaults()
	p, err := PreviewFile(sample, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if p.Title != "Agentic AI Ep 3 - Tool Calling" || p.Voice != "Rachel" || p.Model != "eleven_multilingual_v2" || p.Language != "hi" ||
		len(p.WhatsApp) != 1 || len(p.Email) != 1 || len(p.Warnings) != 0 || !p.HasHeader {
		t.Errorf("preview %+v", p)
	}
}

func TestWriteFileAtomic(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.mp3")
	if err := writeFileAtomic(p, []byte("one")); err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(p, []byte("two")); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	entries, _ := os.ReadDir(dir)
	if string(b) != "two" || len(entries) != 1 {
		t.Errorf("content %q, %d entries", b, len(entries))
	}
}
