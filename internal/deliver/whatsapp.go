package deliver

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/shtmthw/scriptcast/internal/buildinfo"
	"github.com/shtmthw/scriptcast/internal/events"
)

// WhatsApp Cloud API address. Tests point the override at a fake.
const (
	WhatsAppBaseURLEnv     = "SCRIPTCAST_WHATSAPP_BASE_URL"
	DefaultWhatsAppBaseURL = "https://graph.facebook.com"
)

// WhatsAppBaseURLFromEnv returns the override or the default.
func WhatsAppBaseURLFromEnv() string {
	if v := strings.TrimSpace(os.Getenv(WhatsAppBaseURLEnv)); v != "" {
		return v
	}
	return DefaultWhatsAppBaseURL
}

// HelloWorldTemplate is the sample template every WhatsApp Business
// account gets, including Meta's test numbers. It has no variables, so it
// is sent without parameters; use it (language en_US) to check the token,
// number and delivery before your own template is approved.
const HelloWorldTemplate = "hello_world"

// CloudAPISettings are the Cloud API settings from the config file.
type CloudAPISettings struct {
	PhoneNumberID string // wa_phone_number_id
	Template      string // wa_template
	Language      string // wa_template_lang
	APIVersion    string // wa_api_version, such as v26.0
}

// CloudAPI sends template messages through Meta's WhatsApp Cloud API. It
// always sends a template: outside the 24-hour customer service window
// nothing else is delivered.
type CloudAPI struct {
	baseURL string
	token   string
	s       CloudAPISettings

	HTTP *http.Client
	// MaxRetries is how often a rate-limited send is retried.
	MaxRetries int
	// Log receives progress lines (retries).
	Log func(string)

	sleep func(context.Context, time.Duration) error
	red   redactor
}

// Default retry policy: rate limits only, waits of 2, 4 and 8 s unless the
// answer asks for longer (capped).
const (
	waMaxRetries   = 3
	waMaxRetryWait = time.Minute
	waTimeout      = time.Minute // per attempt
	maxWAResponse  = 1 << 20
)

var (
	phoneNumberIDRE = regexp.MustCompile(`^[0-9]+$`)
	templateRE      = regexp.MustCompile(`^[a-z0-9_]+$`)
	langRE          = regexp.MustCompile(`^[a-z]{2,3}(_[A-Za-z]{2,4})?$`)
	versionRE       = regexp.MustCompile(`^v[0-9]+\.[0-9]+$`)
)

// SetupError is missing or invalid WhatsApp or SMTP setup, fixed in
// Settings. Code is whatsapp_auth or smtp_auth, the buttons that open the
// right Settings tab.
type SetupError struct {
	Code    string
	Message string
}

func (e *SetupError) Error() string { return e.Message }

// NewCloudAPI checks the settings and the token. baseURL must be https
// (plain http only to a loopback address, for tests).
func NewCloudAPI(baseURL, token string, s CloudAPISettings) (*CloudAPI, error) {
	setup := func(msg string) error { return &SetupError{Code: events.CodeWhatsAppAuth, Message: msg} }
	base, err := checkBaseURL(baseURL)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", WhatsAppBaseURLEnv, err)
	}
	token = strings.TrimSpace(token)
	switch {
	case token == "":
		return nil, setup("No WhatsApp token is set. Paste a permanent System User token in Settings, WhatsApp")
	case strings.ContainsFunc(token, func(r rune) bool { return r <= ' ' || r == 0x7f || r >= utf8.RuneSelf }):
		return nil, setup("The WhatsApp token contains spaces or other characters a token never has; paste it again in Settings, WhatsApp")
	case s.PhoneNumberID == "":
		return nil, setup("The WhatsApp phone number ID is not set. Copy it from WhatsApp Manager (API Setup) into Settings, WhatsApp")
	case !phoneNumberIDRE.MatchString(s.PhoneNumberID):
		return nil, setup("The WhatsApp phone number ID must be digits only; copy it from WhatsApp Manager (API Setup)")
	case !templateRE.MatchString(s.Template):
		return nil, setup("The WhatsApp template name must be lower case letters, digits and underscores")
	case !langRE.MatchString(s.Language):
		return nil, setup("The WhatsApp template language must be a code such as en or en_US")
	case !versionRE.MatchString(s.APIVersion):
		return nil, setup("The Graph API version must look like v26.0")
	}
	c := &CloudAPI{baseURL: base, token: token, s: s, MaxRetries: waMaxRetries, sleep: sleepCtx}
	c.red.add(token)
	return c, nil
}

// Sent is a message the Cloud API accepted. Acceptance is not delivery:
// Meta reports delivery later, through webhooks Scriptcast does not run.
type Sent struct {
	MessageID string // wamid...
	WAID      string // the recipient's WhatsApp ID, as Meta resolved the number
	// Status is Meta's pacing status, set only for paced templates.
	Status string
}

// SendTemplate sends the configured template to p with the title and the
// folder link as the body's {{1}} and {{2}}.
func (c *CloudAPI) SendTemplate(ctx context.Context, p Phone, title, link string) (*Sent, error) {
	body, err := json.Marshal(c.request(p, title, link))
	if err != nil {
		return nil, err
	}
	endpoint := c.baseURL + "/" + c.s.APIVersion + "/" + url.PathEscape(c.s.PhoneNumberID) + "/messages"
	for attempt := 1; ; attempt++ {
		status, header, resp, err := c.post(ctx, endpoint, body)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			// Unless the connection was never made, the request may have
			// reached Meta, so a retry could send twice.
			var oe *net.OpError
			notSent := errors.As(err, &oe) && oe.Op == "dial"
			return nil, &WhatsAppError{To: p.E164, Network: c.red.redact(netReason(err)), NotSent: notSent}
		}
		if status >= 200 && status < 300 {
			return c.sent(p, resp)
		}
		werr := c.apiError(p, status, resp)
		if werr.retryable() && attempt <= c.MaxRetries {
			wait := retryWait(header.Get("Retry-After"), attempt)
			c.logf("WhatsApp is busy (%s); trying %s again in %s (attempt %d of %d)", werr.short(), p.E164, wait, attempt+1, c.MaxRetries+1)
			if err := c.sleep(ctx, wait); err != nil {
				return nil, err
			}
			continue
		}
		werr.Attempts = attempt
		return nil, werr
	}
}

type waRequest struct {
	MessagingProduct string     `json:"messaging_product"`
	RecipientType    string     `json:"recipient_type"`
	To               string     `json:"to"`
	Type             string     `json:"type"`
	Template         waTemplate `json:"template"`
}

type waTemplate struct {
	Name       string        `json:"name"`
	Language   waLanguage    `json:"language"`
	Components []waComponent `json:"components,omitempty"`
}

type waLanguage struct {
	Code string `json:"code"`
}

type waComponent struct {
	Type       string        `json:"type"`
	Parameters []waParameter `json:"parameters"`
}

type waParameter struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

func (c *CloudAPI) request(p Phone, title, link string) waRequest {
	r := waRequest{
		MessagingProduct: "whatsapp",
		RecipientType:    "individual",
		To:               p.E164,
		Type:             "template",
		Template:         waTemplate{Name: c.s.Template, Language: waLanguage{Code: c.s.Language}},
	}
	if c.s.Template != HelloWorldTemplate {
		r.Template.Components = []waComponent{{Type: "body", Parameters: []waParameter{
			{Type: "text", Text: templateText(title)},
			{Type: "text", Text: templateText(link)},
		}}}
	}
	return r
}

// templateText makes a template variable Meta accepts: no line breaks,
// tabs or runs of spaces.
func templateText(s string) string { return strings.Join(strings.Fields(s), " ") }

func (c *CloudAPI) post(ctx context.Context, endpoint string, body []byte) (int, http.Header, []byte, error) {
	actx, cancel := context.WithTimeout(ctx, waTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(actx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, nil, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "scriptcast/"+buildinfo.Version)
	hc := c.HTTP
	if hc == nil {
		hc = newHTTPClient()
	}
	resp, err := hc.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxWAResponse))
	if err != nil {
		return 0, nil, nil, err
	}
	return resp.StatusCode, resp.Header, b, nil
}

func (c *CloudAPI) sent(p Phone, body []byte) (*Sent, error) {
	var r struct {
		Contacts []struct {
			Input string `json:"input"`
			WAID  string `json:"wa_id"`
		} `json:"contacts"`
		Messages []struct {
			ID            string `json:"id"`
			MessageStatus string `json:"message_status"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &r); err != nil || len(r.Messages) == 0 || r.Messages[0].ID == "" {
		return nil, &WhatsAppError{To: p.E164, Unreadable: true}
	}
	s := &Sent{MessageID: r.Messages[0].ID, Status: r.Messages[0].MessageStatus}
	if len(r.Contacts) > 0 {
		s.WAID = r.Contacts[0].WAID
	}
	return s, nil
}

func (c *CloudAPI) apiError(p Phone, status int, body []byte) *WhatsAppError {
	e := &WhatsAppError{To: p.E164, HTTPStatus: status, Template: c.s.Template, Language: c.s.Language}
	var eb struct {
		Error struct {
			Message   string `json:"message"`
			Type      string `json:"type"`
			Code      *int   `json:"code"`
			ErrorData struct {
				Details string `json:"details"`
			} `json:"error_data"`
			FBTraceID string `json:"fbtrace_id"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &eb) == nil && (eb.Error.Code != nil || eb.Error.Message != "") {
		if eb.Error.Code != nil {
			e.MetaCode, e.hasCode = *eb.Error.Code, true
		}
		e.Upstream = shorten(c.red.redact(eb.Error.Message))
		e.Details = shorten(c.red.redact(eb.Error.ErrorData.Details))
		e.TraceID = shorten(eb.Error.FBTraceID)
	} else if status < 500 {
		e.Upstream = shorten(c.red.redact(string(body)))
	}
	return e
}

func (c *CloudAPI) logf(format string, args ...any) {
	if c.Log != nil {
		c.Log(c.red.redact(fmt.Sprintf(format, args...)))
	}
}

// WhatsAppError is a failed Cloud API send.
type WhatsAppError struct {
	To         string
	HTTPStatus int
	MetaCode   int    // error.code; build on this, not on HTTP status
	Upstream   string // error.message, such as "(#131026) Message undeliverable"
	Details    string // error.error_data.details
	TraceID    string // fbtrace_id, for Meta support
	Template   string
	Language   string
	Attempts   int
	Network    string // set when no answer came back
	NotSent    bool   // the connection was never made, so nothing was sent
	Unreadable bool   // a 2xx answer without a message ID
	hasCode    bool   // the answer was a Graph error body (code 0 is a real code)
}

// Meta error codes, from the Cloud API error code reference (checked
// Dec 8, 2026), except 131030 (test-number allow list), which is from
// memory.
func (e *WhatsAppError) retryable() bool {
	switch e.MetaCode {
	case 4, 80007, 130429, 131000, 131056:
		return true
	}
	return !e.hasCode && e.HTTPStatus == http.StatusTooManyRequests
}

func (e *WhatsAppError) templateProblem() bool {
	switch e.MetaCode {
	case 132000, 132001, 132005, 132007, 132012, 132015, 132016:
		return true
	}
	return false
}

func (e *WhatsAppError) authProblem() bool {
	if !e.hasCode {
		return e.HTTPStatus == http.StatusUnauthorized || e.HTTPStatus == http.StatusForbidden
	}
	switch e.MetaCode {
	case 0, 3, 10, 33, 190, 131005, 131045, 133010:
		return true
	case 100:
		// "Object with ID '...' does not exist": a wrong phone number ID.
		return strings.Contains(strings.ToLower(e.Upstream), "does not exist")
	}
	return e.MetaCode >= 200 && e.MetaCode <= 299
}

// Code returns the GUI error code.
func (e *WhatsAppError) Code() string {
	switch {
	case e.Network != "" || e.Unreadable:
		return ""
	case e.templateProblem():
		return events.CodeWhatsAppTemplate
	case e.authProblem():
		return events.CodeWhatsAppAuth
	case e.MetaCode == 131021:
		return events.CodePhoneInvalid
	}
	return ""
}

func (e *WhatsAppError) short() string {
	if e.hasCode {
		return fmt.Sprintf("error %d", e.MetaCode)
	}
	return fmt.Sprintf("HTTP %d", e.HTTPStatus)
}

func (e *WhatsAppError) Error() string {
	if e.Network != "" && e.NotSent {
		return fmt.Sprintf("Cannot reach WhatsApp to send to %s (%s); check the internet connection. Nothing was sent", e.To, e.Network)
	}
	if e.Network != "" {
		return fmt.Sprintf("Lost the connection to WhatsApp while sending to %s (%s). The message may or may not have been sent", e.To, e.Network)
	}
	if e.Unreadable {
		return fmt.Sprintf("WhatsApp accepted the message to %s but its answer had no message ID", e.To)
	}
	var msg string
	switch {
	case e.hasCode && e.MetaCode == 190, !e.hasCode && e.HTTPStatus == http.StatusUnauthorized:
		msg = "The WhatsApp token was refused (expired or revoked). Paste a permanent System User token in Settings, WhatsApp"
	case e.hasCode && e.MetaCode == 0, !e.hasCode && e.authProblem():
		msg = "The WhatsApp token was refused. Paste a permanent System User token in Settings, WhatsApp"
	case e.MetaCode == 100 && e.authProblem(), e.MetaCode == 33:
		msg = "WhatsApp does not know this phone number ID, or the token cannot use it. Check the phone number ID in Settings, WhatsApp"
	case e.MetaCode == 131045 || e.MetaCode == 133010:
		msg = "The business phone number is not registered with the WhatsApp Cloud API. Register it in WhatsApp Manager, then try again"
	case e.authProblem():
		msg = "The WhatsApp token lacks permission to send from this number. It needs the whatsapp_business_messaging permission; check the System User in Business settings"
	case e.MetaCode == 132001:
		msg = fmt.Sprintf("WhatsApp has no approved template %q in language %q. Check the template name and language in Settings, WhatsApp, and that WhatsApp Manager shows it as approved", e.Template, e.Language)
	case e.MetaCode == 132000:
		msg = fmt.Sprintf("The WhatsApp template %q does not take 2 variables. Scriptcast sends the title as {{1}} and the folder link as {{2}}", e.Template)
	case e.MetaCode == 132015 || e.MetaCode == 132016:
		msg = fmt.Sprintf("The WhatsApp template %q is paused or disabled for low quality. Edit it, or create a new one, in WhatsApp Manager", e.Template)
	case e.templateProblem():
		msg = fmt.Sprintf("WhatsApp refused the template %q", e.Template)
	case e.MetaCode == 131026:
		msg = fmt.Sprintf("WhatsApp could not deliver to %s. The number may not be on WhatsApp, or its owner has not accepted WhatsApp's latest terms", e.To)
	case e.MetaCode == 131030:
		msg = fmt.Sprintf("%s is not on the test number's list of allowed recipients. Add it under API Setup in the Meta App Dashboard", e.To)
	case e.MetaCode == 131021:
		msg = fmt.Sprintf("%s is the business's own number; WhatsApp cannot send a message to itself", e.To)
	case e.MetaCode == 131042:
		msg = "WhatsApp refused to send because of a problem with the business account's payment method. Check it in Business settings"
	case e.MetaCode == 368 || e.MetaCode == 131031:
		msg = "The WhatsApp Business account is restricted or disabled. Check Account Quality in WhatsApp Manager"
	case e.MetaCode == 131049:
		msg = fmt.Sprintf("WhatsApp held back the message to %s to limit how many business messages the person gets. Wait a day before sending again", e.To)
	case e.retryable():
		msg = fmt.Sprintf("WhatsApp is busy (rate limit) and did not send to %s; try again in a few minutes", e.To)
	case e.HTTPStatus >= 500:
		msg = fmt.Sprintf("WhatsApp had a server problem (HTTP %d) while sending to %s. The message may or may not have been sent", e.HTTPStatus, e.To)
	default:
		msg = fmt.Sprintf("WhatsApp refused the message to %s (HTTP %d)", e.To, e.HTTPStatus)
	}
	if e.Attempts > 1 {
		msg += fmt.Sprintf(", after %d attempts", e.Attempts)
	}
	if e.Upstream != "" || e.Details != "" {
		msg += ". WhatsApp said: " + strings.TrimSpace(strings.Join(nonEmpty(e.Upstream, e.Details), ": "))
	}
	if e.TraceID != "" {
		msg += " (fbtrace_id " + e.TraceID + ")"
	}
	return msg
}

func nonEmpty(ss ...string) []string {
	var out []string
	for _, s := range ss {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

// HTTP plumbing.

func newHTTPClient() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			DialContext:           (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
			TLSHandshakeTimeout:   15 * time.Second,
			ResponseHeaderTimeout: time.Minute,
			IdleConnTimeout:       90 * time.Second,
			MaxIdleConns:          2,
			ForceAttemptHTTP2:     true,
		},
		Timeout:       2 * time.Minute,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func checkBaseURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.Opaque != "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", fmt.Errorf("%q is not a web address", raw)
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !isLoopback(u.Hostname()) {
			return "", fmt.Errorf("%q must use https", raw)
		}
	default:
		return "", fmt.Errorf("%q must use https", raw)
	}
	return strings.TrimRight(u.String(), "/"), nil
}

func isLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// netReason is a network error without the "Post <url>:" prefix.
func netReason(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return "no answer in time"
	}
	return err.Error()
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// retryWait is Retry-After in seconds when the answer gives one, else 2,
// 4, 8 s; never above waMaxRetryWait.
func retryWait(retryAfter string, attempt int) time.Duration {
	wait := 2 * time.Second << min(attempt-1, 8)
	if secs, err := strconv.Atoi(strings.TrimSpace(retryAfter)); err == nil && secs > 0 {
		wait = time.Duration(min(secs, int(waMaxRetryWait/time.Second))) * time.Second
	}
	return min(wait, waMaxRetryWait)
}

const maxUpstream = 300 // runes of upstream text kept in messages

func shorten(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > maxUpstream {
		s = string([]rune(s)[:maxUpstream]) + "…"
	}
	return s
}

// redactor removes the token from upstream text, and anything shaped like
// a Meta access token (they start with EAA).
type redactor struct {
	mu   sync.Mutex
	vals []string
}

var metaTokenRE = regexp.MustCompile(`EAA[A-Za-z0-9]{20,}`)

func (r *redactor) add(v string) {
	if len(v) < 4 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.vals = append(r.vals, v)
}

func (r *redactor) redact(s string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, v := range r.vals {
		s = strings.ReplaceAll(s, v, "[redacted]")
	}
	return metaTokenRE.ReplaceAllString(s, "[redacted]")
}
