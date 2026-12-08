// Package eleventest is a fake ElevenLabs API for tests. It serves
// GET /v2/voices (paged), GET /v1/models, GET /v1/user/subscription and
// POST /v1/text-to-speech/{voice_id}, which returns a small valid MP3.
//
// The fake checks every text-to-speech request the way the real API would and
// records each broken rule as a violation (and answers 400). In particular it
// checks request stitching: previous_request_ids holds at most 3 IDs, they are
// the most recent IDs it issued in the order it issued them (newest last), and
// eleven_v3 requests carry none.
package eleventest

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Voice is one voice in the fake account.
type Voice struct {
	ID          string
	Name        string
	Category    string
	Description string
	PreviewURL  string
	Labels      map[string]string
}

// Model is one model the fake serves. MaxChars fills
// maximum_text_length_per_request and DeprecatedMaxChars fills
// max_characters_request_subscribed_user; zero leaves a field out.
type Model struct {
	ID                 string
	Name               string
	TTS                bool
	MaxChars           int
	DeprecatedMaxChars int
	Languages          []string // language_id values
}

// Subscription is the fake account's plan.
type Subscription struct {
	Tier           string
	CharacterCount int
	CharacterLimit int
	NextResetUnix  int64
	Status         string
	CanExtend      bool
}

// Failure is an error response the fake gives instead of audio.
type Failure struct {
	Status     int
	Body       string // default: {"detail":{"status":"mock_failure","message":"..."}}
	RetryAfter string // Retry-After header, if not empty
}

// Call is one text-to-speech request the fake received.
type Call struct {
	VoiceID      string
	ModelID      string // as sent; empty when the field was left out
	Text         string
	OutputFormat string // output_format query parameter
	APIKeyOK     bool
	Accept       string
	ContentType  string
	UserAgent    string

	LanguageCode    string
	HasLanguageCode bool

	PreviousRequestIDs    []string
	HasPreviousRequestIDs bool // the field was present and not null

	Status    int    // status the fake answered
	RequestID string // the request-id the fake issued; empty unless Status is 200
	Frames    int    // audio frames in the answer
}

// MaxPreviousRequestIDs is the API's limit on previous_request_ids.
const MaxPreviousRequestIDs = 3

// Server is the fake. Set the exported fields before the first request.
type Server struct {
	*httptest.Server

	APIKey        string
	Voices        []Voice
	Models        []Model
	Subscription  Subscription
	NoUserRead    bool          // subscription answers 401 missing_permissions
	PageCap       int           // largest voices page served, default 100
	OmitRequestID bool          // leave the request-id header out
	Delay         time.Duration // wait before answering text-to-speech

	mu         sync.Mutex
	fail       map[int]Failure // by 1-based text-to-speech call number
	calls      []Call
	issued     []string
	violations []string
	voiceQs    []string
	requests   int
}

// VoiceID returns a 20-character voice ID for the n-th fake voice.
func VoiceID(n int) string { return fmt.Sprintf("voice%015d", n) }

// New starts a fake that accepts apiKey. It has a few voices, the models
// from docs/PLAN.md and a Creator subscription. Close it when done.
func New(apiKey string) *Server {
	s := &Server{
		APIKey: apiKey,
		Voices: []Voice{
			{ID: VoiceID(1), Name: "Rachel", Category: "premade", Description: "Calm narration", Labels: map[string]string{"accent": "american"}, PreviewURL: "https://example.invalid/rachel.mp3"},
			{ID: VoiceID(2), Name: "Sarah - Mature, Reassuring, Confident", Category: "premade"},
			{ID: VoiceID(3), Name: "Aria", Category: "premade"},
			{ID: VoiceID(4), Name: "Ariana", Category: "generated"},
			{ID: VoiceID(5), Name: "Hindi Narrator", Category: "cloned", Labels: map[string]string{"language": "hi"}},
		},
		Models: []Model{
			{ID: "eleven_multilingual_v2", Name: "Eleven Multilingual v2", TTS: true, MaxChars: 10000, DeprecatedMaxChars: 10000, Languages: []string{"en", "hi", "bn"}},
			{ID: "eleven_v3", Name: "Eleven v3", TTS: true, MaxChars: 5000, DeprecatedMaxChars: 5000, Languages: []string{"en", "hi"}},
			{ID: "eleven_flash_v2_5", Name: "Eleven Flash v2.5", TTS: true, MaxChars: 40000, DeprecatedMaxChars: 40000, Languages: []string{"en", "hi"}},
			{ID: "eleven_flash_v2", Name: "Eleven Flash v2", TTS: true, MaxChars: 30000, Languages: []string{"en"}},
			{ID: "eleven_v4", Name: "Eleven v4", TTS: true, MaxChars: 100000, Languages: []string{"en", "hi"}},
			{ID: "eleven_multilingual_sts_v2", Name: "Eleven Multilingual v2 (speech to speech)", TTS: false, MaxChars: 10000},
		},
		Subscription: Subscription{Tier: "creator", CharacterCount: 18000, CharacterLimit: 100000, NextResetUnix: 1798761600, Status: "active"},
		fail:         map[int]Failure{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v2/voices", s.voices)
	mux.HandleFunc("GET /v1/models", s.models)
	mux.HandleFunc("GET /v1/user/subscription", s.subscription)
	mux.HandleFunc("POST /v1/text-to-speech/{voice_id}", s.tts)
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.requests++
		s.mu.Unlock()
		mux.ServeHTTP(w, r)
	}))
	return s
}

// Requests returns how many requests of any kind the fake received.
func (s *Server) Requests() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requests
}

// FailCalls makes the given text-to-speech calls (numbered from 1, retries
// included) answer with a failure instead of audio.
func (s *Server) FailCalls(m map[int]Failure) {
	s.mu.Lock()
	defer s.mu.Unlock()
	maps.Copy(s.fail, m)
}

// Calls returns every text-to-speech request so far.
func (s *Server) Calls() []Call {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.calls)
}

// Issued returns the request IDs issued so far, oldest first.
func (s *Server) Issued() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.issued)
}

// Violations returns every broken rule seen so far.
func (s *Server) Violations() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.violations)
}

// VoiceQueries returns the raw query of every /v2/voices request.
func (s *Server) VoiceQueries() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.voiceQs)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeDetail(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{"detail": map[string]string{"status": code, "message": msg}})
}

func (s *Server) authorized(w http.ResponseWriter, r *http.Request) bool {
	if r.Header.Get("xi-api-key") == s.APIKey && s.APIKey != "" {
		return true
	}
	writeDetail(w, http.StatusUnauthorized, "invalid_api_key", "Invalid API key")
	return false
}

func (s *Server) voices(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.voiceQs = append(s.voiceQs, r.URL.RawQuery)
	s.mu.Unlock()
	if !s.authorized(w, r) {
		return
	}
	q := r.URL.Query()
	size := 10
	if v := q.Get("page_size"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 100 {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"detail": []map[string]any{{"loc": []string{"query", "page_size"}, "msg": "page_size can not exceed 100", "type": "value_error"}}})
			return
		}
		size = n
	}
	if s.PageCap > 0 && size > s.PageCap {
		size = s.PageCap
	}
	start := 0
	if tok := q.Get("next_page_token"); tok != "" {
		n, err := strconv.Atoi(strings.TrimPrefix(tok, "page-after-"))
		if err != nil || !strings.HasPrefix(tok, "page-after-") || n < 0 || n > len(s.Voices) {
			writeDetail(w, http.StatusBadRequest, "invalid_page_token", "bad next_page_token")
			return
		}
		start = n
	}
	end := min(start+size, len(s.Voices))
	page := []map[string]any{}
	for _, v := range s.Voices[start:end] {
		labels := v.Labels
		if labels == nil {
			labels = map[string]string{}
		}
		var desc, preview any
		if v.Description != "" {
			desc = v.Description
		}
		if v.PreviewURL != "" {
			preview = v.PreviewURL
		}
		page = append(page, map[string]any{
			"voice_id": v.ID, "name": v.Name, "category": v.Category, "labels": labels,
			"description": desc, "preview_url": preview,
			// Fields the client ignores.
			"samples": nil, "settings": map[string]any{"stability": 0.5}, "is_owner": v.Category != "premade",
		})
	}
	resp := map[string]any{"voices": page, "has_more": end < len(s.Voices), "next_page_token": nil}
	if end < len(s.Voices) {
		resp["next_page_token"] = fmt.Sprintf("page-after-%d", end)
	}
	if q.Get("include_total_count") != "false" {
		resp["total_count"] = len(s.Voices)
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) models(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(w, r) {
		return
	}
	out := []map[string]any{}
	for _, m := range s.Models {
		langs := []map[string]string{}
		for _, l := range m.Languages {
			langs = append(langs, map[string]string{"language_id": l, "name": strings.ToUpper(l)})
		}
		mm := map[string]any{
			"model_id": m.ID, "name": m.Name, "can_do_text_to_speech": m.TTS, "languages": langs,
			"description": m.Name + " (fake)", "can_use_style": true, "token_cost_factor": 1.0,
			"model_rates": map[string]any{"character_cost_multiplier": 1.0},
		}
		if m.MaxChars > 0 {
			mm["maximum_text_length_per_request"] = m.MaxChars
		}
		if m.DeprecatedMaxChars > 0 {
			mm["max_characters_request_subscribed_user"] = m.DeprecatedMaxChars
			mm["max_characters_request_free_user"] = m.DeprecatedMaxChars / 4
		}
		out = append(out, mm)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) subscription(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(w, r) {
		return
	}
	if s.NoUserRead {
		writeDetail(w, http.StatusUnauthorized, "missing_permissions", "The API key you used is missing the permission user_read to execute this operation.")
		return
	}
	sub := s.Subscription
	var reset any
	if sub.NextResetUnix != 0 {
		reset = sub.NextResetUnix
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"tier": sub.Tier, "character_count": sub.CharacterCount, "character_limit": sub.CharacterLimit,
		"next_character_count_reset_unix": reset, "status": sub.Status, "can_extend_character_limit": sub.CanExtend,
		"voice_limit": 30, "currency": "usd", "open_invoices": []any{}, "has_open_invoices": false,
	})
}

func (s *Server) model(id string) (Model, bool) {
	for _, m := range s.Models {
		if m.ID == id {
			return m, true
		}
	}
	return Model{}, false
}

func (s *Server) hasVoice(id string) bool {
	for _, v := range s.Voices {
		if v.ID == id {
			return true
		}
	}
	return false
}

// tts handles POST /v1/text-to-speech/{voice_id}.
func (s *Server) tts(w http.ResponseWriter, r *http.Request) {
	c := Call{
		VoiceID:      r.PathValue("voice_id"),
		OutputFormat: r.URL.Query().Get("output_format"),
		APIKeyOK:     s.APIKey != "" && r.Header.Get("xi-api-key") == s.APIKey,
		Accept:       r.Header.Get("Accept"),
		ContentType:  r.Header.Get("Content-Type"),
		UserAgent:    r.Header.Get("User-Agent"),
	}
	var raw map[string]json.RawMessage
	decodeErr := json.NewDecoder(r.Body).Decode(&raw)
	str := func(k string) (string, bool) {
		v, ok := raw[k]
		if !ok || string(v) == "null" {
			return "", false
		}
		var out string
		if err := json.Unmarshal(v, &out); err != nil {
			return "", false
		}
		return out, true
	}
	c.Text, _ = str("text")
	c.ModelID, _ = str("model_id")
	c.LanguageCode, c.HasLanguageCode = str("language_code")
	if v, ok := raw["previous_request_ids"]; ok && string(v) != "null" {
		c.HasPreviousRequestIDs = true
		if err := json.Unmarshal(v, &c.PreviousRequestIDs); err != nil {
			decodeErr = fmt.Errorf("previous_request_ids: %w", err)
		}
	}

	s.mu.Lock()
	n := len(s.calls) + 1
	var bad []string
	model := c.ModelID
	if model == "" {
		model = "eleven_multilingual_v2" // the API's default
	}
	m, known := s.model(model)
	switch {
	case !c.APIKeyOK:
	case decodeErr != nil:
		bad = append(bad, "body is not valid JSON: "+decodeErr.Error())
	case c.Text == "":
		bad = append(bad, "text is empty")
	case !known || !m.TTS:
		bad = append(bad, fmt.Sprintf("model %q cannot do text-to-speech", model))
	}
	if c.APIKeyOK && known && m.MaxChars > 0 && utf8.RuneCountInString(c.Text) > m.MaxChars {
		bad = append(bad, fmt.Sprintf("text is %d characters, over %s's limit of %d", utf8.RuneCountInString(c.Text), model, m.MaxChars))
	}
	if c.APIKeyOK && !strings.HasPrefix(c.OutputFormat, "mp3_") {
		bad = append(bad, fmt.Sprintf("output_format %q is not MP3", c.OutputFormat))
	}
	if c.APIKeyOK && c.HasLanguageCode && model == "eleven_multilingual_v2" {
		bad = append(bad, "language_code sent to eleven_multilingual_v2, which does not support it")
	}
	if c.APIKeyOK {
		bad = append(bad, s.checkStitching(model, c)...)
	}
	for _, v := range bad {
		s.violations = append(s.violations, fmt.Sprintf("call %d: %s", n, v))
	}
	f, failing := s.fail[n]
	s.calls = append(s.calls, c)
	s.mu.Unlock()

	status, reqID, frames := s.answerTTS(w, r, c, bad, f, failing)

	s.mu.Lock()
	s.calls[n-1].Status, s.calls[n-1].RequestID, s.calls[n-1].Frames = status, reqID, frames
	s.mu.Unlock()
}

// checkStitching returns the stitching rules c breaks. Call with s.mu held.
func (s *Server) checkStitching(model string, c Call) []string {
	ids := c.PreviousRequestIDs
	if model == "eleven_v3" {
		if c.HasPreviousRequestIDs {
			return []string{fmt.Sprintf("previous_request_ids %q sent to eleven_v3, which does not support request stitching", ids)}
		}
		return nil
	}
	if len(ids) == 0 {
		return nil
	}
	var bad []string
	if len(ids) > MaxPreviousRequestIDs {
		bad = append(bad, fmt.Sprintf("previous_request_ids has %d IDs, more than %d", len(ids), MaxPreviousRequestIDs))
	}
	// The IDs must be the most recent ones issued, oldest first, newest last.
	if len(ids) > len(s.issued) || !slices.Equal(ids, s.issued[len(s.issued)-len(ids):]) {
		tail := s.issued[max(0, len(s.issued)-MaxPreviousRequestIDs):]
		bad = append(bad, fmt.Sprintf("previous_request_ids %q are not the latest issued IDs in order, newest last (latest issued: %q)", ids, tail))
	}
	return bad
}

func (s *Server) answerTTS(w http.ResponseWriter, r *http.Request, c Call, bad []string, f Failure, failing bool) (status int, reqID string, frames int) {
	switch {
	case !c.APIKeyOK:
		writeDetail(w, http.StatusUnauthorized, "invalid_api_key", "Invalid API key")
		return http.StatusUnauthorized, "", 0
	case !s.hasVoice(c.VoiceID):
		writeDetail(w, http.StatusNotFound, "voice_not_found", fmt.Sprintf("A voice with voice_id %s was not found.", c.VoiceID))
		return http.StatusNotFound, "", 0
	case len(bad) > 0:
		writeDetail(w, http.StatusBadRequest, "invalid_request", strings.Join(bad, "; "))
		return http.StatusBadRequest, "", 0
	case failing:
		if f.RetryAfter != "" {
			w.Header().Set("Retry-After", f.RetryAfter)
		}
		body := f.Body
		if body == "" {
			body = fmt.Sprintf(`{"detail":{"status":"mock_failure","message":"mock failure %d"}}`, f.Status)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(f.Status)
		_, _ = w.Write([]byte(body))
		return f.Status, "", 0
	}
	if s.Delay > 0 {
		select {
		case <-time.After(s.Delay):
		case <-r.Context().Done():
			return 0, "", 0
		}
	}
	s.mu.Lock()
	reqID = fmt.Sprintf("mockreq%013d", len(s.issued)+1)
	s.issued = append(s.issued, reqID)
	s.mu.Unlock()
	frames = FramesFor(c.Text)
	if !s.OmitRequestID {
		w.Header().Set("request-id", reqID)
	}
	w.Header().Set("character-cost", strconv.Itoa(utf8.RuneCountInString(c.Text)))
	w.Header().Set("Content-Type", "audio/mpeg")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(MP3(frames))
	return http.StatusOK, reqID, frames
}

// FramesFor is the number of audio frames the fake returns for text.
func FramesFor(text string) int { return 2 + utf8.RuneCountInString(text)/20 }

// Frame format of the fake's audio: MPEG-1 Layer III, 128 kbps, 44.1 kHz, mono.
const (
	SampleRate = 44100
	Channels   = 1
	frameLen   = 417 // 144 * 128000 / 44100, no padding
	sideInfo   = 17  // MPEG-1 mono
)

func frame() []byte {
	b := make([]byte, frameLen)
	b[0], b[1], b[2], b[3] = 0xFF, 0xFB, 0x90, 0xC0
	return b
}

// MP3 returns an ID3v2 tag, an Info header frame and n audio frames, the
// shape of an ElevenLabs answer.
func MP3(n int) []byte {
	var out []byte
	out = append(out, "ID3\x04\x00\x00\x00\x00\x00\x0a"...) // ID3v2.4, 10-byte body
	out = append(out, make([]byte, 10)...)
	info := frame()
	copy(info[4+sideInfo:], "Info\x00\x00\x00\x0f")
	out = append(out, info...)
	for range n {
		out = append(out, frame()...)
	}
	return out
}
