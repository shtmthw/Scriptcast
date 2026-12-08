package main

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/shtmthw/scriptcast/internal/config"
	"github.com/shtmthw/scriptcast/internal/deliver"
	"github.com/shtmthw/scriptcast/internal/deliver/smtptest"
	"github.com/shtmthw/scriptcast/internal/deliver/watest"
	"github.com/shtmthw/scriptcast/internal/secrets"
)

// Obviously fake values.
const (
	cliWAToken   = "EAAclitestwhatsapptoken000000000001"
	cliWAPhoneID = "100000000000002"
	cliSMTPUser  = "sender@example.com"
	cliSMTPPass  = "fake-cli-smtp-password-01"
)

func (h *harness) saveConfig(mod func(*config.Config)) {
	h.t.Helper()
	cfg := config.Defaults()
	mod(&cfg)
	if err := config.Save(h.configPath(), cfg); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) setSecret(name, value string) {
	h.t.Helper()
	if err := h.mem.Set(context.Background(), name, value); err != nil {
		h.t.Fatal(err)
	}
}

// cloudHarness is set up for WhatsApp Cloud API mode against a fake.
func cloudHarness(t *testing.T) (*harness, *watest.Server) {
	h := newHarness(t)
	srv := watest.New(cliWAToken, cliWAPhoneID)
	srv.Version = config.Defaults().WAAPIVersion
	t.Cleanup(func() {
		srv.Close()
		if v := srv.Violations(); len(v) > 0 && !t.Failed() {
			t.Errorf("the fake saw broken rules:\n%s", strings.Join(v, "\n"))
		}
	})
	for k, v := range srv.Env() {
		t.Setenv(k, v)
	}
	h.saveConfig(func(c *config.Config) {
		c.WhatsAppMode = config.WhatsAppCloudAPI
		c.WAPhoneNumberID = cliWAPhoneID
		c.DefaultCountryCode = "880"
	})
	h.setSecret(secrets.WhatsAppToken, cliWAToken)
	return h, srv
}

func errorEvent(t *testing.T, out string) event {
	t.Helper()
	evs := decodeEvents(t, out)
	lastDone(t, evs, false)
	for _, e := range evs {
		if e.Type == "error" {
			return e
		}
	}
	t.Fatalf("no error event in %q", out)
	return event{}
}

func TestTestWhatsAppCloudAPI(t *testing.T) {
	h, srv := cloudHarness(t)
	code, out, errOut := h.run("", "test", "whatsapp", "01712345678", "--json")
	if code != 0 {
		t.Fatalf("exit %d: %s %s", code, out, errOut)
	}
	var dl deliver.Delivery
	resultData(t, out, &dl)
	msgs := srv.Messages()
	if len(msgs) != 1 {
		t.Fatalf("messages %+v", msgs)
	}
	if dl.Channel != "whatsapp" || dl.To != "+8801712345678" || dl.Status != "sent" || dl.Detail != msgs[0].ID {
		t.Errorf("delivery %+v", dl)
	}
	if msgs[0].To != "+8801712345678" || !slices.Equal(msgs[0].Params, []string{testTitle, testLink}) {
		t.Errorf("message %+v", msgs[0])
	}
	noSecrets(t, out+errOut, cliWAToken)
}

func TestTestWhatsAppHuman(t *testing.T) {
	h, _ := cloudHarness(t)
	code, out, errOut := h.run("", "test", "whatsapp", "+880 1712-345678")
	if code != 0 || !strings.Contains(out, `accepted the "voiceover_ready" template for +8801712345678`) || !strings.Contains(out, "check the phone") {
		t.Errorf("exit %d\n%s\n%s", code, out, errOut)
	}
}

func TestTestWhatsAppCloudAPIErrors(t *testing.T) {
	cases := []struct {
		name  string
		setup func(*harness, *watest.Server)
		exit  int
		code  string
		has   string
	}{
		{"no token", func(h *harness, _ *watest.Server) { _ = h.mem.Delete(context.Background(), secrets.WhatsAppToken) }, 2, "whatsapp_auth", "No WhatsApp token"},
		{"no phone number ID", func(h *harness, _ *watest.Server) {
			h.saveConfig(func(c *config.Config) { c.WhatsAppMode = config.WhatsAppCloudAPI; c.DefaultCountryCode = "880" })
		}, 2, "whatsapp_auth", "phone number ID is not set"},
		{"rejected token", func(h *harness, _ *watest.Server) {
			h.setSecret(secrets.WhatsAppToken, "EAArevokedtoken0000000000000000")
		}, 1, "whatsapp_auth", "token was refused"},
		{"template not approved", func(_ *harness, srv *watest.Server) { srv.Templates = nil }, 1, "whatsapp_template", "no approved template"},
		{"bad base URL", func(t *harness, _ *watest.Server) { t.t.Setenv(deliver.WhatsAppBaseURLEnv, "http://example.com") }, 2, "", deliver.WhatsAppBaseURLEnv},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, srv := cloudHarness(t)
			tc.setup(h, srv)
			code, out, _ := h.run("", "test", "whatsapp", "+8801712345678", "--json")
			e := errorEvent(t, out)
			if code != tc.exit || e.Code != tc.code || !strings.Contains(e.Message, tc.has) {
				t.Errorf("exit %d, error %+v; want %d %q %q", code, e, tc.exit, tc.code, tc.has)
			}
			noSecrets(t, out, cliWAToken, "EAArevokedtoken0000000000000000")
		})
	}
}

func TestTestWhatsAppBadNumber(t *testing.T) {
	h := newHarness(t)
	code, out, _ := h.run("", "test", "whatsapp", "01712345678", "--json")
	e := errorEvent(t, out)
	want := `WhatsApp number "01712345678" starts with 0, so it needs the Default country code setting (for example 880)`
	if code != 2 || e.Code != "phone_invalid" || !strings.HasPrefix(e.Message, want) {
		t.Errorf("exit %d, error %+v", code, e)
	}
	code, out, _ = h.run("", "test", "whatsapp", "call-me-maybe", "--json")
	if e := errorEvent(t, out); code != 2 || e.Code != "phone_invalid" {
		t.Errorf("exit %d, error %+v", code, e)
	}
}

func TestTestWhatsAppClickToChat(t *testing.T) {
	h := newHarness(t)
	h.saveConfig(func(c *config.Config) { c.DefaultCountryCode = "880" })
	var opened []string
	h.open = func(u string) error { opened = append(opened, u); return nil }
	code, out, errOut := h.run("", "test", "whatsapp", "01712345678", "--json")
	if code != 0 {
		t.Fatalf("exit %d: %s %s", code, out, errOut)
	}
	var dl deliver.Delivery
	resultData(t, out, &dl)
	if dl.Status != "opened" || dl.To != "+8801712345678" {
		t.Errorf("delivery %+v", dl)
	}
	if len(opened) != 1 {
		t.Fatalf("opened %q", opened)
	}
	u, err := url.Parse(opened[0])
	if err != nil || u.Host != "wa.me" || u.Path != "/8801712345678" || u.Query().Get("text") != deliver.Render(config.Defaults().MessageTemplate, testTitle, testLink) {
		t.Errorf("link %q", opened[0])
	}

	// The macOS app gets a whatsapp:// link.
	h.native = func() bool { return true }
	opened = nil
	if code, _, _ := h.run("", "test", "whatsapp", "01712345678"); code != 0 || len(opened) != 1 || !strings.HasPrefix(opened[0], "whatsapp://send?phone=8801712345678&text=") {
		t.Errorf("exit %d, opened %q", code, opened)
	}

	// No opener: the link is in the message, to open by hand.
	h.open = func(string) error { return errors.New("xdg-open is not installed") }
	h.native = nil
	code, out, _ = h.run("", "test", "whatsapp", "01712345678", "--json")
	if e := errorEvent(t, out); code != 1 || !strings.Contains(e.Message, "https://wa.me/8801712345678?text=") {
		t.Errorf("exit %d, error %+v", code, e)
	}
}

// smtpHarness is set up for SMTP mode against a plaintext fake on
// 127.0.0.1 (the TLS paths are covered in internal/deliver).
func smtpHarness(t *testing.T) (*harness, *smtptest.Server) {
	h := newHarness(t)
	srv := smtptest.New(smtptest.Options{User: cliSMTPUser, Password: cliSMTPPass})
	t.Cleanup(func() {
		srv.Close()
		if v := srv.Violations(); len(v) > 0 && !t.Failed() {
			t.Errorf("the fake saw broken rules:\n%s", strings.Join(v, "\n"))
		}
	})
	h.saveConfig(func(c *config.Config) {
		c.EmailMode = config.EmailSMTP
		c.SMTPHost = srv.Host
		c.SMTPPort = srv.Port
		c.SMTPUser = cliSMTPUser
		c.SMTPFrom = "Agency <" + cliSMTPUser + ">"
	})
	h.setSecret(secrets.SMTPPassword, cliSMTPPass)
	return h, srv
}

func TestTestEmailSMTP(t *testing.T) {
	h, srv := smtpHarness(t)
	code, out, errOut := h.run("", "test", "email", "editor@example.com", "--json")
	if code != 0 {
		t.Fatalf("exit %d: %s %s", code, out, errOut)
	}
	var dl deliver.Delivery
	resultData(t, out, &dl)
	if dl.Channel != "email" || dl.To != "editor@example.com" || dl.Status != "sent" {
		t.Errorf("delivery %+v", dl)
	}
	msgs := srv.Messages()
	if len(msgs) != 1 || msgs[0].AuthUser != cliSMTPUser || !slices.Equal(msgs[0].To, []string{"editor@example.com"}) || !strings.Contains(string(msgs[0].Data), "Subject: Scriptcast test email") {
		t.Errorf("messages %+v", msgs)
	}
	noSecrets(t, out+errOut, cliSMTPPass)

	code, out, _ = h.run("", "test", "email", "editor@example.com")
	if code != 0 || !strings.Contains(out, "Sent a test email to editor@example.com through 127.0.0.1:"+strconv.Itoa(srv.Port)) {
		t.Errorf("human: exit %d %q", code, out)
	}
}

func TestTestEmailErrors(t *testing.T) {
	cases := []struct {
		name  string
		setup func(*harness)
		addr  string
		exit  int
		code  string
		has   string
	}{
		{"wrong password", func(h *harness) { h.setSecret(secrets.SMTPPassword, "wrong-password-1234") }, "a@example.com", 1, "smtp_auth", "refused the SMTP user name or password"},
		{"no password", func(h *harness) { _ = h.mem.Delete(context.Background(), secrets.SMTPPassword) }, "a@example.com", 2, "smtp_auth", "No SMTP password"},
		{"no host", func(h *harness) { h.saveConfig(func(c *config.Config) { c.EmailMode = config.EmailSMTP }) }, "a@example.com", 2, "smtp_auth", "SMTP server is not set"},
		{"drive invite mode", func(h *harness) { h.saveConfig(func(*config.Config) {}) }, "a@example.com", 2, "", "email_mode is drive_invite"},
		{"bad address", func(*harness) {}, "not-an-address", 2, "", "not a valid address"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, srv := smtpHarness(t)
			tc.setup(h)
			code, out, _ := h.run("", "test", "email", tc.addr, "--json")
			e := errorEvent(t, out)
			if code != tc.exit || e.Code != tc.code || !strings.Contains(e.Message, tc.has) {
				t.Errorf("exit %d, error %+v; want %d %q %q", code, e, tc.exit, tc.code, tc.has)
			}
			if len(srv.Messages()) != 0 {
				t.Error("a message was sent")
			}
			noSecrets(t, out, cliSMTPPass, "wrong-password-1234")
		})
	}
}

func TestTestUsage(t *testing.T) {
	h := newHarness(t)
	for _, args := range [][]string{
		{"test"}, {"test", "sms", "x"}, {"test", "whatsapp"}, {"test", "whatsapp", "+8801712345678", "+8801812345678"},
		{"test", "email"}, {"test", "email", "--bogus", "a@example.com"},
	} {
		code, _, errOut := h.run("", args...)
		if code != 2 || !strings.Contains(errOut, "scriptcast test") {
			t.Errorf("%q: exit %d %q", args, code, errOut)
		}
		code, out, _ := h.run("", append(args, "--json")...)
		if code != 2 {
			t.Errorf("%q --json: exit %d", args, code)
		}
		lastDone(t, decodeEvents(t, out), false)
	}
	if code, out, _ := h.run("", "help"); code != 0 || !strings.Contains(out, "scriptcast test whatsapp NUMBER [--json]") || strings.Contains(out, "parse, test") {
		t.Errorf("help %q", out)
	}
}
