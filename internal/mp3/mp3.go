// Package mp3 joins the MP3 chunks ElevenLabs returns into one file. Each
// chunk loses its ID3 and APE tags and its Xing/Info/VBRI header frame, and
// the remaining audio frames are concatenated. A kept header frame would give
// the first chunk's frame count, so some players would report only that
// chunk's length. Only MPEG audio Layer III is understood.
package mp3

import (
	"bytes"
	"errors"
	"fmt"
	"time"
)

// ErrNoAudio means the data holds no MPEG Layer III audio frames.
var ErrNoAudio = errors.New("no MP3 audio found")

// Audio is the audio frames of one MP3 stream, with tags and the VBR/Info
// header frame removed. Every frame has the same sample rate and channel count.
type Audio struct {
	Data            []byte // audio frames, back to back
	Frames          int
	SampleRate      int // Hz
	Channels        int // 1 or 2
	SamplesPerFrame int // per channel: 1152 for MPEG-1, 576 for MPEG-2 and 2.5
}

// Duration is the playing time of all frames.
func (a Audio) Duration() time.Duration {
	if a.SampleRate <= 0 {
		return 0
	}
	return time.Duration(int64(a.Frames) * int64(a.SamplesPerFrame) * int64(time.Second) / int64(a.SampleRate))
}

func (a Audio) describe() string {
	ch := "stereo"
	if a.Channels == 1 {
		ch = "mono"
	}
	return fmt.Sprintf("%d Hz %s", a.SampleRate, ch)
}

// Join parses each part and concatenates their audio frames. The parts must
// share a sample rate and channel count; errors number the parts from 1 as
// "chunk N".
func Join(parts ...[]byte) (*Audio, error) {
	if len(parts) == 0 {
		return nil, errors.New("no audio chunks to join")
	}
	var out *Audio
	for i, part := range parts {
		a, err := Parse(part)
		if err != nil {
			return nil, fmt.Errorf("chunk %d: %w", i+1, err)
		}
		if out == nil {
			out = a
			continue
		}
		if a.SampleRate != out.SampleRate || a.Channels != out.Channels {
			return nil, fmt.Errorf("chunk %d is %s but chunk 1 is %s", i+1, a.describe(), out.describe())
		}
		out.Data = append(out.Data, a.Data...)
		out.Frames += a.Frames
	}
	return out, nil
}

// Parse extracts the audio frames of one MP3 file. It skips ID3v2 tags at the
// start, drops a Xing, Info or VBRI header in the first frame, skips junk
// between frames, and stops at a trailing tag (ID3v1, APE, Lyrics3) or a
// truncated last frame.
func Parse(data []byte) (*Audio, error) {
	var (
		a      Audio
		format *header // of the first frame; later frames must match
		out    bytes.Buffer
	)
	p := skipID3v2(data)
	for p < len(data) {
		h, ok := frameAt(data, p, format)
		if ok && format == nil && !followedByFrame(data, p, h) {
			ok = false
		}
		if !ok {
			q := resync(data, p+1, format)
			if q < 0 {
				break // the rest is a trailing tag or junk
			}
			p = q
			continue
		}
		frame := data[p : p+h.length]
		p += h.length
		if format == nil {
			format = &h
			a.SampleRate, a.Channels, a.SamplesPerFrame = h.sampleRate, h.channels, h.samples
			if isHeaderFrame(frame, h) {
				continue
			}
		}
		out.Write(frame)
		a.Frames++
	}
	if a.Frames == 0 {
		return nil, ErrNoAudio
	}
	a.Data = out.Bytes()
	return &a, nil
}

type header struct {
	version    int // 3 MPEG-1, 2 MPEG-2, 0 MPEG-2.5
	crc        bool
	sampleRate int
	channels   int
	samples    int // per channel
	length     int // bytes, header included
}

func (h header) sameFormat(o header) bool {
	return h.version == o.version && h.sampleRate == o.sampleRate && h.channels == o.channels
}

// Layer III bitrates in kbit/s by index; 0 is "free" and 15 is invalid.
var (
	bitratesV1 = [16]int{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 0}
	bitratesV2 = [16]int{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160, 0}
)

var sampleRates = map[int][3]int{
	3: {44100, 48000, 32000},
	2: {22050, 24000, 16000},
	0: {11025, 12000, 8000},
}

// parseHeader decodes a 4-byte Layer III frame header.
func parseHeader(b []byte) (header, bool) {
	if len(b) < 4 || b[0] != 0xFF || b[1]&0xE0 != 0xE0 {
		return header{}, false
	}
	version := int(b[1]>>3) & 3
	layer := int(b[1]>>1) & 3
	brIndex := int(b[2] >> 4)
	srIndex := int(b[2]>>2) & 3
	if version == 1 || layer != 1 || brIndex == 0 || brIndex == 15 || srIndex == 3 || b[3]&3 == 2 {
		return header{}, false
	}
	h := header{
		version:    version,
		crc:        b[1]&1 == 0,
		sampleRate: sampleRates[version][srIndex],
		channels:   2,
	}
	if b[3]>>6 == 3 {
		h.channels = 1
	}
	padding := int(b[2]>>1) & 1
	if version == 3 {
		h.samples = 1152
		h.length = 144*bitratesV1[brIndex]*1000/h.sampleRate + padding
	} else {
		h.samples = 576
		h.length = 72*bitratesV2[brIndex]*1000/h.sampleRate + padding
	}
	return h, true
}

// frameAt reports whether a whole frame matching format (if not nil) starts at p.
func frameAt(data []byte, p int, format *header) (header, bool) {
	h, ok := parseHeader(data[p:])
	if !ok || p+h.length > len(data) || (format != nil && !h.sameFormat(*format)) {
		return header{}, false
	}
	return h, true
}

// followedByFrame reports whether the frame h at p ends the data or is
// followed by a frame of the same format. It confirms a sync found without
// context, so that stray 0xFF bytes are not taken for audio.
func followedByFrame(data []byte, p int, h header) bool {
	next := p + h.length
	if next == len(data) {
		return true
	}
	_, ok := frameAt(data, next, &h)
	return ok
}

// resync finds the next confirmed frame at or after p, or returns -1.
func resync(data []byte, p int, format *header) int {
	for ; p+4 <= len(data); p++ {
		if data[p] != 0xFF {
			continue
		}
		if h, ok := frameAt(data, p, format); ok && followedByFrame(data, p, h) {
			return p
		}
	}
	return -1
}

// skipID3v2 returns the offset after any ID3v2 tags at the start of data.
func skipID3v2(data []byte) int {
	p := 0
	for len(data)-p >= 10 && string(data[p:p+3]) == "ID3" {
		b := data[p:]
		if b[3] == 0xFF || b[4] == 0xFF || (b[6]|b[7]|b[8]|b[9])&0x80 != 0 {
			break // not a valid tag header
		}
		size := int(b[6])<<21 | int(b[7])<<14 | int(b[8])<<7 | int(b[9])
		size += 10
		if b[5]&0x10 != 0 {
			size += 10 // footer
		}
		p += size
	}
	return min(p, len(data))
}

// isHeaderFrame reports whether frame (the stream's first) carries a Xing,
// Info or VBRI header instead of audio. The Xing/Info tag follows the side
// information; some encoders place it after the CRC as well, so both offsets
// are checked. VBRI always sits 32 bytes after the frame header.
func isHeaderFrame(frame []byte, h header) bool {
	side := 32
	switch {
	case h.version == 3 && h.channels == 1:
		side = 17
	case h.version != 3 && h.channels == 1:
		side = 9
	case h.version != 3:
		side = 17
	}
	for _, off := range []int{4 + side, 4 + side + 2} {
		if off+4 <= len(frame) {
			if tag := string(frame[off : off+4]); tag == "Xing" || tag == "Info" {
				return true
			}
		}
	}
	return len(frame) >= 40 && string(frame[36:40]) == "VBRI"
}
