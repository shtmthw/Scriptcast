package script

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	tests := []struct {
		name  string
		file  string
		in    string
		want  Script // Warnings is checked through warns, not here
		warns []string
	}{
		{
			name: "header with every key",
			file: "Sample Episode.txt",
			in: "title: Agentic AI Ep 3 - Tool Calling\n" +
				"voice: Rachel\n" +
				"model: eleven_multilingual_v2\n" +
				"language: hi\n" +
				"whatsapp: +8801712345678\n" +
				"email: editor@example.com, owner@example.com\n" +
				"---\n" +
				"Script body starts here...\n",
			want: Script{
				Title: "Agentic AI Ep 3 - Tool Calling", Voice: "Rachel", Model: "eleven_multilingual_v2",
				Language: "hi", WhatsApp: []string{"+8801712345678"},
				Email:     []string{"editor@example.com", "owner@example.com"},
				HasHeader: true, Text: "Script body starts here...", Characters: 26,
			},
		},
		{
			name: "header keys are case-insensitive, blank lines allowed, values trimmed",
			file: "x.txt",
			in: "\n  TITLE :  Ep 4: Memory  \nVoice:Adam\n\n" +
				"EMAIL: a@example.com,, b@example.com ,a@example.com\nLanguage: HI\n---\n\nBody.\n\n",
			want: Script{
				Title: "Ep 4: Memory", Voice: "Adam", Language: "hi",
				Email:     []string{"a@example.com", "b@example.com"},
				HasHeader: true, Text: "Body.", Characters: 5,
			},
		},
		{
			name: "no header: whole file is the script, title from the file name",
			file: "/some/dir/My Topic.txt",
			in:   "Just a script.\nSecond line.\n",
			want: Script{Title: "My Topic", Text: "Just a script.\nSecond line.", Characters: 27},
		},
		{
			name: "no header: upper-case .TXT is dropped from the title",
			file: "Ep 5.TXT",
			in:   "Hello.",
			want: Script{Title: "Ep 5", Text: "Hello.", Characters: 6},
		},
		{
			name: "no header: only .txt is dropped",
			file: "notes.md",
			in:   "Hello.",
			want: Script{Title: "notes.md", Text: "Hello.", Characters: 6},
		},
		{
			name: "--- inside a body with no header",
			file: "Talk.txt",
			in:   "Welcome back.\nToday: three ideas.\n---\nIdea one.\n",
			want: Script{Title: "Talk", Text: "Welcome back.\nToday: three ideas.\n---\nIdea one.", Characters: 47},
		},
		{
			name: "--- inside a body after a header",
			file: "x.txt",
			in:   "title: T\n---\nPart one.\n---\nPart two.\n",
			want: Script{Title: "T", HasHeader: true, Text: "Part one.\n---\nPart two.", Characters: 23},
		},
		{
			name: "known key above --- but also narration: whole file is script, with a warning",
			file: "Deep.txt",
			in:   "voice: deep and slow\nThis is narration.\n---\nMore narration.",
			want: Script{
				Title: "Deep", Text: "voice: deep and slow\nThis is narration.\n---\nMore narration.", Characters: 59,
			},
			warns: []string{"line 2", "whole file"},
		},
		{
			name:  "misspelled key: whole file is script, warning names the line",
			file:  "Typo.txt",
			in:    "titel: X\nvoice: Rachel\n---\nBody",
			want:  Script{Title: "Typo", Text: "titel: X\nvoice: Rachel\n---\nBody", Characters: 31},
			warns: []string{"line 1", `"titel"`},
		},
		{
			name: "--- on the first line is an empty header",
			file: "Empty Header.txt",
			in:   "---\nBody",
			want: Script{Title: "Empty Header", HasHeader: true, Text: "Body", Characters: 4},
		},
		{
			name: "UTF-8 BOM before a header",
			file: "x.txt",
			in:   "\ufefftitle: T\n---\nBody",
			want: Script{Title: "T", HasHeader: true, Text: "Body", Characters: 4},
		},
		{
			name: "UTF-8 BOM with no header",
			file: "Bom.txt",
			in:   "\ufeffHello",
			want: Script{Title: "Bom", Text: "Hello", Characters: 5},
		},
		{
			name: "CRLF header and body",
			file: "x.txt",
			in:   "title: T\r\nvoice: V\r\n---\r\nLine one.\r\nLine two.\r\n",
			want: Script{Title: "T", Voice: "V", HasHeader: true, Text: "Line one.\nLine two.", Characters: 19},
		},
		{
			name: "CRLF with --- inside a body with no header",
			file: "Crlf.txt",
			in:   "Intro line.\r\n---\r\nOutro line.\r\n",
			want: Script{Title: "Crlf", Text: "Intro line.\n---\nOutro line.", Characters: 27},
		},
		{
			name: "BOM and CRLF together",
			file: "x.txt",
			in:   "\ufeffTitle: Both\r\n---\r\nBody\r\n",
			want: Script{Title: "Both", HasHeader: true, Text: "Body", Characters: 4},
		},
		{
			name: "lone CR line endings",
			file: "x.txt",
			in:   "title: T\r---\rBody\rMore",
			want: Script{Title: "T", HasHeader: true, Text: "Body\nMore", Characters: 9},
		},
		{
			name: "trailing whitespace is trimmed, including on the --- line",
			file: "x.txt",
			in:   "title: T  \t\n--- \nOne.   \n\nTwo.\t\n\n\n",
			want: Script{Title: "T", HasHeader: true, Text: "One.\n\nTwo.", Characters: 10},
		},
		{
			name: "Hindi title and body count code points",
			file: "x.txt",
			in:   "title: हिंदी एपिसोड\nlanguage: hi\n---\nनमस्ते दुनिया।\n",
			want: Script{Title: "हिंदी एपिसोड", Language: "hi", HasHeader: true, Text: "नमस्ते दुनिया।", Characters: 14},
		},
		{
			name: "repeated keys: lists add up, other keys keep the last value with a warning",
			file: "x.txt",
			in:   "voice: A\nvoice: B\nemail: a@example.com\nemail: b@example.com\nwhatsapp: +1 555, +2 666\n---\nBody",
			want: Script{
				Title: "x", Voice: "B", Email: []string{"a@example.com", "b@example.com"},
				WhatsApp: []string{"+1 555", "+2 666"}, HasHeader: true, Text: "Body", Characters: 4,
			},
			warns: []string{"line 2", `"voice"`},
		},
		{
			name: "empty optional values are unset",
			file: "x.txt",
			in:   "title: T\nvoice:\nmodel:  \nlanguage:\nwhatsapp: ,\nemail:\n---\nBody",
			want: Script{Title: "T", HasHeader: true, Text: "Body", Characters: 4},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Parse(tc.file, []byte(tc.in))
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			warnings := got.Warnings
			got.Warnings = nil
			if !reflect.DeepEqual(*got, tc.want) {
				t.Errorf("got  %#v\nwant %#v", *got, tc.want)
			}
			if len(tc.warns) == 0 && len(warnings) != 0 {
				t.Errorf("unexpected warnings %q", warnings)
			}
			if len(tc.warns) != 0 {
				if len(warnings) != 1 {
					t.Fatalf("warnings = %q, want exactly one", warnings)
				}
				for _, sub := range tc.warns {
					if !strings.Contains(warnings[0], sub) {
						t.Errorf("warning %q does not mention %q", warnings[0], sub)
					}
				}
			}
		})
	}
}

func TestParseErrors(t *testing.T) {
	tests := []struct {
		name string
		file string
		in   string
		line int    // 0 when the error is about the whole file
		want string // substring of the message
	}{
		{"empty title in header", "x.txt", "voice: A\ntitle:  \n---\nBody", 2, "title"},
		{"empty file", "x.txt", "", 0, "no script text"},
		{"whitespace only", "x.txt", " \n\t\r\n", 0, "no script text"},
		{"header but no body", "x.txt", "title: T\n---\n\n", 0, "no script text"},
		{"no title from the file name", ".txt", "Body", 0, "no title"},
		{"bad language", "x.txt", "language: hindi\n---\nBody", 1, "two-letter"},
		{"language with region", "x.txt", "language: hi-IN\n---\nBody", 1, "two-letter"},
		{"NUL byte", "x.txt", "Body\x00", 0, "NUL"},
		{"UTF-16 LE", "x.txt", "\xff\xfeB\x00o\x00", 0, "UTF-16"},
		{"UTF-16 BE", "x.txt", "\xfe\xff\x00B\x00o", 0, "UTF-16"},
		{"invalid UTF-8", "x.txt", "Body \xff\xfe here", 0, "UTF-8"},
		{"too large", "x.txt", strings.Repeat("a", MaxBytes+1), 0, "1 MB"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s, err := Parse(tc.file, []byte(tc.in))
			if err == nil {
				t.Fatalf("Parse succeeded: %#v", s)
			}
			var pe *Error
			if !errors.As(err, &pe) {
				t.Fatalf("error %T %v is not *script.Error", err, err)
			}
			if pe.Line != tc.line {
				t.Errorf("line = %d, want %d (%v)", pe.Line, tc.line, err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not mention %q", err, tc.want)
			}
			if !strings.HasPrefix(err.Error(), filepath.Base(tc.file)+": ") {
				t.Errorf("error %q does not start with the file name", err)
			}
		})
	}
}

func TestParseFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "Ep 9.txt")
	if err := os.WriteFile(p, []byte("\ufeffvoice: Rachel\r\n---\r\nनमस्ते।\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := ParseFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if s.Title != "Ep 9" || s.Voice != "Rachel" || s.Text != "नमस्ते।" || s.Characters != 7 {
		t.Errorf("got %#v", s)
	}

	big := filepath.Join(dir, "Big.txt")
	if err := os.WriteFile(big, []byte(strings.Repeat("a", MaxBytes+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseFile(big); err == nil || !strings.Contains(err.Error(), "1 MB") {
		t.Errorf("big file: err = %v", err)
	}
	exact := filepath.Join(dir, "Exact.txt")
	if err := os.WriteFile(exact, []byte(strings.Repeat("a", MaxBytes)), 0o600); err != nil {
		t.Fatal(err)
	}
	if s, err := ParseFile(exact); err != nil || s.Characters != MaxBytes {
		t.Errorf("1 MB file: %v", err)
	}

	if _, err := ParseFile(filepath.Join(dir, "missing.txt")); err == nil {
		t.Error("missing file: no error")
	}
}

func TestSplitList(t *testing.T) {
	tests := []struct {
		in   string
		want []string
	}{
		{"", nil},
		{" , ,", nil},
		{"a@example.com", []string{"a@example.com"}},
		{" a , b,,c , a ", []string{"a", "b", "c"}},
		{"+8801712345678, 01712345678", []string{"+8801712345678", "01712345678"}},
	}
	for _, tc := range tests {
		if got := SplitList(tc.in); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("SplitList(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestCharacters(t *testing.T) {
	tests := []struct {
		in   string
		want int
	}{
		{"", 0},
		{"Hello", 5},
		{"नमस्ते", 6}, // न म स ् त े
		{"আমি ভাত খাই।", 12},
		{"👍🏽", 2},      // thumbs up plus a skin-tone modifier
		{"e\u0301", 2}, // e plus a combining acute accent
	}
	for _, tc := range tests {
		if got := Characters(tc.in); got != tc.want {
			t.Errorf("Characters(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

// Found by FuzzParse: a file name that is not UTF-8 cannot be the title.
func TestTitleFromABadFileName(t *testing.T) {
	for _, name := range []string{"\x81.txt", "ep\x01.txt"} {
		if _, err := Parse(name, []byte("text")); err == nil || !strings.Contains(err.Error(), "not plain text") {
			t.Errorf("Parse(%q) err = %v", name, err)
		}
	}
	// A header title makes the file name irrelevant.
	if s, err := Parse("\x81.txt", []byte("title: Fine\n---\ntext")); err != nil || s.Title != "Fine" {
		t.Errorf("header title: %+v %v", s, err)
	}
}

// Found by FuzzParse: invisible characters at the edges are not script text.
func TestInvisibleEdgesAreTrimmed(t *testing.T) {
	if _, err := Parse("a.txt", []byte(" \xef\xbb\xbf ")); err == nil {
		t.Error("a script of only a byte order mark was accepted")
	}
	s, err := Parse("a.txt", []byte("title: \u200bT\u200b\n---\n\xef\xbb\xbfक्\u200dष\u200b"))
	if err != nil || s.Title != "T" || s.Text != "क्\u200dष" {
		t.Errorf("got %+v %v", s, err)
	}
}
