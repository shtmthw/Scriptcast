package events

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

// FuzzEmitOneLine: whatever text an event carries (titles and file names
// come from users' files), it is written as exactly one line that no line
// splitter can break (bugs.txt item 2), and it decodes back unchanged.
func FuzzEmitOneLine(f *testing.F) {
	for _, s := range []string{"", "Ep 5", "Ep\u00855", "a b c", "\r\n\v\f\x1c\x1d\x1e", "\xc2", "\xc2\x85\x85", "दस मिनट", "\x00\x7f\u0080\u009f"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		var out bytes.Buffer
		e := New(&out, &bytes.Buffer{}, true)
		e.Emit(Event{Type: TypeLog, Message: s})
		raw := out.String()
		if !strings.HasSuffix(raw, "\n") || strings.Count(raw, "\n") != 1 {
			t.Fatalf("not one line: %q", raw)
		}
		for _, r := range strings.TrimSuffix(raw, "\n") {
			switch r {
			case '\r', '\v', '\f', 0x1c, 0x1d, 0x1e, 0x85, 0x2028, 0x2029:
				t.Fatalf("raw line break %U in %q", r, raw)
			}
		}
		var ev Event
		if err := json.Unmarshal(out.Bytes(), &ev); err != nil {
			t.Fatalf("%q: %v", raw, err)
		}
		if utf8.ValidString(s) && ev.Message != s {
			t.Fatalf("message %q came back as %q", s, ev.Message)
		}
	})
}
