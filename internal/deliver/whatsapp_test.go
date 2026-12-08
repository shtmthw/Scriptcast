package deliver

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shtmthw/scriptcast/internal/config"
	"github.com/shtmthw/scriptcast/internal/deliver/watest"
	"github.com/shtmthw/scriptcast/internal/events"
)

// Obviously fake values.
const (
	waToken   = "EAAfaketokenfortestsonly0000000000"
	waPhoneID = "100000000000001"
)

func defaultCloudSettings() CloudAPISettings {
	d := config.Defaults()
	return CloudAPISettings{PhoneNumberID: waPhoneID, Template: d.WATemplate, Language: d.WATemplateLang, APIVersion: d.WAAPIVersion}
}

// waFake starts the fake and fails the test if it saw a broken rule.
func waFake(t *testing.T) *watest.Server {
	t.Helper()
	srv := watest.New(waToken, waPhoneID)
	srv.Version = config.Defaults().WAAPIVersion
	t.Cleanup(func() {
		srv.Close()
		if v := srv.Violations(); len(v) > 0 && !t.Failed() {
			t.Errorf("the fake saw broken rules:\n%s", strings.Join(v, "\n"))
		}
	})
	return srv
}

type sleepRecorder struct {
	mu    sync.Mutex
	waits []time.Duration
}

func (s *sleepRecorder) sleep(ctx context.Context, d time.Duration) error {
	s.mu.Lock()
	s.waits = append(s.waits, d)
	s.mu.Unlock()
	return ctx.Err()
}

func cloudClient(t *testing.T, srv *watest.Server, s CloudAPISettings) (*CloudAPI, *sleepRecorder, *[]string) {
	t.Helper()
	c, err := NewCloudAPI(srv.URL, waToken, s)
	if err != nil {
		t.Fatal(err)
	}
	rec := &sleepRecorder{}
	c.sleep = rec.sleep
	var logs []string
	c.Log = func(s string) { logs = append(logs, s) }
	return c, rec, &logs
}

func phone(t *testing.T, s string) Phone {
	t.Helper()
	p, err := NormalizePhone(s, "880")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCloudAPISendsTheTemplate(t *testing.T) {
	srv := waFake(t)
	c, _, _ := cloudClient(t, srv, defaultCloudSettings())
	title := "Agentic AI Ep 3 -  Tool\tCalling\n(পর্ব ৩)"
	link := "https://drive.google.com/drive/folders/abc123"
	sent, err := c.SendTemplate(context.Background(), phone(t, "01712345678"), title, link)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(sent.MessageID, "wamid.") || sent.WAID != "8801712345678" {
		t.Errorf("sent = %+v", sent)
	}
	msgs := srv.Messages()
	if len(msgs) != 1 {
		t.Fatalf("messages = %+v", msgs)
	}
	m := msgs[0]
	if m.To != "+8801712345678" || m.Template != "voiceover_ready" || m.Language != "en" {
		t.Errorf("message = %+v", m)
	}
	// Line breaks, tabs and runs of spaces are not allowed in variables.
	if !slices.Equal(m.Params, []string{"Agentic AI Ep 3 - Tool Calling (পর্ব ৩)", link}) {
		t.Errorf("params = %q", m.Params)
	}
}

func TestCloudAPIRequestShape(t *testing.T) {
	c, err := NewCloudAPI("https://graph.example.test", waToken, defaultCloudSettings())
	if err != nil {
		t.Fatal(err)
	}
	r := c.request(Phone{E164: "+8801712345678"}, "T", "L")
	if r.MessagingProduct != "whatsapp" || r.RecipientType != "individual" || r.To != "+8801712345678" || r.Type != "template" ||
		r.Template.Name != "voiceover_ready" || r.Template.Language.Code != "en" || len(r.Template.Components) != 1 ||
		r.Template.Components[0].Type != "body" || len(r.Template.Components[0].Parameters) != 2 {
		t.Errorf("request = %+v", r)
	}
}

func TestCloudAPIHelloWorldHasNoParameters(t *testing.T) {
	srv := waFake(t)
	s := defaultCloudSettings()
	s.Template, s.Language = HelloWorldTemplate, "en_US"
	c, _, _ := cloudClient(t, srv, s)
	if _, err := c.SendTemplate(context.Background(), phone(t, "+8801712345678"), "T", "L"); err != nil {
		t.Fatal(err)
	}
	if m := srv.Messages(); len(m) != 1 || m[0].Template != "hello_world" || len(m[0].Params) != 0 {
		t.Errorf("messages = %+v", m)
	}
}

func TestCloudAPIErrorCodes(t *testing.T) {
	cases := []struct {
		name     string
		setup    func(*watest.Server, *CloudAPISettings, *string)
		code     string
		metaCode int
		msgHas   string
	}{
		{"expired token", func(_ *watest.Server, _ *CloudAPISettings, tok *string) { *tok = "EAAexpiredtokenexpiredtoken00000" },
			events.CodeWhatsAppAuth, 190, "token was refused"},
		{"wrong phone number ID", func(_ *watest.Server, s *CloudAPISettings, _ *string) { s.PhoneNumberID = "999" },
			events.CodeWhatsAppAuth, 100, "phone number ID"},
		{"unknown template", func(_ *watest.Server, s *CloudAPISettings, _ *string) { s.Template = "voiceover_redy" },
			events.CodeWhatsAppTemplate, 132001, `no approved template "voiceover_redy" in language "en"`},
		{"wrong language", func(_ *watest.Server, s *CloudAPISettings, _ *string) { s.Language = "en_US" },
			events.CodeWhatsAppTemplate, 132001, "language"},
		{"wrong variable count", func(srv *watest.Server, _ *CloudAPISettings, _ *string) {
			srv.Templates["voiceover_ready"] = watest.Template{Language: "en", Params: 1}
		}, events.CodeWhatsAppTemplate, 132000, "2 variables"},
		{"not on the test number's list", func(srv *watest.Server, _ *CloudAPISettings, _ *string) {
			srv.AllowedRecipients = []string{"+15555550100"}
		}, "", 131030, "allowed recipients"},
		{"not on WhatsApp", func(srv *watest.Server, _ *CloudAPISettings, _ *string) {
			srv.NotOnWhatsApp = []string{"+8801712345678"}
		}, "", 131026, "may not be on WhatsApp"},
		{"permission", func(srv *watest.Server, _ *CloudAPISettings, _ *string) {
			srv.Fail(watest.Failure{Status: http.StatusForbidden, Code: 10, Message: "(#10) Application does not have permission for this action"})
		}, events.CodeWhatsAppAuth, 10, "whatsapp_business_messaging"},
		{"same number", func(srv *watest.Server, _ *CloudAPISettings, _ *string) {
			srv.Fail(watest.Failure{Code: 131021, Message: "(#131021) Recipient cannot be sender"})
		}, events.CodePhoneInvalid, 131021, "own number"},
		{"paused template", func(srv *watest.Server, _ *CloudAPISettings, _ *string) {
			srv.Fail(watest.Failure{Code: 132015, Message: "(#132015) Template is paused"})
		}, events.CodeWhatsAppTemplate, 132015, "paused"},
		{"payment", func(srv *watest.Server, _ *CloudAPISettings, _ *string) {
			srv.Fail(watest.Failure{Code: 131042, Message: "(#131042) Business eligibility payment issue"})
		}, "", 131042, "payment"},
		{"no code, 401", func(srv *watest.Server, _ *CloudAPISettings, _ *string) {
			srv.Fail(watest.Failure{Status: http.StatusUnauthorized, Message: "Invalid OAuth access token"})
		}, events.CodeWhatsAppAuth, 0, "token was refused"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := waFake(t)
			s := defaultCloudSettings()
			tok := waToken
			tc.setup(srv, &s, &tok)
			c, err := NewCloudAPI(srv.URL, tok, s)
			if err != nil {
				t.Fatal(err)
			}
			c.sleep = (&sleepRecorder{}).sleep
			_, err = c.SendTemplate(context.Background(), phone(t, "+8801712345678"), "T", "https://drive.google.com/drive/folders/x")
			var we *WhatsAppError
			if !errors.As(err, &we) {
				t.Fatalf("err = %v", err)
			}
			if we.Code() != tc.code || we.MetaCode != tc.metaCode {
				t.Errorf("code %q meta %d; want %q %d (%v)", we.Code(), we.MetaCode, tc.code, tc.metaCode, err)
			}
			if !strings.Contains(err.Error(), tc.msgHas) {
				t.Errorf("message %q, want %q", err, tc.msgHas)
			}
			if strings.Contains(err.Error(), tok) || strings.Contains(err.Error(), waToken) {
				t.Errorf("message shows the token: %q", err)
			}
			if srv.Requests() != 1 {
				t.Errorf("%d requests, want 1 (no retry)", srv.Requests())
			}
		})
	}
}

func TestCloudAPIRetriesRateLimitsOnly(t *testing.T) {
	srv := waFake(t)
	c, rec, logs := cloudClient(t, srv, defaultCloudSettings())
	srv.Fail(
		watest.Failure{Code: 130429, Message: "(#130429) Rate limit hit"},
		watest.Failure{Status: http.StatusTooManyRequests, RetryAfter: "7"},
		watest.Failure{Code: 131056, Message: "(#131056) (Business Account, Consumer Account) pair rate limit hit"},
	)
	sent, err := c.SendTemplate(context.Background(), phone(t, "+8801712345678"), "T", "L")
	if err != nil {
		t.Fatal(err)
	}
	if sent.MessageID == "" || srv.Requests() != 4 || len(srv.Messages()) != 1 {
		t.Errorf("sent %+v after %d requests, %d messages", sent, srv.Requests(), len(srv.Messages()))
	}
	if want := []time.Duration{2 * time.Second, 7 * time.Second, 8 * time.Second}; !slices.Equal(rec.waits, want) {
		t.Errorf("waits = %v, want %v", rec.waits, want)
	}
	if len(*logs) != 3 || !strings.Contains((*logs)[0], "busy") {
		t.Errorf("logs = %q", *logs)
	}

	// Gives up after 3 retries.
	srv2 := waFake(t)
	c2, _, _ := cloudClient(t, srv2, defaultCloudSettings())
	for range 5 {
		srv2.Fail(watest.Failure{Code: 80007, Message: "(#80007) Rate limit issues"})
	}
	_, err = c2.SendTemplate(context.Background(), phone(t, "+8801712345678"), "T", "L")
	if err == nil || !strings.Contains(err.Error(), "after 4 attempts") || srv2.Requests() != 4 {
		t.Errorf("err = %v after %d requests", err, srv2.Requests())
	}
}

// A send whose answer is lost may have gone out: retrying could message
// the person twice.
func TestCloudAPIDoesNotRetryUnclearFailures(t *testing.T) {
	for _, f := range []watest.Failure{
		{After: true, Status: http.StatusInternalServerError, Code: 1, Message: "An unknown error occurred"},
		{After: true, Status: http.StatusBadGateway},
		{After: true, Drop: true},
		{Drop: true},
	} {
		srv := waFake(t)
		c, _, _ := cloudClient(t, srv, defaultCloudSettings())
		srv.Fail(f)
		_, err := c.SendTemplate(context.Background(), phone(t, "+8801712345678"), "T", "L")
		if err == nil || srv.Requests() != 1 {
			t.Errorf("%+v: err %v after %d requests", f, err, srv.Requests())
			continue
		}
		if !strings.Contains(err.Error(), "may or may not have been sent") {
			t.Errorf("%+v: message %q", f, err)
		}
		if strings.Contains(err.Error(), waToken) || strings.Contains(err.Error(), srv.URL) {
			t.Errorf("message shows the token or URL: %q", err)
		}
	}
}

func TestCloudAPIUnreachableSaysNothingWasSent(t *testing.T) {
	srv := waFake(t)
	base := srv.URL
	srv.Close() // nothing listens there any more
	c, err := NewCloudAPI(base, waToken, defaultCloudSettings())
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.SendTemplate(context.Background(), phone(t, "+8801712345678"), "T", "L")
	var we *WhatsAppError
	if !errors.As(err, &we) || !we.NotSent || !strings.Contains(err.Error(), "Nothing was sent") || strings.Contains(err.Error(), base) {
		t.Errorf("err = %v", err)
	}
}

func TestCloudAPIRedactsTheToken(t *testing.T) {
	srv := waFake(t)
	c, _, _ := cloudClient(t, srv, defaultCloudSettings())
	srv.Fail(watest.Failure{Code: 100, Message: "(#100) Invalid parameter: token " + waToken + " and EAAanotheraccesstoken12345678 here"})
	_, err := c.SendTemplate(context.Background(), phone(t, "+8801712345678"), "T", "L")
	if err == nil || strings.Contains(err.Error(), waToken) || strings.Contains(err.Error(), "EAAanother") || !strings.Contains(err.Error(), "[redacted]") {
		t.Errorf("err = %v", err)
	}
}

// The stored token is removed even when it does not look like a Meta token.
func TestCloudAPIRedactsTheStoredToken(t *testing.T) {
	const odd = "odd-shaped-test-token-0001"
	srv := watest.New(odd, waPhoneID)
	defer srv.Close()
	c, err := NewCloudAPI(srv.URL, odd, defaultCloudSettings())
	if err != nil {
		t.Fatal(err)
	}
	c.sleep = (&sleepRecorder{}).sleep
	srv.Fail(watest.Failure{Code: 100, Message: "(#100) Invalid parameter near " + odd})
	_, err = c.SendTemplate(context.Background(), phone(t, "+8801712345678"), "T", "L")
	if err == nil || strings.Contains(err.Error(), odd) || !strings.Contains(err.Error(), "[redacted]") {
		t.Errorf("err = %v", err)
	}
}

func TestCloudAPICancelDuringBackoff(t *testing.T) {
	srv := waFake(t)
	c, err := NewCloudAPI(srv.URL, waToken, defaultCloudSettings())
	if err != nil {
		t.Fatal(err)
	}
	srv.Fail(watest.Failure{Code: 130429, RetryAfter: "60"})
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	start := time.Now()
	_, err = c.SendTemplate(ctx, phone(t, "+8801712345678"), "T", "L")
	if !errors.Is(err, context.Canceled) || time.Since(start) > 2*time.Second {
		t.Errorf("err = %v after %s", err, time.Since(start))
	}
}

func TestNewCloudAPIChecksSetup(t *testing.T) {
	good := defaultCloudSettings()
	cases := []struct {
		base, token string
		mod         func(*CloudAPISettings)
		has         string
	}{
		{"https://graph.facebook.com", "", nil, "No WhatsApp token"},
		{"https://graph.facebook.com", "EAA token with spaces", nil, "spaces"},
		{"https://graph.facebook.com", waToken, func(s *CloudAPISettings) { s.PhoneNumberID = "" }, "phone number ID is not set"},
		{"https://graph.facebook.com", waToken, func(s *CloudAPISettings) { s.PhoneNumberID = "12a" }, "digits only"},
		{"https://graph.facebook.com", waToken, func(s *CloudAPISettings) { s.Template = "Bad Name" }, "template name"},
		{"https://graph.facebook.com", waToken, func(s *CloudAPISettings) { s.Language = "english" }, "language"},
		{"https://graph.facebook.com", waToken, func(s *CloudAPISettings) { s.APIVersion = "26" }, "v26.0"},
	}
	for _, tc := range cases {
		s := good
		if tc.mod != nil {
			tc.mod(&s)
		}
		_, err := NewCloudAPI(tc.base, tc.token, s)
		var se *SetupError
		if !errors.As(err, &se) || se.Code != events.CodeWhatsAppAuth || !strings.Contains(err.Error(), tc.has) {
			t.Errorf("%+v: err = %v", tc, err)
		}
	}
	for _, base := range []string{"http://graph.facebook.com", "ftp://x", "https://user:pw@graph.facebook.com", "https://graph.facebook.com/?x=1", "not a url"} {
		if _, err := NewCloudAPI(base, waToken, good); err == nil || !strings.Contains(err.Error(), WhatsAppBaseURLEnv) {
			t.Errorf("base %q: err = %v", base, err)
		}
	}
	for _, base := range []string{"https://graph.facebook.com/", "http://127.0.0.1:1234", "http://[::1]:80", "http://localhost:9"} {
		if _, err := NewCloudAPI(base, waToken, good); err != nil {
			t.Errorf("base %q: %v", base, err)
		}
	}
}

func TestCloudAPIDoesNotFollowRedirects(t *testing.T) {
	var hits atomic.Int32
	target := waFake(t)
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Redirect(w, r, target.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(redir.Close)
	c, err := NewCloudAPI(redir.URL, waToken, defaultCloudSettings())
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.SendTemplate(context.Background(), phone(t, "+8801712345678"), "T", "L")
	if err == nil || target.Requests() != 0 || hits.Load() != 1 {
		t.Errorf("err %v, target saw %d requests", err, target.Requests())
	}
}
