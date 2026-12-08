package deliver

import (
	"context"
	"errors"
	"io"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shtmthw/scriptcast/internal/deliver/smtptest"
	"github.com/shtmthw/scriptcast/internal/events"
)

// Obviously fake credentials.
const (
	smtpUser     = "sender@example.com"
	smtpPassword = "fake-app-password-0001"
)

func smtpFake(t *testing.T, opts smtptest.Options) *smtptest.Server {
	t.Helper()
	srv := smtptest.New(opts)
	t.Cleanup(func() {
		srv.Close()
		if v := srv.Violations(); len(v) > 0 && !t.Failed() {
			t.Errorf("the fake saw broken rules:\n%s", strings.Join(v, "\n"))
		}
	})
	return srv
}

func smtpClient(t *testing.T, srv *smtptest.Server, implicit bool, from string) *SMTP {
	t.Helper()
	m, err := NewSMTP(SMTPSettings{Host: srv.Host, Port: srv.Port, User: smtpUser, From: from, ImplicitTLS: implicit, RootCAs: srv.CertPool()}, smtpPassword)
	if err != nil {
		t.Fatal(err)
	}
	m.Now = func() time.Time { return time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC) }
	return m
}

// readMail parses a received message and decodes its subject and body.
func readMail(t *testing.T, data []byte) (*mail.Message, string, string) {
	t.Helper()
	msg, err := mail.ReadMessage(strings.NewReader(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	subject, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	if err != nil {
		t.Fatal(err)
	}
	if msg.Header.Get("Content-Transfer-Encoding") != "quoted-printable" {
		t.Fatalf("transfer encoding %q", msg.Header.Get("Content-Transfer-Encoding"))
	}
	// mail.ReadMessage leaves the body encoded; quotedprintable decodes it.
	body, err := io.ReadAll(qpReader(msg.Body))
	if err != nil {
		t.Fatal(err)
	}
	return msg, subject, string(body)
}

func qpReader(r io.Reader) io.Reader { return quotedprintable.NewReader(r) }

func TestSMTPSendsOverSTARTTLS(t *testing.T) {
	srv := smtpFake(t, smtptest.Options{User: smtpUser, Password: smtpPassword, STARTTLS: true})
	m := smtpClient(t, srv, false, "Scriptcast Agency <"+smtpUser+">")
	title := "পর্ব ৩: एजेंटिक एआई"
	body := Render(`The voiceover for "{title}" is ready: {link}`, title, "https://drive.google.com/drive/folders/abc") + "\n.\n..leading dots stay\n"
	errs := m.SendAll(context.Background(), []Mail{
		{To: "editor@example.com", Subject: Subject(title), Body: body},
		{To: "Owner <owner@example.com>", Subject: Subject(title), Body: body},
	})
	if errs[0] != nil || errs[1] != nil {
		t.Fatal(errs)
	}
	msgs := srv.Messages()
	if len(msgs) != 2 || srv.Sessions() != 1 {
		t.Fatalf("%d messages over %d sessions", len(msgs), srv.Sessions())
	}
	for i, to := range []string{"editor@example.com", "owner@example.com"} {
		got := msgs[i]
		if !got.TLS || got.AuthUser != smtpUser || got.AuthMech != "PLAIN" || got.From != smtpUser || !slices.Equal(got.To, []string{to}) {
			t.Errorf("message %d: %+v", i, got)
		}
		hdr, subject, gotBody := readMail(t, got.Data)
		if subject != "Voiceover ready: "+title {
			t.Errorf("subject %q", subject)
		}
		if gotBody != strings.ReplaceAll(body, "\n", "\r\n") {
			t.Errorf("body %q, want %q", gotBody, body)
		}
		if a, err := hdr.Header.AddressList("To"); err != nil || len(a) != 1 || a[0].Address != to {
			t.Errorf("To %v %v (each recipient sees only their own address)", a, err)
		}
		if a, err := hdr.Header.AddressList("From"); err != nil || a[0].Name != "Scriptcast Agency" || a[0].Address != smtpUser {
			t.Errorf("From %v %v", a, err)
		}
		if d, err := hdr.Header.Date(); err != nil || !d.Equal(time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)) {
			t.Errorf("Date %v %v", d, err)
		}
		if id := hdr.Header.Get("Message-ID"); !strings.HasPrefix(id, "<") || !strings.HasSuffix(id, "@example.com>") {
			t.Errorf("Message-ID %q", id)
		}
	}
	if strings.Contains(string(msgs[0].Data), smtpPassword) {
		t.Error("the message contains the password")
	}
}

func TestSMTPImplicitTLSAndLogin(t *testing.T) {
	srv := smtpFake(t, smtptest.Options{User: smtpUser, Password: smtpPassword, ImplicitTLS: true, Mechanisms: []string{"LOGIN"}})
	m := smtpClient(t, srv, true, "")
	errs := m.SendAll(context.Background(), []Mail{{To: "editor@example.com", Subject: "S", Body: "B"}})
	if errs[0] != nil {
		t.Fatal(errs[0])
	}
	got := srv.Messages()
	if len(got) != 1 || !got[0].TLS || got[0].AuthMech != "LOGIN" || got[0].From != smtpUser {
		t.Errorf("messages %+v", got)
	}
}

func TestSMTPSettingsForPort(t *testing.T) {
	if !SMTPSettingsFor("smtp.gmail.com", 465, "", "").ImplicitTLS || SMTPSettingsFor("smtp.gmail.com", 587, "", "").ImplicitTLS {
		t.Error("465 is implicit TLS, 587 is STARTTLS")
	}
}

func TestSMTPWrongPasswordIsSMTPAuth(t *testing.T) {
	srv := smtpFake(t, smtptest.Options{User: smtpUser, Password: "the-real-one", STARTTLS: true})
	m := smtpClient(t, srv, false, "")
	errs := m.SendAll(context.Background(), []Mail{{To: "a@example.com", Subject: "S", Body: "B"}, {To: "b@example.com", Subject: "S", Body: "B"}})
	for _, err := range errs {
		var se *SMTPError
		if !errors.As(err, &se) || se.Code() != events.CodeSMTPAuth || se.Reply != 535 {
			t.Fatalf("err = %v", err)
		}
		if !strings.Contains(err.Error(), "app password") || strings.Contains(err.Error(), smtpPassword) {
			t.Errorf("message %q", err)
		}
	}
	if srv.AuthFailures() != 1 || len(srv.Messages()) != 0 {
		t.Errorf("%d sign-in attempts, %d messages; want one attempt for the whole batch", srv.AuthFailures(), len(srv.Messages()))
	}
}

func TestSMTPAuthRequiredIsSMTPAuth(t *testing.T) {
	srv := smtpFake(t, smtptest.Options{User: smtpUser, Password: smtpPassword})
	m, err := NewSMTP(SMTPSettings{Host: srv.Host, Port: srv.Port, From: "me@example.com"}, "")
	if err != nil {
		t.Fatal(err)
	}
	err = m.SendAll(context.Background(), []Mail{{To: "a@example.com", Subject: "S", Body: "B"}})[0]
	var se *SMTPError
	if !errors.As(err, &se) || se.Code() != events.CodeSMTPAuth || se.Reply != 530 || !strings.Contains(err.Error(), "wants a sign-in") {
		t.Errorf("err = %v", err)
	}
}

func TestSMTPRejectedRecipientDoesNotStopOthers(t *testing.T) {
	srv := smtpFake(t, smtptest.Options{User: smtpUser, Password: smtpPassword, STARTTLS: true, RejectRcpt: []string{"gone@example.com"}})
	m := smtpClient(t, srv, false, "")
	errs := m.SendAll(context.Background(), []Mail{
		{To: "gone@example.com", Subject: "S", Body: "B"},
		{To: "not an address", Subject: "S", Body: "B"},
		{To: "editor@example.com", Subject: "S", Body: "B"},
	})
	var se *SMTPError
	if !errors.As(errs[0], &se) || se.Reply != 550 || se.Code() != "" || !strings.Contains(errs[0].Error(), "gone@example.com") {
		t.Errorf("rejected: %v", errs[0])
	}
	var ee *EmailError
	if !errors.As(errs[1], &ee) {
		t.Errorf("bad address: %v", errs[1])
	}
	if errs[2] != nil {
		t.Errorf("third: %v", errs[2])
	}
	if got := srv.Messages(); len(got) != 1 || got[0].To[0] != "editor@example.com" {
		t.Errorf("messages %+v", got)
	}
}

// Without STARTTLS the password would cross the network in the clear.
func TestSMTPRefusesPlaintextToARemoteServer(t *testing.T) {
	srv := smtpFake(t, smtptest.Options{User: smtpUser, Password: smtpPassword})
	// A remote host name, dialled to the fake.
	m, err := NewSMTP(SMTPSettings{Host: "mail.example.test", Port: srv.Port, User: smtpUser}, smtpPassword)
	if err != nil {
		t.Fatal(err)
	}
	m.dial = func(ctx context.Context, addr string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", srv.Addr())
	}
	err = m.SendAll(context.Background(), []Mail{{To: "a@example.com", Subject: "S", Body: "B"}})[0]
	if err == nil || !strings.Contains(err.Error(), "does not offer STARTTLS") {
		t.Errorf("err = %v", err)
	}
	if srv.AuthFailures() != 0 || len(srv.Messages()) != 0 {
		t.Error("the password or message was sent unencrypted")
	}
}

func TestSMTPPlaintextToLoopbackIsAllowed(t *testing.T) {
	srv := smtpFake(t, smtptest.Options{User: smtpUser, Password: smtpPassword})
	m := smtpClient(t, srv, false, "")
	if err := m.SendAll(context.Background(), []Mail{{To: "a@example.com", Subject: "S", Body: "B"}})[0]; err != nil {
		t.Fatal(err)
	}
	if got := srv.Messages(); len(got) != 1 || got[0].TLS {
		t.Errorf("messages %+v", got)
	}
}

func TestSMTPChecksTheCertificate(t *testing.T) {
	srv := smtpFake(t, smtptest.Options{User: smtpUser, Password: smtpPassword, STARTTLS: true})
	m, err := NewSMTP(SMTPSettings{Host: srv.Host, Port: srv.Port, User: smtpUser}, smtpPassword) // system roots
	if err != nil {
		t.Fatal(err)
	}
	err = m.SendAll(context.Background(), []Mail{{To: "a@example.com", Subject: "S", Body: "B"}})[0]
	if err == nil || !strings.Contains(err.Error(), "STARTTLS") || !strings.Contains(err.Error(), "certificate") {
		t.Errorf("err = %v", err)
	}
	if srv.AuthFailures() != 0 || len(srv.Messages()) != 0 {
		t.Error("sent despite a certificate the system does not trust")
	}
}

func TestSMTPHeaderInjectionIsImpossible(t *testing.T) {
	srv := smtpFake(t, smtptest.Options{User: smtpUser, Password: smtpPassword, STARTTLS: true})
	m := smtpClient(t, srv, false, "")
	errs := m.SendAll(context.Background(), []Mail{
		{To: "a@example.com", Subject: "Hi\r\nBcc: victim@example.com\r\n\r\nbody", Body: "B"},
		{To: "a@example.com\r\nBcc: victim@example.com", Subject: "S", Body: "B"},
	})
	if errs[0] != nil || errs[1] == nil {
		t.Fatalf("errs %v", errs)
	}
	got := srv.Messages()
	if len(got) != 1 {
		t.Fatalf("messages %+v", got)
	}
	hdr, subject, _ := readMail(t, got[0].Data)
	if hdr.Header.Get("Bcc") != "" || subject != "Hi Bcc: victim@example.com body" || !slices.Equal(got[0].To, []string{"a@example.com"}) {
		t.Errorf("subject %q, Bcc %q, to %q", subject, hdr.Header.Get("Bcc"), got[0].To)
	}
}

func TestSMTPUnreachableAndCancel(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	m, _ := NewSMTP(SMTPSettings{Host: "127.0.0.1", Port: port, From: "me@example.com"}, "")
	err = m.SendAll(context.Background(), []Mail{{To: "a@example.com", Subject: "S", Body: "B"}})[0]
	var se *SMTPError
	if !errors.As(err, &se) || se.Step != "connecting" || se.Code() != "" {
		t.Errorf("err = %v", err)
	}

	// A server that greets and then says nothing: cancel ends the wait.
	silent, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	go func() {
		c, err := silent.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_, _ = c.Write([]byte("220 hello\r\n"))
		time.Sleep(10 * time.Second)
	}()
	m, _ = NewSMTP(SMTPSettings{Host: "127.0.0.1", Port: silent.Addr().(*net.TCPAddr).Port, From: "me@example.com"}, "")
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	start := time.Now()
	err = m.SendAll(ctx, []Mail{{To: "a@example.com", Subject: "S", Body: "B"}})[0]
	if !errors.Is(err, context.Canceled) || time.Since(start) > 2*time.Second {
		t.Errorf("err = %v after %s", err, time.Since(start))
	}
}

func TestNewSMTPChecksSetup(t *testing.T) {
	cases := []struct {
		s    SMTPSettings
		pw   string
		want string
	}{
		{SMTPSettings{Port: 587, From: "a@b.c"}, "", "server is not set"},
		{SMTPSettings{Host: "smtp.gmail.com/x", Port: 587, From: "a@b.c"}, "", "server name"},
		{SMTPSettings{Host: "smtp.gmail.com", Port: 0, From: "a@b.c"}, "", "port"},
		{SMTPSettings{Host: "smtp.gmail.com", Port: 587, User: "me@gmail.com"}, "", "No SMTP password"},
		{SMTPSettings{Host: "smtp.gmail.com", Port: 587}, "", "From address is not set"},
		{SMTPSettings{Host: "smtp.gmail.com", Port: 587, User: "me"}, "pw12", `From address "me"`},
		{SMTPSettings{Host: "smtp.gmail.com", Port: 587, From: "a@b.c\r\nBcc: x@y.z"}, "", "single line"},
	}
	for _, tc := range cases {
		_, err := NewSMTP(tc.s, tc.pw)
		var se *SetupError
		if !errors.As(err, &se) || se.Code != events.CodeSMTPAuth || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%+v: err = %v, want %q", tc.s, err, tc.want)
		}
	}
	if _, err := NewSMTP(SMTPSettings{Host: "smtp.gmail.com", Port: 587, User: "me@gmail.com"}, "pw12"); err != nil {
		t.Errorf("user as From: %v", err)
	}
}
