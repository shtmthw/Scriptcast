package mp3

import (
	"bytes"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestJoinFFmpegFiles is the Phase 2 "Done when" check: two MP3s made by
// ffmpeg, each with an ID3v2 tag and a Xing/Info (LAME) header, join into one
// file whose ffprobe duration equals the sum of theirs within 0.1 s.
//
// It skips when ffmpeg or ffprobe is missing, unless SCRIPTCAST_REQUIRE_FFMPEG
// is set (for CI).
func TestJoinFFmpegFiles(t *testing.T) {
	ffmpeg, ffprobe := needFFmpeg(t)
	tests := []struct {
		name     string
		rate     int
		kbps     int
		channels int
		// The 0.1 s check against the inputs' gapless durations holds at
		// 44.1 kHz. At 22.05 kHz each input's encoder delay and padding
		// (about 1,105 + up to 575 samples) alone add 50 to 76 ms, which is
		// real audio in the joined stream, so that format checks only the
		// frame-exact duration.
		checkSum bool
	}{
		{"mp3_44100_128 mono (ElevenLabs default)", 44100, 128, 1, true},
		{"mp3_44100_192 stereo", 44100, 192, 2, true},
		{"mp3_22050_32 mono", 22050, 32, 1, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			encode := func(name string, freq int, seconds float64, extra ...string) (string, []byte) {
				path := filepath.Join(dir, name)
				args := []string{"-v", "error", "-nostdin", "-y",
					"-f", "lavfi", "-i", fmt.Sprintf("sine=frequency=%d:duration=%g", freq, seconds),
					"-ar", strconv.Itoa(tc.rate), "-ac", strconv.Itoa(tc.channels),
					"-c:a", "libmp3lame", "-b:a", fmt.Sprintf("%dk", tc.kbps),
					"-metadata", "title=" + name}
				args = append(args, extra...)
				args = append(args, path)
				if out, err := exec.CommandContext(t.Context(), ffmpeg, args...).CombinedOutput(); err != nil {
					t.Fatalf("ffmpeg: %v\n%s", err, out)
				}
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				return path, data
			}
			pathA, a := encode("a.mp3", 440, 1.3)
			pathB, b := encode("b.mp3", 660, 2.2, "-write_id3v1", "1")
			for name, data := range map[string][]byte{"a.mp3": a, "b.mp3": b} {
				if !bytes.HasPrefix(data, []byte("ID3")) {
					t.Fatalf("%s has no ID3v2 tag, so this test would not exercise tag stripping", name)
				}
				if !bytes.Contains(data[:min(len(data), 2048)], []byte("Info")) && !bytes.Contains(data[:min(len(data), 2048)], []byte("Xing")) {
					t.Fatalf("%s has no Xing/Info header, so this test would not exercise header stripping", name)
				}
			}

			joined, err := Join(a, b)
			if err != nil {
				t.Fatalf("Join: %v", err)
			}
			pathJ := filepath.Join(dir, "joined.mp3")
			if err := os.WriteFile(pathJ, joined.Data, 0o600); err != nil {
				t.Fatal(err)
			}

			durA, durB, durJ := probe(t, ffprobe, pathA), probe(t, ffprobe, pathB), probe(t, ffprobe, pathJ)
			frameTime := joined.Duration().Seconds()
			t.Logf("ffprobe: a %.6f s + b %.6f s = %.6f s; joined %.6f s (%d frames = %.6f s)",
				durA, durB, durA+durB, durJ, joined.Frames, frameTime)

			if tc.checkSum && math.Abs(durJ-(durA+durB)) > 0.1 {
				t.Errorf("joined duration %.6f s differs from the sum %.6f s by more than 0.1 s", durJ, durA+durB)
			}
			if math.Abs(durJ-frameTime) > 0.01 {
				t.Errorf("ffprobe says %.6f s but the joined frames last %.6f s", durJ, frameTime)
			}

			// Each input's frames survive whole: decoding the joined file
			// gives no errors.
			out, err := exec.CommandContext(t.Context(), ffmpeg, "-v", "error", "-nostdin", "-i", pathJ, "-f", "null", "-").CombinedOutput()
			if err != nil || len(bytes.TrimSpace(out)) != 0 {
				t.Errorf("decoding the joined file: %v\n%s", err, out)
			}
		})
	}
}

func needFFmpeg(t *testing.T) (ffmpeg, ffprobe string) {
	t.Helper()
	var missing []string
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		missing = append(missing, "ffmpeg")
	}
	ffprobe, err = exec.LookPath("ffprobe")
	if err != nil {
		missing = append(missing, "ffprobe")
	}
	if len(missing) > 0 {
		msg := strings.Join(missing, " and ") + " not found on PATH"
		if os.Getenv("SCRIPTCAST_REQUIRE_FFMPEG") != "" {
			t.Fatal(msg)
		}
		t.Skip(msg + "; set SCRIPTCAST_REQUIRE_FFMPEG=1 to make this a failure")
	}
	return ffmpeg, ffprobe
}

func probe(t *testing.T, ffprobe, path string) float64 {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), ffprobe, "-v", "error",
		"-show_entries", "format=duration", "-of", "default=noprint_wrappers=1:nokey=1", path).Output()
	if err != nil {
		t.Fatalf("ffprobe %s: %v", filepath.Base(path), err)
	}
	d, err := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	if err != nil {
		t.Fatalf("ffprobe %s: %q: %v", filepath.Base(path), out, err)
	}
	return d
}
