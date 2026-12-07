package eleven

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shtmthw/scriptcast/internal/config"
	"github.com/shtmthw/scriptcast/internal/mp3"
	"github.com/shtmthw/scriptcast/internal/secrets"
)

// Live tests call the real ElevenLabs API with the stored elevenlabs_api_key
// (or SCRIPTCAST_SECRET_ELEVENLABS_API_KEY). They are skipped unless
// SCRIPTCAST_LIVE_ELEVENLABS=1. The Hindi test spends about 200 credits.
//
//	SCRIPTCAST_LIVE_ELEVENLABS=1 go test ./internal/eleven -run Live -v
//
// Optional: SCRIPTCAST_LIVE_VOICE (name or ID; default: the first premade
// voice), SCRIPTCAST_LIVE_MODEL (default eleven_multilingual_v2),
// SCRIPTCAST_LIVE_OUT (MP3 path; default scriptcast-live-hindi.mp3 in the
// temp directory, kept so you can listen to it).

func liveClient(t *testing.T) *Client {
	t.Helper()
	if os.Getenv("SCRIPTCAST_LIVE_ELEVENLABS") != "1" {
		t.Skip("set SCRIPTCAST_LIVE_ELEVENLABS=1 to call the real ElevenLabs API")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	dir, err := config.Dir()
	if err != nil {
		t.Fatal(err)
	}
	store, err := secrets.Open(ctx, secrets.Options{FallbackDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	key, err := store.Get(ctx, secrets.ElevenLabsAPIKey)
	if err != nil {
		t.Fatalf("no ElevenLabs key (%v); run: scriptcast secret set elevenlabs_api_key", err)
	}
	c, err := New(BaseURLFromEnv(), key)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// recorder keeps the JSON bodies of the requests a client sends (never the
// headers, which hold the key).
type recorder struct {
	mu     sync.Mutex
	next   http.RoundTripper
	bodies []map[string]any
}

func (r *recorder) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body != nil && req.Method == http.MethodPost {
		b, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		req.Body = io.NopCloser(bytes.NewReader(b))
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		r.mu.Lock()
		r.bodies = append(r.bodies, m)
		r.mu.Unlock()
	}
	return r.next.RoundTrip(req)
}

// TestLiveAccount confirms the field names the plan marks "verify": the
// limit field of GET /v1/models, the paging fields of GET /v2/voices and the
// credit fields of GET /v1/user/subscription.
func TestLiveAccount(t *testing.T) {
	c := liveClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	var rawModels []map[string]any
	if err := c.getJSON(ctx, "/v1/models", nil, &rawModels); err != nil {
		t.Fatal(err)
	}
	var withNew, withOld int
	for _, m := range rawModels {
		if _, ok := m["maximum_text_length_per_request"]; ok {
			withNew++
		}
		if _, ok := m["max_characters_request_subscribed_user"]; ok {
			withOld++
		}
	}
	t.Logf("GET /v1/models: %d models; %d have maximum_text_length_per_request, %d have max_characters_request_subscribed_user", len(rawModels), withNew, withOld)
	if withNew+withOld == 0 {
		t.Error("no model reports a per-request limit under either field name")
	}
	models, err := c.Models(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range models {
		if m.TTS {
			t.Logf("  %-28s max %6d characters, %d languages", m.ID, m.MaxChars, len(m.Languages))
		}
	}

	var rawVoices map[string]any
	if err := c.getJSON(ctx, "/v2/voices", map[string][]string{"page_size": {"100"}, "include_total_count": {"false"}}, &rawVoices); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"voices", "has_more", "next_page_token"} {
		if _, ok := rawVoices[k]; !ok {
			t.Errorf("GET /v2/voices has no %q field", k)
		}
	}
	voices, err := c.Voices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("GET /v2/voices: %d voices in all", len(voices))

	sub, err := c.Subscription(ctx)
	switch {
	case IsMissingPermission(err):
		t.Logf("GET /v1/user/subscription: the key lacks user_read (%v); the credits line will be hidden", err)
	case err != nil:
		t.Fatal(err)
	default:
		t.Logf("GET /v1/user/subscription: tier %s, %d of %d used, %d left", sub.Tier, sub.CharacterCount, sub.CharacterLimit, sub.CharactersLeft())
		if sub.CharacterLimit == 0 {
			t.Error("character_limit is 0 or missing")
		}
	}
}

// TestLiveHindiTwoParagraphs is the Phase 3 "Done when" live check: a
// two-paragraph Hindi script, voiced in two stitched requests, joins into one
// playable MP3.
func TestLiveHindiTwoParagraphs(t *testing.T) {
	c := liveClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	rec := &recorder{next: c.HTTP.Transport}
	hc := *c.HTTP
	hc.Transport = rec
	c.HTTP = &hc
	c.Log = func(m string) { t.Log(m) }

	model := os.Getenv("SCRIPTCAST_LIVE_MODEL")
	if model == "" {
		model = DefaultModel
	}
	voice := os.Getenv("SCRIPTCAST_LIVE_VOICE")
	var v Voice
	if IsVoiceID(voice) {
		v = Voice{ID: voice}
	} else {
		voices, err := c.Voices(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if voice == "" {
			for _, cand := range voices {
				if cand.Category == "premade" {
					v = cand
					break
				}
			}
			if v.ID == "" {
				t.Fatal("no premade voice; set SCRIPTCAST_LIVE_VOICE")
			}
		} else if v, err = ResolveVoice(voices, voice); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("voice %q (%s), model %s", v.Name, v.ID, model)

	p1 := "नमस्ते दोस्तों। आज हम एजेंटिक एआई के बारे में बात करेंगे। यह तकनीक तेज़ी से बदल रही है।"
	p2 := "दूसरे हिस्से में हम देखेंगे कि टूल कॉलिंग कैसे काम करती है। वीडियो के अंत तक ज़रूर देखें।"
	limit := max(len([]rune(p1)), len([]rune(p2))) // one request per paragraph
	sp, err := c.Speak(ctx, SpeechRequest{
		VoiceID: v.ID, ModelID: model, Text: p1 + "\n\n" + p2, LanguageCode: "hi", MaxChars: limit,
		Progress: func(i, n int) { t.Logf("request %d of %d", i, n) },
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range sp.Warnings {
		t.Logf("warning: %s", w)
	}

	// Verify row: the request-id response header carries the stitching ID.
	if sp.Requests != 2 || len(sp.RequestIDs) != 2 || slices.Contains(sp.RequestIDs, "") {
		t.Errorf("request IDs = %q from %d requests; want 2 (is the request-id header still sent?)", sp.RequestIDs, sp.Requests)
	}
	rec.mu.Lock()
	bodies := slices.Clone(rec.bodies)
	rec.mu.Unlock()
	if SupportsStitching(model) && len(bodies) == 2 && len(sp.RequestIDs) > 0 {
		got, _ := json.Marshal(bodies[1]["previous_request_ids"])
		want, _ := json.Marshal(sp.RequestIDs[:1])
		if string(got) != string(want) {
			t.Errorf("request 2 previous_request_ids = %s, want %s", got, want)
		}
	}
	t.Logf("characters sent %d; character-cost header total %d (reported on every response: %v)", sp.Characters, sp.CharacterCost, sp.CostReported)

	out := os.Getenv("SCRIPTCAST_LIVE_OUT")
	if out == "" {
		out = filepath.Join(os.TempDir(), "scriptcast-live-hindi.mp3")
	}
	if err := os.WriteFile(out, sp.Audio.Data, 0o644); err != nil {
		t.Fatal(err)
	}
	a, err := mp3.Parse(sp.Audio.Data)
	if err != nil || a.Frames != sp.Audio.Frames {
		t.Fatalf("joined MP3 does not parse back: %v", err)
	}
	t.Logf("wrote %s: %d frames, %d Hz, %d channel(s), %.2f s. Listen to it.", out, a.Frames, a.SampleRate, a.Channels, a.Duration().Seconds())
	if a.Duration() < 3*time.Second {
		t.Errorf("only %v of audio for two paragraphs", a.Duration())
	}

	if _, err := exec.LookPath("ffmpeg"); err == nil {
		cmd := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-i", out, "-f", "null", "-")
		if msg, err := cmd.CombinedOutput(); err != nil || len(bytes.TrimSpace(msg)) > 0 {
			t.Errorf("ffmpeg cannot decode the joined file cleanly: %v %s", err, msg)
		}
	} else {
		t.Log("ffmpeg not found; decode check skipped")
	}
	if _, err := exec.LookPath("ffprobe"); err == nil {
		msg, err := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", out).Output()
		d, perr := strconv.ParseFloat(strings.TrimSpace(string(msg)), 64)
		if err != nil || perr != nil {
			t.Errorf("ffprobe: %v %v", err, perr)
		} else if diff := d - a.Duration().Seconds(); diff > 0.1 || diff < -0.1 {
			t.Errorf("ffprobe duration %.3f s, frames say %.3f s", d, a.Duration().Seconds())
		} else {
			t.Logf("ffprobe duration %.3f s matches the frame count", d)
		}
	}
}
