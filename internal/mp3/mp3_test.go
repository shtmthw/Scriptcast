package mp3

import (
	"bytes"
	"errors"
	"math"
	"math/rand/v2"
	"strings"
	"testing"
	"time"
)

// fh describes a synthetic MPEG audio Layer III frame. length comes from the
// spec's tables, independently of the code under test.
type fh struct {
	version  byte // 3 MPEG-1, 2 MPEG-2, 0 MPEG-2.5
	br, sr   byte // bitrate and sample-rate indexes
	mono     bool
	crc      bool
	pad      bool
	length   int
	rate     int
	channels int
	samples  int
}

var (
	v1Mono    = fh{version: 3, br: 9, sr: 0, mono: true, length: 417, rate: 44100, channels: 1, samples: 1152} // 128 kbps
	v1MonoPad = fh{version: 3, br: 9, sr: 0, mono: true, pad: true, length: 418, rate: 44100, channels: 1, samples: 1152}
	v1MonoCRC = fh{version: 3, br: 9, sr: 0, mono: true, crc: true, length: 417, rate: 44100, channels: 1, samples: 1152}
	v1Stereo  = fh{version: 3, br: 9, sr: 0, length: 417, rate: 44100, channels: 2, samples: 1152}
	v1Max     = fh{version: 3, br: 14, sr: 1, length: 960, rate: 48000, channels: 2, samples: 1152}           // 320 kbps
	v1Low     = fh{version: 3, br: 1, sr: 2, length: 144, rate: 32000, channels: 2, samples: 1152}            // 32 kbps
	v2Mono    = fh{version: 2, br: 4, sr: 0, mono: true, length: 104, rate: 22050, channels: 1, samples: 576} // 32 kbps
	v25Mono   = fh{version: 0, br: 1, sr: 2, mono: true, length: 72, rate: 8000, channels: 1, samples: 576}   // 8 kbps
)

func (h fh) frame(fill byte) []byte {
	b := make([]byte, h.length)
	b[0] = 0xFF
	b[1] = 0xE0 | h.version<<3 | 1<<1 // layer bits 01 = Layer III
	if !h.crc {
		b[1] |= 1
	}
	b[2] = h.br<<4 | h.sr<<2
	if h.pad {
		b[2] |= 2
	}
	if h.mono {
		b[3] = 0xC0
	}
	for i := 4; i < len(b); i++ {
		b[i] = fill
	}
	return b
}

// header returns a frame carrying a Xing or Info tag after the side info.
func (h fh) header(tag string) []byte {
	b := h.frame(0)
	off := 4 + 32
	switch {
	case h.version == 3 && h.mono:
		off = 4 + 17
	case h.version != 3 && h.mono:
		off = 4 + 9
	case h.version != 3:
		off = 4 + 17
	}
	if h.crc {
		off += 2
	}
	copy(b[off:], tag+"\x00\x00\x00\x0f\x00\x00\x00\x33")
	return b
}

func (h fh) vbri() []byte {
	b := h.frame(0)
	copy(b[36:], "VBRI\x00\x01")
	return b
}

// id3v2 returns an ID3v2.4 tag. Its payload holds a valid-looking frame
// header, which must be skipped by size, not parsed as audio.
func id3v2(payload int, footer bool) []byte {
	b := []byte{'I', 'D', '3', 4, 0, 0, 0, 0, 0, 0}
	if footer {
		b[5] = 0x10
	}
	size := []byte{byte(payload >> 21 & 0x7F), byte(payload >> 14 & 0x7F), byte(payload >> 7 & 0x7F), byte(payload & 0x7F)}
	copy(b[6:], size)
	body := make([]byte, payload)
	copy(body, "TIT2\x00\x00\x00\x08\x00\x00\x03Ep 3\xFF\xFB\x90\xC0")
	b = append(b, body...)
	if footer {
		b = append(b, '3', 'D', 'I', 4, 0, 0x10)
		b = append(b, size...)
	}
	return b
}

// id3v2WithFrames returns an ID3v2 tag whose payload (say, an attached
// picture) happens to contain whole, chained MP3 frames. They are tag data.
func id3v2WithFrames(frames ...[]byte) []byte {
	payload := cat(frames...)
	tag := id3v2(len(payload)+20, false)
	copy(tag[20:], payload)
	return tag
}

func id3v1() []byte {
	b := make([]byte, 128)
	copy(b, "TAGChunk title")
	b[127] = 0xFF
	return b
}

func ape() []byte {
	b := make([]byte, 32)
	copy(b, "APETAGEX\xd0\x07")
	return b
}

func cat(parts ...[]byte) []byte { return bytes.Join(parts, nil) }

func TestParse(t *testing.T) {
	a, b, c := v1Mono.frame(0x11), v1MonoPad.frame(0x22), v1Mono.frame(0x33)
	audio := cat(a, b, c)
	ac, bc, cc := v1MonoCRC.frame(0x11), v1MonoCRC.frame(0x22), v1MonoCRC.frame(0x33)
	audioCRC := cat(ac, bc, cc)
	laterXing := v1Mono.header("Xing")
	v2 := cat(v2Mono.frame(1), v2Mono.frame(2), v2Mono.frame(3))
	v25 := cat(v25Mono.frame(1), v25Mono.frame(2))
	hi := cat(v1Max.frame(1), v1Max.frame(2))
	lo := cat(v1Low.frame(1), v1Low.frame(2))

	tests := []struct {
		name   string
		in     []byte
		want   []byte
		frames int
		h      fh
	}{
		{"bare frames", audio, audio, 3, v1Mono},
		{"ID3v2, Info header, ID3v1", cat(id3v2(300, false), v1Mono.header("Info"), a, b, c, id3v1()), audio, 3, v1Mono},
		{"ID3v2.4 with footer, Xing after a CRC, APE tag", cat(id3v2(20, true), v1MonoCRC.header("Xing"), ac, bc, cc, ape()), audioCRC, 3, v1MonoCRC},
		{"ID3v2 tag holding frame-like bytes", cat(id3v2WithFrames(v1Mono.frame(0x77), v1Mono.frame(0x78)), a, b, c), audio, 3, v1Mono},
		{"two ID3v2 tags", cat(id3v2(10, false), id3v2(400, false), v1Mono.header("Info"), a, b, c), audio, 3, v1Mono},
		{"VBRI header", cat(v1Mono.vbri(), a, b, c), audio, 3, v1Mono},
		{"zero padding after the ID3v2 tag", cat(id3v2(30, false), make([]byte, 50), v1Mono.header("Info"), a, b, c), audio, 3, v1Mono},
		// 0xFF 0xFB 0x50 0xC4 reads as a 208-byte 64 kbps frame of the same
		// format, but no frame follows it, so it must not be taken as audio.
		{"stray sync before the first frame", cat(id3v2(10, false), []byte{0xFF, 0xFB, 0x50, 0xC4, 1, 2, 3}, a, b, c), audio, 3, v1Mono},
		// The first frame is only trusted when another frame follows it, so
		// the junk sits after the second.
		{"junk between frames", cat(a, b, []byte("junk\xFF\xFB\x00junk"), c), audio, 3, v1Mono},
		{"truncated last frame is dropped", cat(a, b, c, v1Mono.frame(0x44)[:100]), audio, 3, v1Mono},
		{"Xing text in a later frame is audio", cat(a, laterXing), cat(a, laterXing), 2, v1Mono},
		{"stereo Info header", cat(v1Stereo.header("Info"), v1Stereo.frame(9)), v1Stereo.frame(9), 1, v1Stereo},
		{"MPEG-2 mono with Info header", cat(id3v2(5, false), v2Mono.header("Info"), v2), v2, 3, v2Mono},
		{"MPEG-2.5", cat(v25, id3v1()), v25, 2, v25Mono},
		{"MPEG-1 320 kbps 48 kHz", hi, hi, 2, v1Max},
		{"MPEG-1 32 kbps 32 kHz", lo, lo, 2, v1Low},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Parse(tc.in)
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if !bytes.Equal(got.Data, tc.want) {
				t.Errorf("Data: got %d bytes, want %d", len(got.Data), len(tc.want))
			}
			if got.Frames != tc.frames || got.SampleRate != tc.h.rate || got.Channels != tc.h.channels || got.SamplesPerFrame != tc.h.samples {
				t.Errorf("got %d frames, %d Hz, %d channels, %d samples; want %d, %d, %d, %d",
					got.Frames, got.SampleRate, got.Channels, got.SamplesPerFrame,
					tc.frames, tc.h.rate, tc.h.channels, tc.h.samples)
			}
			wantDur := time.Duration(float64(tc.frames*tc.h.samples) / float64(tc.h.rate) * float64(time.Second))
			if d := got.Duration() - wantDur; d < -time.Microsecond || d > time.Microsecond {
				t.Errorf("Duration = %v, want %v", got.Duration(), wantDur)
			}
		})
	}
}

func TestParseRejects(t *testing.T) {
	layer2 := v1Mono.frame(0)
	layer2[1] = 0xFD // layer bits 10 = Layer II
	free := v1Mono.frame(0)
	free[2] &^= 0xF0 // "free" bitrate
	random := make([]byte, 4096)
	rng := rand.New(rand.NewPCG(3, 4))
	for i := range random {
		random[i] = byte(rng.Uint32())
	}
	tests := []struct {
		name string
		in   []byte
	}{
		{"empty", nil},
		{"ID3v2 tag only", id3v2(100, false)},
		{"Info header only", cat(id3v2(10, false), v1Mono.header("Info"))},
		{"text", []byte(`{"detail":{"status":"quota_exceeded"}}`)},
		{"random bytes", random},
		{"Layer II", cat(layer2, layer2, layer2)},
		{"free bitrate", cat(free, free)},
		{"truncated only frame", v1Mono.frame(1)[:200]},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			a, err := Parse(tc.in)
			if !errors.Is(err, ErrNoAudio) {
				t.Errorf("Parse = %+v, %v; want ErrNoAudio", a, err)
			}
		})
	}
}

func TestJoin(t *testing.T) {
	a, b, c := v1Mono.frame(0x11), v1MonoPad.frame(0x22), v1Mono.frame(0x33)
	parts := [][]byte{
		cat(id3v2(50, false), v1Mono.header("Info"), a, b),
		cat(id3v2(50, false), v1Mono.header("Info"), c, id3v1()),
		cat(v1Mono.vbri(), a),
	}
	got, err := Join(parts...)
	if err != nil {
		t.Fatal(err)
	}
	want := cat(a, b, c, a)
	if !bytes.Equal(got.Data, want) {
		t.Errorf("joined %d bytes, want %d", len(got.Data), len(want))
	}
	if got.Frames != 4 || got.SampleRate != 44100 || got.Channels != 1 || got.SamplesPerFrame != 1152 {
		t.Errorf("got %+v", *got)
	}
	again, err := Parse(got.Data)
	if err != nil || !bytes.Equal(again.Data, got.Data) || again.Frames != 4 {
		t.Errorf("joined output does not parse back unchanged: %v", err)
	}
	for _, marker := range []string{"ID3", "Info", "Xing", "VBRI", "TAG"} {
		if bytes.Contains(got.Data, []byte(marker)) {
			t.Errorf("joined output still contains %q", marker)
		}
	}

	one, err := Join(cat(v1Mono.header("Info"), a))
	if err != nil || !bytes.Equal(one.Data, a) {
		t.Errorf("single part: %v", err)
	}
}

func TestJoinErrors(t *testing.T) {
	good := cat(v1Mono.header("Info"), v1Mono.frame(1))
	tests := []struct {
		name  string
		parts [][]byte
		want  []string
	}{
		{"no parts", nil, []string{"no audio"}},
		{"empty part", [][]byte{good, nil}, []string{"chunk 2", "no MP3 audio"}},
		{"different sample rate", [][]byte{good, good, v2Mono.frame(1)}, []string{"chunk 3", "22050 Hz", "44100 Hz"}},
		{"mono and stereo", [][]byte{v1Stereo.frame(1), good}, []string{"chunk 2", "mono", "stereo"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Join(tc.parts...)
			if err == nil {
				t.Fatalf("Join succeeded: %d frames", got.Frames)
			}
			for _, sub := range tc.want {
				if !strings.Contains(err.Error(), sub) {
					t.Errorf("error %q does not mention %q", err, sub)
				}
			}
		})
	}
}

func TestDurationRounding(t *testing.T) {
	a := Audio{Frames: 137, SampleRate: 44100, SamplesPerFrame: 1152}
	want := 137 * 1152 / 44100.0
	if got := a.Duration().Seconds(); math.Abs(got-want) > 1e-6 {
		t.Errorf("Duration = %v s, want %v s", got, want)
	}
	if (Audio{}).Duration() != 0 {
		t.Error("zero Audio has a duration")
	}
}
