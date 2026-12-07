package eleven

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shtmthw/scriptcast/internal/eleven/eleventest"
	"github.com/shtmthw/scriptcast/internal/events"
	"github.com/shtmthw/scriptcast/internal/mp3"
)

const testKey = "sk_test_0123456789abcdef0123"

// fakeSleep records waits instead of sleeping.
type fakeSleep struct {
	mu    sync.Mutex
	waits []time.Duration
}

func (f *fakeSleep) sleep(ctx context.Context, d time.Duration) error {
	f.mu.Lock()
	f.waits = append(f.waits, d)
	f.mu.Unlock()
	return ctx.Err()
}

func (f *fakeSleep) got() []time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.waits)
}

func newServer(t *testing.T) *eleventest.Server {
	t.Helper()
	srv := eleventest.New(testKey)
	t.Cleanup(srv.Close)
	return srv
}

func newClient(t *testing.T, srv *eleventest.Server) (*Client, *fakeSleep) {
	t.Helper()
	c, err := New(srv.URL, testKey)
	if err != nil {
		t.Fatal(err)
	}
	fs := &fakeSleep{}
	c.Sleep = fs.sleep
	return c, fs
}

// paragraphs returns n short paragraphs. With MaxChars set to paraLimit,
// Split makes exactly one request per paragraph.
func paragraphs(n int) (text string, chunks []string) {
	for i := range n {
		chunks = append(chunks, fmt.Sprintf("Paragraph %d of the script. It has two sentences.", i+1))
	}
	return strings.Join(chunks, "\n\n"), chunks
}

const paraLimit = 60

func noViolations(t *testing.T, srv *eleventest.Server) {
	t.Helper()
	for _, v := range srv.Violations() {
		t.Errorf("mock: %s", v)
	}
}

// "Done when": previous_request_ids holds at most 3 IDs, newest last.
func TestSpeakStitchesAtMostThreePreviousRequestIDsNewestLast(t *testing.T) {
	for _, model := range []string{"eleven_multilingual_v2", "eleven_flash_v2_5", "eleven_v4"} {
		t.Run(model, func(t *testing.T) {
			srv := newServer(t)
			c, _ := newClient(t, srv)
			text, chunks := paragraphs(6)
			sp, err := c.Speak(context.Background(), SpeechRequest{
				VoiceID: eleventest.VoiceID(1), ModelID: model, Text: text, MaxChars: paraLimit,
			})
			if err != nil {
				t.Fatal(err)
			}
			noViolations(t, srv)
			calls, issued := srv.Calls(), srv.Issued()
			if len(calls) != len(chunks) || len(issued) != len(chunks) {
				t.Fatalf("%d calls, %d IDs issued; want %d", len(calls), len(issued), len(chunks))
			}
			if calls[0].HasPreviousRequestIDs {
				t.Errorf("first request sends previous_request_ids %q", calls[0].PreviousRequestIDs)
			}
			for k, call := range calls {
				if call.Text != chunks[k] {
					t.Errorf("request %d text = %q, want %q", k+1, call.Text, chunks[k])
				}
				want := issued[max(0, k-3):k]
				if len(call.PreviousRequestIDs) > 3 {
					t.Errorf("request %d sends %d previous IDs", k+1, len(call.PreviousRequestIDs))
				}
				if !slices.Equal(call.PreviousRequestIDs, want) {
					t.Errorf("request %d previous_request_ids = %q, want %q (newest last)", k+1, call.PreviousRequestIDs, want)
				}
			}
			if !slices.Equal(sp.RequestIDs, issued) {
				t.Errorf("Speech.RequestIDs = %q, want %q", sp.RequestIDs, issued)
			}
		})
	}
}

// "Done when": no previous_request_ids on eleven_v3.
func TestSpeakSendsNoPreviousRequestIDsOnElevenV3(t *testing.T) {
	srv := newServer(t)
	c, _ := newClient(t, srv)
	text, chunks := paragraphs(5)
	if _, err := c.Speak(context.Background(), SpeechRequest{
		VoiceID: eleventest.VoiceID(1), ModelID: "eleven_v3", Text: text, MaxChars: paraLimit,
	}); err != nil {
		t.Fatal(err)
	}
	noViolations(t, srv)
	calls := srv.Calls()
	if len(calls) != len(chunks) {
		t.Fatalf("%d calls, want %d", len(calls), len(chunks))
	}
	for k, call := range calls {
		if call.HasPreviousRequestIDs {
			t.Errorf("eleven_v3 request %d sends previous_request_ids %q", k+1, call.PreviousRequestIDs)
		}
	}
}

// The mock itself must catch broken stitching, or the tests above prove nothing.
func TestMockRejectsBrokenStitching(t *testing.T) {
	srv := newServer(t)
	c, _ := newClient(t, srv)
	// Issue four IDs with a correct client.
	text, _ := paragraphs(4)
	if _, err := c.Speak(context.Background(), SpeechRequest{VoiceID: eleventest.VoiceID(1), Text: text, MaxChars: paraLimit}); err != nil {
		t.Fatal(err)
	}
	ids := srv.Issued()
	noViolations(t, srv)

	cases := []struct {
		name  string
		model string
		prev  []string
	}{
		{"four IDs", "eleven_multilingual_v2", ids},
		{"newest first", "eleven_multilingual_v2", []string{ids[3], ids[2], ids[1]}},
		{"not the latest", "eleven_multilingual_v2", []string{ids[0], ids[1], ids[2]}},
		{"unknown ID", "eleven_multilingual_v2", []string{"someone-elses-id"}},
		{"any ID on eleven_v3", "eleven_v3", []string{ids[3]}},
		{"empty list on eleven_v3", "eleven_v3", []string{}},
	}
	for _, tc := range cases {
		before := len(srv.Violations())
		var gotStatus int
		err := c.do(context.Background(), request{
			method: http.MethodPost, path: "/v1/text-to-speech/" + eleventest.VoiceID(1), accept: "audio/mpeg",
			query: map[string][]string{"output_format": {"mp3_44100_128"}},
			body:  map[string]any{"text": "Hello.", "model_id": tc.model, "previous_request_ids": tc.prev},
		}, func(resp *http.Response) error { gotStatus = resp.StatusCode; return nil })
		if err == nil && gotStatus == http.StatusOK {
			t.Errorf("%s: the mock accepted it", tc.name)
		}
		if len(srv.Violations()) == before {
			t.Errorf("%s: the mock recorded no violation", tc.name)
		}
	}
}

// IDs must be under two hours old; the client keeps a safety margin.
func TestSpeakDropsRequestIDsNearingTwoHours(t *testing.T) {
	srv := newServer(t)
	c, _ := newClient(t, srv)
	t0 := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	now := t0
	c.Now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	text, _ := paragraphs(6)
	_, err := c.Speak(context.Background(), SpeechRequest{
		VoiceID: eleventest.VoiceID(1), Text: text, MaxChars: paraLimit,
		// Each request starts 50 minutes after the one before it, so an
		// ID is 50, 100 or 150 minutes old; only the first two are kept.
		Progress: func(i, _ int) { mu.Lock(); now = t0.Add(time.Duration(i-1) * 50 * time.Minute); mu.Unlock() },
	})
	if err != nil {
		t.Fatal(err)
	}
	noViolations(t, srv)
	calls, issued := srv.Calls(), srv.Issued()
	for k, call := range calls {
		want := issued[max(0, k-2):k]
		if !slices.Equal(call.PreviousRequestIDs, want) {
			t.Errorf("request %d previous_request_ids = %q, want %q", k+1, call.PreviousRequestIDs, want)
		}
	}
}

func TestSpeakWithoutRequestIDHeaderWarnsOnce(t *testing.T) {
	srv := newServer(t)
	srv.OmitRequestID = true
	c, _ := newClient(t, srv)
	text, _ := paragraphs(3)
	sp, err := c.Speak(context.Background(), SpeechRequest{VoiceID: eleventest.VoiceID(1), Text: text, MaxChars: paraLimit})
	if err != nil {
		t.Fatal(err)
	}
	noViolations(t, srv)
	for k, call := range srv.Calls() {
		if call.HasPreviousRequestIDs {
			t.Errorf("request %d sends previous_request_ids %q", k+1, call.PreviousRequestIDs)
		}
	}
	if len(sp.Warnings) != 1 || !strings.Contains(sp.Warnings[0], "request-id") {
		t.Errorf("warnings = %q, want one about request-id", sp.Warnings)
	}
}

func TestSpeakRequestShape(t *testing.T) {
	srv := newServer(t)
	c, _ := newClient(t, srv)
	ctx := context.Background()

	// language_code goes to models that take it...
	if _, err := c.Speak(ctx, SpeechRequest{VoiceID: eleventest.VoiceID(5), ModelID: "eleven_flash_v2_5", Text: "नमस्ते दुनिया।", LanguageCode: "hi", OutputFormat: "mp3_44100_192"}); err != nil {
		t.Fatal(err)
	}
	// ...but not to eleven_multilingual_v2, and the defaults fill in.
	if _, err := c.Speak(ctx, SpeechRequest{VoiceID: eleventest.VoiceID(5), Text: "नमस्ते दुनिया।", LanguageCode: "hi"}); err != nil {
		t.Fatal(err)
	}
	noViolations(t, srv)
	calls := srv.Calls()
	if len(calls) != 2 {
		t.Fatalf("%d calls", len(calls))
	}
	for _, call := range calls {
		if !call.APIKeyOK || call.ContentType != "application/json" || call.Accept != "audio/mpeg" || !strings.HasPrefix(call.UserAgent, "scriptcast/") {
			t.Errorf("headers: %+v", call)
		}
		if call.VoiceID != eleventest.VoiceID(5) || call.Text != "नमस्ते दुनिया।" {
			t.Errorf("voice/text: %+v", call)
		}
	}
	if c0 := calls[0]; c0.ModelID != "eleven_flash_v2_5" || c0.OutputFormat != "mp3_44100_192" || !c0.HasLanguageCode || c0.LanguageCode != "hi" {
		t.Errorf("flash call: %+v", c0)
	}
	if c1 := calls[1]; c1.ModelID != "eleven_multilingual_v2" || c1.OutputFormat != "mp3_44100_128" || c1.HasLanguageCode {
		t.Errorf("default call: %+v", c1)
	}
}

func TestSpeakJoinsChunksIntoOneMP3(t *testing.T) {
	srv := newServer(t)
	c, _ := newClient(t, srv)
	text, chunks := paragraphs(4)
	var progress [][2]int
	sp, err := c.Speak(context.Background(), SpeechRequest{
		VoiceID: eleventest.VoiceID(1), Text: text, MaxChars: paraLimit,
		Progress: func(i, n int) { progress = append(progress, [2]int{i, n}) },
	})
	if err != nil {
		t.Fatal(err)
	}
	wantFrames, wantChars := 0, 0
	for _, ch := range chunks {
		wantFrames += eleventest.FramesFor(ch)
		wantChars += len([]rune(ch))
	}
	if sp.Requests != 4 || sp.Characters != wantChars || sp.CharacterCost != wantChars || !sp.CostReported {
		t.Errorf("Speech = %d requests, %d chars, cost %d (%v); want 4, %d", sp.Requests, sp.Characters, sp.CharacterCost, sp.CostReported, wantChars)
	}
	if sp.Audio == nil || sp.Audio.Frames != wantFrames || sp.Audio.SampleRate != eleventest.SampleRate || sp.Audio.Channels != eleventest.Channels {
		t.Fatalf("audio = %+v, want %d frames", sp.Audio, wantFrames)
	}
	// The joined bytes parse back to the same frames: no tags, no Info frame.
	again, err := mp3.Parse(sp.Audio.Data)
	if err != nil || again.Frames != wantFrames || strings.Contains(string(sp.Audio.Data), "Info") || strings.HasPrefix(string(sp.Audio.Data), "ID3") {
		t.Errorf("re-parse: %v, %+v", err, again)
	}
	if !slices.Equal(progress, [][2]int{{1, 4}, {2, 4}, {3, 4}, {4, 4}}) {
		t.Errorf("progress = %v", progress)
	}
}

func TestSpeakCapsRequestsAt5000Characters(t *testing.T) {
	srv := newServer(t)
	c, _ := newClient(t, srv)
	sentence := "This sentence is exactly fifty characters long ok. "
	text := strings.Repeat(sentence, 220) // 11,000 characters
	if _, err := c.Speak(context.Background(), SpeechRequest{VoiceID: eleventest.VoiceID(1), ModelID: "eleven_v4", Text: text, MaxChars: 100000}); err != nil {
		t.Fatal(err)
	}
	calls := srv.Calls()
	if len(calls) != 3 {
		t.Fatalf("%d requests, want 3", len(calls))
	}
	for k, call := range calls {
		if n := len([]rune(call.Text)); n > MaxChunkChars {
			t.Errorf("request %d has %d characters", k+1, n)
		}
	}
	noViolations(t, srv)
}

func TestSpeakRetriesBusyAndServerErrors(t *testing.T) {
	srv := newServer(t)
	c, fs := newClient(t, srv)
	var logs []string
	c.Log = func(m string) { logs = append(logs, m) }
	srv.FailCalls(map[int]eleventest.Failure{
		2: {Status: 429, RetryAfter: "7", Body: `{"detail":{"status":"too_many_concurrent_requests","message":"busy"}}`},
		3: {Status: 503},
	})
	text, chunks := paragraphs(2)
	sp, err := c.Speak(context.Background(), SpeechRequest{VoiceID: eleventest.VoiceID(1), Text: text, MaxChars: paraLimit})
	if err != nil {
		t.Fatal(err)
	}
	noViolations(t, srv)
	if got := fs.got(); !slices.Equal(got, []time.Duration{7 * time.Second, 2 * time.Second}) {
		t.Errorf("waits = %v, want [7s 2s] (Retry-After, then backoff)", got)
	}
	calls, issued := srv.Calls(), srv.Issued()
	if len(calls) != 4 || sp.Requests != 2 {
		t.Fatalf("%d calls, %d requests; want 4 and 2", len(calls), sp.Requests)
	}
	// Every attempt at chunk 2 carries chunk 1's ID.
	for _, call := range calls[1:] {
		if call.Text != chunks[1] || !slices.Equal(call.PreviousRequestIDs, issued[:1]) {
			t.Errorf("retry: %q with previous %q", call.Text, call.PreviousRequestIDs)
		}
	}
	if len(logs) != 2 {
		t.Errorf("logs = %q, want one per retry", logs)
	}
}

func TestSpeakGivesUpAfterThreeRetries(t *testing.T) {
	for _, status := range []int{429, 500, 502} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			srv := newServer(t)
			c, fs := newClient(t, srv)
			srv.FailCalls(map[int]eleventest.Failure{1: {Status: status}, 2: {Status: status}, 3: {Status: status}, 4: {Status: status}, 5: {Status: 200}})
			_, err := c.Speak(context.Background(), SpeechRequest{VoiceID: eleventest.VoiceID(1), Text: "Hello there."})
			var ae *APIError
			if !errors.As(err, &ae) || ae.HTTPStatus != status || ae.Attempts != 4 {
				t.Fatalf("err = %v (%#v), want APIError %d after 4 attempts", err, ae, status)
			}
			if len(srv.Calls()) != 4 {
				t.Errorf("%d calls, want 4", len(srv.Calls()))
			}
			if got := fs.got(); !slices.Equal(got, []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}) {
				t.Errorf("waits = %v", got)
			}
			if !strings.Contains(err.Error(), "4 attempts") || !strings.Contains(err.Error(), fmt.Sprint(status)) {
				t.Errorf("message = %q", err)
			}
		})
	}
}

func TestSpeakRetryAfterForms(t *testing.T) {
	t0 := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	cases := []struct {
		header string
		want   time.Duration
	}{
		{"3", 3 * time.Second},
		{"0", time.Second},     // no wait asked: fall back to backoff
		{"bogus", time.Second}, // unreadable: backoff
		{t0.Add(45 * time.Second).Format(http.TimeFormat), 45 * time.Second},
		{t0.Add(-time.Minute).Format(http.TimeFormat), time.Second},
		{"86400", MaxRetryWait},
	}
	for _, tc := range cases {
		srv := newServer(t)
		c, fs := newClient(t, srv)
		c.Now = func() time.Time { return t0 }
		srv.FailCalls(map[int]eleventest.Failure{1: {Status: 429, RetryAfter: tc.header}})
		if _, err := c.Speak(context.Background(), SpeechRequest{VoiceID: eleventest.VoiceID(1), Text: "Hi there."}); err != nil {
			t.Fatalf("%q: %v", tc.header, err)
		}
		if got := fs.got(); !slices.Equal(got, []time.Duration{tc.want}) {
			t.Errorf("Retry-After %q: waits %v, want %v", tc.header, got, tc.want)
		}
	}
}

func TestSpeakErrorsMapToGUICodes(t *testing.T) {
	cases := []struct {
		name     string
		fail     eleventest.Failure
		code     string
		contains string
	}{
		{"bad key", eleventest.Failure{Status: 401, Body: `{"detail":{"status":"invalid_api_key","message":"Invalid API key"}}`}, events.CodeElevenAuth, "API key"},
		{"quota", eleventest.Failure{Status: 401, Body: `{"detail":{"status":"quota_exceeded","message":"This request exceeds your quota of 10000. You have 12 credits remaining."}}`}, events.CodeElevenQuota, "You have 12 credits remaining"},
		{"payment", eleventest.Failure{Status: 402, Body: `{"detail":{"status":"payment_required","message":"Payment required"}}`}, events.CodeElevenQuota, "credits"},
		{"missing permission", eleventest.Failure{Status: 401, Body: `{"detail":{"status":"missing_permissions","message":"The API key you used is missing the permission text_to_speech to execute this operation."}}`}, events.CodeElevenAuth, "text_to_speech"},
		{"newer error shape", eleventest.Failure{Status: 401, Body: `{"detail":{"type":"authentication_error","code":"invalid_api_key","message":"Invalid API key"}}`}, events.CodeElevenAuth, "API key"},
		{"voice gone", eleventest.Failure{Status: 404, Body: `{"detail":{"status":"voice_not_found","message":"A voice with that ID was not found."}}`}, events.CodeVoiceNotFound, "voice"},
		{"bare 404", eleventest.Failure{Status: 404, Body: `Not Found`}, events.CodeVoiceNotFound, "voice"},
		{"validation", eleventest.Failure{Status: 422, Body: `{"detail":[{"loc":["body","text"],"msg":"field required","type":"value_error.missing"}]}`}, "", "field required"},
		{"string detail", eleventest.Failure{Status: 400, Body: `{"detail":"Unsupported output format"}`}, "", "Unsupported output format"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := newServer(t)
			c, fs := newClient(t, srv)
			srv.FailCalls(map[int]eleventest.Failure{1: tc.fail, 2: {Status: 200}})
			_, err := c.Speak(context.Background(), SpeechRequest{VoiceID: eleventest.VoiceID(1), Text: "Hello."})
			if err == nil {
				t.Fatal("no error")
			}
			if got := ErrorCode(err); got != tc.code {
				t.Errorf("code = %q, want %q (err %v)", got, tc.code, err)
			}
			if !strings.Contains(err.Error(), tc.contains) {
				t.Errorf("message %q lacks %q", err, tc.contains)
			}
			if len(fs.got()) != 0 || len(srv.Calls()) != 1 {
				t.Errorf("a %d was retried", tc.fail.Status)
			}
		})
	}
}

func TestSpeakWrongKeyIsElevenAuth(t *testing.T) {
	srv := newServer(t)
	c, err := New(srv.URL, "sk_wrong_key_0000000000")
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Speak(context.Background(), SpeechRequest{VoiceID: eleventest.VoiceID(1), Text: "Hello."})
	if ErrorCode(err) != events.CodeElevenAuth {
		t.Errorf("err = %v, code %q", err, ErrorCode(err))
	}
}

func TestSpeakUnknownVoiceIsVoiceNotFound(t *testing.T) {
	srv := newServer(t)
	c, _ := newClient(t, srv)
	_, err := c.Speak(context.Background(), SpeechRequest{VoiceID: "nosuchvoice000000000", Text: "Hello."})
	if ErrorCode(err) != events.CodeVoiceNotFound {
		t.Errorf("err = %v, code %q", err, ErrorCode(err))
	}
}

func TestSpeakErrorNamesTheFailedRequest(t *testing.T) {
	srv := newServer(t)
	c, _ := newClient(t, srv)
	srv.FailCalls(map[int]eleventest.Failure{3: {Status: 400, Body: `{"detail":{"status":"bad","message":"nope"}}`}})
	text, _ := paragraphs(4)
	_, err := c.Speak(context.Background(), SpeechRequest{VoiceID: eleventest.VoiceID(1), Text: text, MaxChars: paraLimit})
	if err == nil || !strings.Contains(err.Error(), "request 3 of 4") {
		t.Errorf("err = %v", err)
	}
}

func TestSpeakRedactsTheKeyFromErrors(t *testing.T) {
	srv := newServer(t)
	c, _ := newClient(t, srv)
	srv.FailCalls(map[int]eleventest.Failure{1: {Status: 400, Body: `{"detail":{"status":"bad_request","message":"key ` + testKey + ` is not allowed here"}}`}})
	_, err := c.Speak(context.Background(), SpeechRequest{VoiceID: eleventest.VoiceID(1), Text: "Hello."})
	if err == nil || strings.Contains(err.Error(), testKey) || !strings.Contains(err.Error(), "[redacted]") {
		t.Errorf("err = %v", err)
	}
}

func TestSpeakRejectsBadRequests(t *testing.T) {
	srv := newServer(t)
	c, _ := newClient(t, srv)
	for name, req := range map[string]SpeechRequest{
		"no text":    {VoiceID: eleventest.VoiceID(1), Text: " \n\n "},
		"no voice":   {Text: "Hello."},
		"not an mp3": {VoiceID: eleventest.VoiceID(1), Text: "Hello.", OutputFormat: "pcm_44100"},
	} {
		if _, err := c.Speak(context.Background(), req); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if len(srv.Calls()) != 0 {
		t.Errorf("bad requests reached the API: %d", len(srv.Calls()))
	}
}

func TestSpeakNotAudio(t *testing.T) {
	srv := newServer(t)
	c, _ := newClient(t, srv)
	srv.FailCalls(map[int]eleventest.Failure{1: {Status: 200, Body: `{"ok":true}`}})
	_, err := c.Speak(context.Background(), SpeechRequest{VoiceID: eleventest.VoiceID(1), Text: "Hello."})
	if err == nil || !strings.Contains(err.Error(), "MP3") {
		t.Errorf("err = %v", err)
	}
}

func TestSpeakCancelDuringBackoff(t *testing.T) {
	srv := newServer(t)
	c, err := New(srv.URL, testKey) // real sleep
	if err != nil {
		t.Fatal(err)
	}
	srv.FailCalls(map[int]eleventest.Failure{1: {Status: 429, RetryAfter: "60"}})
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	start := time.Now()
	_, err = c.Speak(ctx, SpeechRequest{VoiceID: eleventest.VoiceID(1), Text: "Hello."})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("took %v to cancel", d)
	}
}

func TestSpeakCancelDuringRequest(t *testing.T) {
	srv := newServer(t)
	srv.Delay = 30 * time.Second
	c, _ := newClient(t, srv)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	start := time.Now()
	_, err := c.Speak(ctx, SpeechRequest{VoiceID: eleventest.VoiceID(1), Text: "Hello."})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("took %v to cancel", d)
	}
}

func TestModelRules(t *testing.T) {
	for model, want := range map[string]bool{"eleven_multilingual_v2": true, "eleven_flash_v2_5": true, "eleven_v4": true, "eleven_v3": false, "eleven_v3_preview": false} {
		if got := SupportsStitching(model); got != want {
			t.Errorf("SupportsStitching(%q) = %v", model, got)
		}
	}
	for model, want := range map[string]bool{"eleven_multilingual_v2": false, "eleven_multilingual_v1": false, "eleven_monolingual_v1": false, "eleven_flash_v2_5": true, "eleven_turbo_v2_5": true, "eleven_v3": true, "eleven_v4": true} {
		if got := SupportsLanguageCode(model); got != want {
			t.Errorf("SupportsLanguageCode(%q) = %v", model, got)
		}
	}
}
