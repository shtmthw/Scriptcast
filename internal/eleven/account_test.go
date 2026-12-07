package eleven

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/shtmthw/scriptcast/internal/eleven/eleventest"
	"github.com/shtmthw/scriptcast/internal/events"
)

func TestVoicesFollowsEveryPage(t *testing.T) {
	srv := newServer(t)
	srv.PageCap = 2 // 5 voices -> 3 pages
	c, _ := newClient(t, srv)
	voices, err := c.Voices(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(voices) != len(srv.Voices) {
		t.Fatalf("got %d voices, want %d", len(voices), len(srv.Voices))
	}
	for i, v := range voices {
		want := srv.Voices[i]
		if v.ID != want.ID || v.Name != want.Name || v.Category != want.Category || v.Description != want.Description || v.PreviewURL != want.PreviewURL || len(v.Labels) != len(want.Labels) {
			t.Errorf("voice %d = %+v, want %+v", i, v, want)
		}
	}
	qs := srv.VoiceQueries()
	if len(qs) != 3 {
		t.Fatalf("%d requests, want 3: %q", len(qs), qs)
	}
	for i, raw := range qs {
		q, _ := url.ParseQuery(raw)
		if q.Get("page_size") != "100" || q.Get("include_total_count") != "false" {
			t.Errorf("request %d query %q", i+1, raw)
		}
		if (i == 0) != (q.Get("next_page_token") == "") {
			t.Errorf("request %d next_page_token = %q", i+1, q.Get("next_page_token"))
		}
	}
}

func TestVoicesStopsOnARepeatedPageToken(t *testing.T) {
	calls := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"voices":[{"voice_id":"loop0000000000000001","name":"Loop"}],"has_more":true,"next_page_token":"same"}`))
	}))
	defer ts.Close()
	c, err := New(ts.URL, testKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Voices(context.Background()); err == nil || calls > 3 {
		t.Errorf("err = %v after %d calls; want an error within 3", err, calls)
	}
}

func TestModels(t *testing.T) {
	srv := newServer(t)
	srv.Models = append(srv.Models,
		// Only the deprecated limit field: still read.
		eleventest.Model{ID: "eleven_old_v1", Name: "Old", TTS: true, DeprecatedMaxChars: 2500, Languages: []string{"en"}},
		// No limit at all.
		eleventest.Model{ID: "eleven_mystery", Name: "Mystery", TTS: true},
	)
	c, _ := newClient(t, srv)
	models, err := c.Models(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != len(srv.Models) {
		t.Fatalf("%d models, want %d", len(models), len(srv.Models))
	}
	byID := map[string]Model{}
	for _, m := range models {
		byID[m.ID] = m
	}
	for id, want := range map[string]int{"eleven_multilingual_v2": 10000, "eleven_v3": 5000, "eleven_v4": 100000, "eleven_flash_v2": 30000, "eleven_old_v1": 2500, "eleven_mystery": 0} {
		if got := byID[id].MaxChars; got != want {
			t.Errorf("%s MaxChars = %d, want %d", id, got, want)
		}
	}
	mv2 := byID["eleven_multilingual_v2"]
	if !mv2.TTS || mv2.Name != "Eleven Multilingual v2" || len(mv2.Languages) != 3 || mv2.Languages[1].ID != "hi" || mv2.Languages[1].Name != "HI" {
		t.Errorf("multilingual v2 = %+v", mv2)
	}
	if byID["eleven_multilingual_sts_v2"].TTS {
		t.Error("speech-to-speech model marked TTS")
	}
	if m, ok := FindModel(models, "eleven_v3"); !ok || m.MaxChars != 5000 {
		t.Errorf("FindModel = %+v %v", m, ok)
	}
	if _, ok := FindModel(models, "nope"); ok {
		t.Error("FindModel found a missing model")
	}
}

func TestSubscription(t *testing.T) {
	srv := newServer(t)
	c, _ := newClient(t, srv)
	sub, err := c.Subscription(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if sub.Tier != "creator" || sub.CharacterCount != 18000 || sub.CharacterLimit != 100000 || sub.CharactersLeft() != 82000 || sub.NextResetUnix != 1798761600 || sub.Status != "active" {
		t.Errorf("subscription = %+v", sub)
	}
	over := Subscription{CharacterCount: 120, CharacterLimit: 100}
	if over.CharactersLeft() != 0 {
		t.Errorf("CharactersLeft over the limit = %d", over.CharactersLeft())
	}
}

func TestSubscriptionWithoutUserReadPermission(t *testing.T) {
	srv := newServer(t)
	srv.NoUserRead = true
	c, _ := newClient(t, srv)
	_, err := c.Subscription(context.Background())
	if !IsMissingPermission(err) {
		t.Errorf("IsMissingPermission(%v) = false", err)
	}
	if ErrorCode(err) != events.CodeElevenAuth || !strings.Contains(err.Error(), "user_read") {
		t.Errorf("err = %v, code %q", err, ErrorCode(err))
	}
	if IsMissingPermission(errors.New("other")) || IsMissingPermission(nil) {
		t.Error("IsMissingPermission is too eager")
	}
}

func TestAccountCallsWithWrongKey(t *testing.T) {
	srv := newServer(t)
	c, err := New(srv.URL, "sk_wrong_key_0000000000")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	_, e1 := c.Voices(ctx)
	_, e2 := c.Models(ctx)
	_, e3 := c.Subscription(ctx)
	for i, err := range []error{e1, e2, e3} {
		if ErrorCode(err) != events.CodeElevenAuth || IsMissingPermission(err) {
			t.Errorf("call %d: err = %v, code %q", i+1, err, ErrorCode(err))
		}
	}
}

func TestListCallsRetryServerErrors(t *testing.T) {
	n := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		if n < 3 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(`[{"model_id":"m1","name":"M1","can_do_text_to_speech":true}]`))
	}))
	defer ts.Close()
	c, err := New(ts.URL, testKey)
	if err != nil {
		t.Fatal(err)
	}
	fs := &fakeSleep{}
	c.Sleep = fs.sleep
	models, err := c.Models(context.Background())
	if err != nil || len(models) != 1 || n != 3 || len(fs.got()) != 2 {
		t.Errorf("models %v, err %v, %d calls, waits %v", models, err, n, fs.got())
	}
}

func TestNewChecksTheBaseURL(t *testing.T) {
	ok := []string{"https://api.elevenlabs.io", "https://api.eu.residency.elevenlabs.io/", "http://127.0.0.1:8080", "http://localhost:1234", "http://[::1]:99"}
	bad := []string{"http://api.elevenlabs.io", "http://example.com:80", "ftp://api.elevenlabs.io", "api.elevenlabs.io", "https://", "https://api.elevenlabs.io/v1?x=1", "https://user:pw@api.elevenlabs.io"}
	for _, u := range ok {
		if _, err := New(u, testKey); err != nil {
			t.Errorf("New(%q) = %v", u, err)
		}
	}
	for _, u := range bad {
		if _, err := New(u, testKey); err == nil {
			t.Errorf("New(%q) accepted", u)
		}
	}
	if _, err := New("", testKey); err != nil {
		t.Errorf("empty base URL should mean the default: %v", err)
	}
	for _, key := range []string{"", "  ", "sk_has\nnewline"} {
		if _, err := New(DefaultBaseURL, key); err == nil {
			t.Errorf("New accepted key %q", key)
		}
	}
}

func TestBaseURLFromEnv(t *testing.T) {
	t.Setenv(BaseURLEnv, "")
	if got := BaseURLFromEnv(); got != DefaultBaseURL {
		t.Errorf("default = %q", got)
	}
	t.Setenv(BaseURLEnv, "http://127.0.0.1:9")
	if got := BaseURLFromEnv(); got != "http://127.0.0.1:9" {
		t.Errorf("override = %q", got)
	}
}

// A redirect could carry the xi-api-key header to another host.
func TestRedirectsAreNotFollowed(t *testing.T) {
	var leaked bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked = r.Header.Get("xi-api-key") != ""
	}))
	defer other.Close()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/steal", http.StatusFound)
	}))
	defer ts.Close()
	c, err := New(ts.URL, testKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Models(context.Background()); err == nil || !strings.Contains(err.Error(), "redirect") {
		t.Errorf("err = %v", err)
	}
	if leaked {
		t.Error("the API key followed the redirect")
	}
}

func TestErrorBodiesAreShortAndRedacted(t *testing.T) {
	long := strings.Repeat("x", 5000)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte("<html>" + testKey + long + "</html>"))
	}))
	defer ts.Close()
	c, err := New(ts.URL, testKey)
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Models(context.Background())
	if err == nil || strings.Contains(err.Error(), testKey) || len(err.Error()) > 600 {
		t.Errorf("err (%d bytes) = %.200q", len(err.Error()), err)
	}
}

func TestVoiceIDsArePathEscaped(t *testing.T) {
	srv := newServer(t)
	c, _ := newClient(t, srv)
	_, err := c.Speak(context.Background(), SpeechRequest{VoiceID: "../../v1/user/subscription", Text: "Hello."})
	if err == nil {
		t.Fatal("no error")
	}
	calls := srv.Calls()
	if len(calls) != 1 || calls[0].VoiceID != "../../v1/user/subscription" {
		t.Errorf("calls = %+v", calls)
	}
}
