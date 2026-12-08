// Package watest is a fake of Meta's WhatsApp Cloud API send endpoint for
// tests: POST /{version}/{phone-number-id}/messages with a template. It
// checks requests the way the real API does where that matters to
// Scriptcast (token, phone number ID, template name, language and
// variable count, the test number's allow list) and records broken rules
// the real API might tolerate but Scriptcast must not break (a "to"
// without a plus sign, a token in the URL, non-template messages).
package watest

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// Template is an approved template in the fake account.
type Template struct {
	Language string
	Params   int // body variables
}

// Message is a template message the fake accepted.
type Message struct {
	ID       string
	To       string
	Template string
	Language string
	Params   []string
}

// Failure is an answer the fake gives instead of serving a request.
type Failure struct {
	Status     int
	Code       int // Meta error code; 0 sends a body without one
	Message    string
	Details    string
	RetryAfter string
	// After accepts the message first, then answers with the failure (an
	// answer lost on the way back).
	After bool
	// Drop closes the connection without an answer (after accepting the
	// message when After is set).
	Drop bool
}

// Server is the fake. Change its exported fields before the first request.
type Server struct {
	*httptest.Server

	Token         string
	PhoneNumberID string
	// Version, when set, is the only Graph API version accepted.
	Version   string
	Templates map[string]Template
	// AllowedRecipients, when not nil, models a test number: only these
	// numbers (E.164) may receive messages (error 131030).
	AllowedRecipients []string
	// NotOnWhatsApp numbers fail with 131026.
	NotOnWhatsApp []string

	mu         sync.Mutex
	seq        int
	requests   int
	failures   []Failure
	messages   []Message
	violations []string
}

// New starts a fake with voiceover_ready (en, 2 variables) and
// hello_world (en_US, none) approved.
func New(token, phoneNumberID string) *Server {
	s := &Server{
		Token:         token,
		PhoneNumberID: phoneNumberID,
		Templates: map[string]Template{
			"voiceover_ready": {Language: "en", Params: 2},
			"hello_world":     {Language: "en_US", Params: 0},
		},
	}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	return s
}

// Env returns the environment override that points the core at the fake.
func (s *Server) Env() map[string]string {
	return map[string]string{"SCRIPTCAST_WHATSAPP_BASE_URL": s.URL}
}

// Fail queues failures; each answers one request, in order.
func (s *Server) Fail(f ...Failure) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failures = append(s.failures, f...)
}

// Messages returns the accepted messages.
func (s *Server) Messages() []Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.messages)
}

// Requests returns how many send requests arrived.
func (s *Server) Requests() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requests
}

// Violations returns every broken rule seen so far.
func (s *Server) Violations() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.violations)
}

func (s *Server) violate(format string, args ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.violations = append(s.violations, fmt.Sprintf(format, args...))
}

var (
	pathRE  = regexp.MustCompile(`^/(v[0-9]+\.[0-9]+)/([^/]+)/messages$`)
	e164RE  = regexp.MustCompile(`^\+[1-9][0-9]{6,14}$`)
	spaceRE = regexp.MustCompile(` {5,}`)
)

type request struct {
	MessagingProduct string `json:"messaging_product"`
	RecipientType    string `json:"recipient_type"`
	To               string `json:"to"`
	Type             string `json:"type"`
	Template         *struct {
		Name     string `json:"name"`
		Language struct {
			Code string `json:"code"`
		} `json:"language"`
		Components []struct {
			Type       string `json:"type"`
			Parameters []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"parameters"`
		} `json:"components"`
	} `json:"template"`
}

func graphError(w http.ResponseWriter, status, code int, message, details string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	e := map[string]any{"message": message, "type": "OAuthException", "fbtrace_id": "AFakeTraceID"}
	if code != 0 {
		e["code"] = code
	}
	if details != "" {
		e["error_data"] = map[string]any{"messaging_product": "whatsapp", "details": details}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"error": e})
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.requests++
	var fail *Failure
	if len(s.failures) > 0 {
		f := s.failures[0]
		s.failures = s.failures[1:]
		fail = &f
	}
	s.mu.Unlock()

	if r.URL.Query().Has("access_token") {
		s.violate("the token was sent in the URL")
	}
	m := pathRE.FindStringSubmatch(r.URL.Path)
	if r.Method != http.MethodPost || m == nil {
		s.violate("unexpected request %s %s", r.Method, r.URL.Path)
		graphError(w, http.StatusBadRequest, 100, "Unsupported request", "")
		return
	}
	if fail != nil && !fail.After {
		s.answer(w, *fail)
		return
	}
	if s.Version != "" && m[1] != s.Version {
		graphError(w, http.StatusBadRequest, 2635, fmt.Sprintf("(#2635) You are calling a deprecated version of the Graph API (%s)", m[1]), "")
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+s.Token {
		graphError(w, http.StatusUnauthorized, 190, "Error validating access token: Session has expired.", "")
		return
	}
	if m[2] != s.PhoneNumberID {
		graphError(w, http.StatusBadRequest, 100, fmt.Sprintf("Unsupported post request. Object with ID '%s' does not exist, cannot be loaded due to missing permissions, or does not support this operation.", m[2]), "")
		return
	}
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		s.violate("Content-Type %q, want application/json", ct)
	}
	var req request
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		s.violate("body is not JSON: %v", err)
		graphError(w, http.StatusBadRequest, 100, "(#100) Invalid parameter", "")
		return
	}
	switch {
	case req.MessagingProduct != "whatsapp":
		s.violate("messaging_product %q, want whatsapp", req.MessagingProduct)
	case req.Type != "template" || req.Template == nil:
		s.violate("type %q: only templates are delivered outside the 24-hour window", req.Type)
	case !e164RE.MatchString(req.To):
		s.violate("to %q is not + and the country code: Meta would prepend the business number's country code", req.To)
	case req.RecipientType != "" && req.RecipientType != "individual":
		s.violate("recipient_type %q", req.RecipientType)
	}
	if req.Template == nil {
		graphError(w, http.StatusBadRequest, 131047, "(#131047) Re-engagement message", "Message failed to send because more than 24 hours have passed since the customer last replied to this number.")
		return
	}
	var params []string
	for _, c := range req.Template.Components {
		if c.Type != "body" {
			s.violate("component type %q, want body", c.Type)
			continue
		}
		for _, p := range c.Parameters {
			if p.Type != "text" {
				s.violate("parameter type %q, want text", p.Type)
			}
			if strings.ContainsAny(p.Text, "\n\t") || spaceRE.MatchString(p.Text) {
				s.violate("parameter %q has a line break, tab or more than 4 spaces in a row", p.Text)
				graphError(w, http.StatusBadRequest, 132018, "(#132018) There was an issue with the parameters in your template.", "Param text cannot have new-line/tab characters or more than 4 consecutive spaces")
				return
			}
			params = append(params, p.Text)
		}
	}
	t, ok := s.Templates[req.Template.Name]
	if !ok || t.Language != req.Template.Language.Code {
		graphError(w, http.StatusNotFound, 132001, "(#132001) Template name does not exist in the translation", fmt.Sprintf("template name (%s) does not exist in %s", req.Template.Name, req.Template.Language.Code))
		return
	}
	if len(params) != t.Params {
		graphError(w, http.StatusBadRequest, 132000, "(#132000) Number of parameters does not match the expected number of params", fmt.Sprintf("body: number of localizable_params (%d) does not match the expected number of params (%d)", len(params), t.Params))
		return
	}
	if s.AllowedRecipients != nil && !slices.Contains(s.AllowedRecipients, req.To) {
		graphError(w, http.StatusBadRequest, 131030, "(#131030) Recipient phone number not in allowed list", "Recipient phone number not in allowed list: Add recipient phone number to recipient list and try again.")
		return
	}
	if slices.Contains(s.NotOnWhatsApp, req.To) {
		graphError(w, http.StatusBadRequest, 131026, "(#131026) Message undeliverable", "Unable to deliver message.")
		return
	}

	s.mu.Lock()
	s.seq++
	msg := Message{ID: fmt.Sprintf("wamid.FAKE%04d", s.seq), To: req.To, Template: req.Template.Name, Language: req.Template.Language.Code, Params: params}
	s.messages = append(s.messages, msg)
	s.mu.Unlock()

	if fail != nil {
		s.answer(w, *fail)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"messaging_product": "whatsapp",
		"contacts":          []any{map[string]any{"input": req.To, "wa_id": strings.TrimPrefix(req.To, "+")}},
		"messages":          []any{map[string]any{"id": msg.ID}},
	})
}

func (s *Server) answer(w http.ResponseWriter, f Failure) {
	if f.Drop {
		if hj, ok := w.(http.Hijacker); ok {
			if c, _, err := hj.Hijack(); err == nil {
				if tc, ok := c.(*net.TCPConn); ok {
					_ = tc.SetLinger(0)
				}
				c.Close()
				return
			}
		}
	}
	if f.RetryAfter != "" {
		w.Header().Set("Retry-After", f.RetryAfter)
	}
	status := f.Status
	if status == 0 {
		status = http.StatusBadRequest
	}
	msg := f.Message
	if msg == "" {
		msg = fmt.Sprintf("(#%d) Fake failure", f.Code)
	}
	graphError(w, status, f.Code, msg, f.Details)
}
