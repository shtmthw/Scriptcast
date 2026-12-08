package mp3

import "testing"

// FuzzParse: no input makes the MP3 parser panic or loop, and what it
// accepts joins cleanly.
func FuzzParse(f *testing.F) {
	f.Add([]byte("ID3\x04\x00\x00\x00\x00\x00\x00"))
	f.Add([]byte{0xff, 0xfb, 0x90, 0x64, 0x00})
	f.Add([]byte{0xff, 0xff, 0xff, 0xff})
	f.Fuzz(func(t *testing.T, data []byte) {
		a, err := Parse(data)
		if err != nil {
			return
		}
		if _, err := Join(data, data); err != nil {
			t.Fatalf("Parse accepted it but Join of two copies failed: %v", err)
		}
		_ = a.Duration()
	})
}
