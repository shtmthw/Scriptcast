package deliver

import (
	"errors"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/shtmthw/scriptcast/internal/events"
)

func TestParseEmail(t *testing.T) {
	good := map[string]string{
		"editor@example.com":             "editor@example.com",
		"  editor@example.com ":          "editor@example.com",
		"Editor <editor@example.com>":    "editor@example.com",
		`"Ed, Itor" <ed@example.com>`:    "ed@example.com",
		"রহিম <rahim@example.com>":       "rahim@example.com",
		"first.last+tag@sub.example.org": "first.last+tag@sub.example.org",
	}
	for in, want := range good {
		if got, err := ParseEmail(in); err != nil || got != want {
			t.Errorf("ParseEmail(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "editor", "editor@", "@example.com", "a@b.c\r\nBcc: x@y.z", "a@[127.0.0.1]", "two@a.b three@c.d"} {
		if got, err := ParseEmail(in); err == nil {
			t.Errorf("ParseEmail(%q) = %q, want an error", in, got)
		}
	}
}

func TestParseRecipients(t *testing.T) {
	r, err := ParseRecipients(
		[]string{"+8801712345678", "01712345678", " ", "00 44 7700 900123"},
		[]string{"editor@example.com", "EDITOR@example.com", "owner@example.com"},
		"880")
	if err != nil {
		t.Fatal(err)
	}
	var phones []string
	for _, p := range r.WhatsApp {
		phones = append(phones, p.E164)
	}
	if !slices.Equal(phones, []string{"+8801712345678", "+447700900123"}) {
		t.Errorf("phones = %q", phones)
	}
	if !slices.Equal(r.Email, []string{"editor@example.com", "owner@example.com"}) {
		t.Errorf("emails = %q", r.Email)
	}
	if r.Empty() {
		t.Error("Empty")
	}
	if r, err := ParseRecipients(nil, nil, ""); err != nil || !r.Empty() {
		t.Errorf("no recipients: %+v %v", r, err)
	}
}

func TestParseRecipientsListsEveryProblem(t *testing.T) {
	r, err := ParseRecipients([]string{"01712345678", "+8801812345678"}, []string{"not-an-address", "ok@example.com"}, "")
	var re *RecipientsError
	if !errors.As(err, &re) || len(re.Errs) != 2 {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(err.Error(), "Default country code") || !strings.Contains(err.Error(), "not-an-address") {
		t.Errorf("message %q", err)
	}
	if re.Code() != events.CodePhoneInvalid {
		t.Errorf("code %q", re.Code())
	}
	var pe *PhoneError
	if !errors.As(err, &pe) {
		t.Error("does not wrap the *PhoneError")
	}
	if len(r.WhatsApp) != 1 || len(r.Email) != 1 {
		t.Errorf("the valid ones are still returned: %+v", r)
	}
	_, err = ParseRecipients(nil, []string{"bad"}, "")
	if !errors.As(err, &re) || re.Code() != "" {
		t.Errorf("an email-only problem has no code: %v", err)
	}
}

func TestChatLink(t *testing.T) {
	p, _ := NormalizePhone("+8801712345678", "")
	text := `The voiceover for "Ep 3 & more? #1 50%+" is ready: https://drive.google.com/drive/folders/abc_-1`
	for _, native := range []bool{false, true} {
		link := ChatLink(p, text, native)
		u, err := url.Parse(link)
		if err != nil {
			t.Fatal(err)
		}
		if native {
			if u.Scheme != "whatsapp" || u.Host != "send" || u.Query().Get("phone") != "8801712345678" {
				t.Errorf("native link %q", link)
			}
		} else if u.Scheme != "https" || u.Host != "wa.me" || u.Path != "/8801712345678" {
			t.Errorf("wa.me link %q", link)
		}
		if got := u.Query().Get("text"); got != text {
			t.Errorf("text round trip = %q", got)
		}
		if strings.Contains(link, "+") || strings.Contains(link, " ") {
			t.Errorf("link %q has a + or a space (spaces must be %%20)", link)
		}
	}
	// Bengali and Hindi titles survive.
	text = "ভয়েসওভার তৈরি: मेरा शीर्षक https://drive.google.com/drive/folders/x"
	u, _ := url.Parse(ChatLink(p, text, false))
	if u.Query().Get("text") != text {
		t.Errorf("unicode text = %q", u.Query().Get("text"))
	}
}

func TestRender(t *testing.T) {
	tmpl := `The voiceover for "{title}" is ready: {link}`
	if got := Render(tmpl, "Ep 3", "https://x/y"); got != `The voiceover for "Ep 3" is ready: https://x/y` {
		t.Errorf("Render = %q", got)
	}
	// A title that contains a placeholder is not expanded again.
	if got := Render(tmpl, "About {link}s", "L"); got != `The voiceover for "About {link}s" is ready: L` {
		t.Errorf("Render = %q", got)
	}
	if got := Render("{link} {link} {title}", "T", "L"); got != "L L T" {
		t.Errorf("Render = %q", got)
	}
}
