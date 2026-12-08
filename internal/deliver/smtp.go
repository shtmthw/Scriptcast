package deliver

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shtmthw/scriptcast/internal/events"
)

// SMTPSettings are the SMTP settings from the config file.
type SMTPSettings struct {
	Host string // smtp_host
	Port int    // smtp_port
	User string // smtp_user; "" sends without signing in
	From string // smtp_from, "a@b.c" or "Name <a@b.c>"; "" uses User
	// ImplicitTLS starts TLS before the greeting (port 465). Otherwise the
	// connection is upgraded with STARTTLS, which is required unless Host
	// is a loopback address.
	ImplicitTLS bool
	// RootCAs replaces the system roots; tests only.
	RootCAs *x509.CertPool
}

// SMTPSettingsFor fills ImplicitTLS from the port: 465 is SMTPS.
func SMTPSettingsFor(host string, port int, user, from string) SMTPSettings {
	return SMTPSettings{Host: host, Port: port, User: user, From: from, ImplicitTLS: port == 465}
}

// SMTP sends plain-text emails through the user's mail server.
type SMTP struct {
	s        SMTPSettings
	password string
	from     *mail.Address

	// Timeout bounds one whole session (connect to QUIT).
	Timeout time.Duration
	// Now and LocalName are for tests.
	Now       func() time.Time
	LocalName string
	// dial replaces the TCP dial in tests.
	dial func(ctx context.Context, addr string) (net.Conn, error)
}

const smtpTimeout = 2 * time.Minute

// NewSMTP checks the settings. password is needed when User is set.
func NewSMTP(s SMTPSettings, password string) (*SMTP, error) {
	setup := func(msg string) error { return &SetupError{Code: events.CodeSMTPAuth, Message: msg} }
	s.Host = strings.TrimSpace(s.Host)
	switch {
	case s.Host == "":
		return nil, setup("The SMTP server is not set. Fill in Host in Settings, Email (smtp_host)")
	case strings.ContainsAny(s.Host, " /\\@\r\n\x00"):
		return nil, setup("The SMTP host must be a server name such as smtp.gmail.com")
	case s.Port < 1 || s.Port > 65535:
		return nil, setup("The SMTP port must be a number from 1 to 65535 (usually 587, or 465)")
	case strings.ContainsAny(s.User, "\r\n\x00"):
		return nil, setup("The SMTP user name must be a single line")
	case s.User != "" && password == "":
		return nil, setup("No SMTP password is set. Enter the app password in Settings, Email")
	}
	from := strings.TrimSpace(s.From)
	if from == "" {
		from = s.User
	}
	if from == "" {
		return nil, setup("The From address is not set. Fill it in in Settings, Email (smtp_from)")
	}
	if strings.ContainsAny(from, "\r\n\x00") {
		return nil, setup("The From address must be a single line")
	}
	addr, err := mail.ParseAddress(from)
	if err != nil {
		return nil, setup(fmt.Sprintf("The From address %q is not a valid email address", from))
	}
	return &SMTP{s: s, password: password, from: addr, Timeout: smtpTimeout}, nil
}

// Server is host:port, for messages.
func (m *SMTP) Server() string { return net.JoinHostPort(m.s.Host, strconv.Itoa(m.s.Port)) }

// Mail is one plain-text email to one recipient.
type Mail struct {
	To      string
	Subject string
	Body    string
}

// SendAll sends each mail in its own transaction over one connection, so
// each recipient sees only their own address. It returns one error per
// mail (nil when sent). A failure to connect, secure the connection or
// sign in fails every mail.
func (m *SMTP) SendAll(ctx context.Context, mails []Mail) []error {
	errs := make([]error, len(mails))
	type prepared struct {
		i   int
		to  string
		msg []byte
	}
	var todo []prepared
	for i, ml := range mails {
		to, err := ParseEmail(ml.To)
		if err == nil {
			var msg []byte
			if msg, err = m.message(to, ml.Subject, ml.Body); err == nil {
				todo = append(todo, prepared{i, to, msg})
			}
		}
		errs[i] = err
	}
	fail := func(from int, err error) []error {
		for _, p := range todo[from:] {
			errs[p.i] = err
		}
		return errs
	}
	if len(todo) == 0 {
		return errs
	}
	c, done, err := m.connect(ctx)
	if err != nil {
		return fail(0, err)
	}
	defer done()
	for k, p := range todo {
		if err := ctx.Err(); err != nil {
			return fail(k, err)
		}
		err := m.send(c, p.to, p.msg)
		if err == nil {
			continue
		}
		var tp *textproto.Error
		if !errors.As(err, &tp) || ctx.Err() != nil {
			// The connection is gone; nothing more can be sent on it.
			return fail(k, m.wrap(ctx, "sending", err))
		}
		errs[p.i] = m.wrap(ctx, "sending to "+p.to, err)
		if c.Reset() != nil {
			return fail(k+1, errs[p.i])
		}
	}
	_ = c.Quit()
	return errs
}

// connect dials, secures the connection and signs in. done closes it.
func (m *SMTP) connect(ctx context.Context) (*smtp.Client, func(), error) {
	timeout := m.Timeout
	if timeout <= 0 {
		timeout = smtpTimeout
	}
	dial := m.dial
	if dial == nil {
		dial = func(ctx context.Context, addr string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 30 * time.Second}).DialContext(ctx, "tcp", addr)
		}
	}
	conn, err := dial(ctx, m.Server())
	if err != nil {
		return nil, nil, m.wrap(ctx, "connecting", err)
	}
	_ = conn.SetDeadline(time.Now().Add(timeout))
	// Cancel (the GUI's SIGTERM) closes the connection, which ends any
	// read or write in progress.
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	closeAll := func() { stop(); conn.Close() }

	tlsConf := &tls.Config{ServerName: m.s.Host, MinVersion: tls.VersionTLS12, RootCAs: m.s.RootCAs}
	if m.s.ImplicitTLS {
		tc := tls.Client(conn, tlsConf)
		if err := tc.HandshakeContext(ctx); err != nil {
			closeAll()
			return nil, nil, m.wrap(ctx, "securing the connection", err)
		}
		conn = tc
	}
	c, err := smtp.NewClient(conn, m.s.Host)
	if err != nil {
		closeAll()
		return nil, nil, m.wrap(ctx, "reading the greeting", err)
	}
	fail := func(step string, err error) (*smtp.Client, func(), error) {
		c.Close()
		closeAll()
		return nil, nil, m.wrap(ctx, step, err)
	}
	local := m.LocalName
	if local == "" {
		local = "localhost"
	}
	if err := c.Hello(local); err != nil {
		return fail("greeting the server", err)
	}
	if !m.s.ImplicitTLS {
		if ok, _ := c.Extension("STARTTLS"); ok {
			if err := c.StartTLS(tlsConf); err != nil {
				return fail("securing the connection (STARTTLS)", err)
			}
		} else if !isLoopback(m.s.Host) {
			return fail("securing the connection", errors.New("the server does not offer STARTTLS, so the password and the email would travel unencrypted; use port 465 or a server that supports TLS"))
		}
	}
	if m.s.User != "" {
		ok, mechs := c.Extension("AUTH")
		if !ok {
			return fail("signing in", errors.New("the server does not offer sign-in (AUTH); clear the SMTP user name if it needs none"))
		}
		var auth smtp.Auth
		switch fields := strings.Fields(strings.ToUpper(mechs)); {
		case slices.Contains(fields, "PLAIN"):
			auth = smtp.PlainAuth("", m.s.User, m.password, m.s.Host)
		case slices.Contains(fields, "LOGIN"):
			auth = &loginAuth{user: m.s.User, password: m.password, host: m.s.Host}
		default:
			return fail("signing in", fmt.Errorf("the server offers no password sign-in Scriptcast supports (it offers %s; Scriptcast needs PLAIN or LOGIN)", mechs))
		}
		if err := c.Auth(auth); err != nil {
			return fail("signing in", err)
		}
	}
	return c, func() { c.Close(); closeAll() }, nil
}

func (m *SMTP) send(c *smtp.Client, to string, msg []byte) error {
	if err := c.Mail(m.from.Address); err != nil {
		return err
	}
	if err := c.Rcpt(to); err != nil {
		return err
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(msg); err != nil {
		w.Close()
		return err
	}
	return w.Close()
}

// message builds a 7-bit MIME message: headers with RFC 2047 encoded
// words, a quoted-printable UTF-8 body and CRLF line ends.
func (m *SMTP) message(to, subject, body string) ([]byte, error) {
	now := time.Now
	if m.Now != nil {
		now = m.Now
	}
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return nil, err
	}
	domain := "scriptcast.invalid"
	if _, d, ok := strings.Cut(m.from.Address, "@"); ok && d != "" {
		domain = d
	}
	var b bytes.Buffer
	header := func(k, v string) { b.WriteString(k + ": " + v + "\r\n") }
	header("From", m.from.String())
	header("To", (&mail.Address{Address: to}).String())
	header("Subject", mime.QEncoding.Encode("UTF-8", oneLine(subject)))
	header("Date", now().Format(time.RFC1123Z))
	header("Message-ID", "<"+hex.EncodeToString(id)+"@"+domain+">")
	header("MIME-Version", "1.0")
	header("Content-Type", "text/plain; charset=UTF-8")
	header("Content-Transfer-Encoding", "quoted-printable")
	header("X-Mailer", "Scriptcast")
	b.WriteString("\r\n")
	qp := quotedprintable.NewWriter(&b)
	if _, err := qp.Write([]byte(strings.ReplaceAll(body, "\r\n", "\n"))); err != nil {
		return nil, err
	}
	if err := qp.Close(); err != nil {
		return nil, err
	}
	if !bytes.HasSuffix(b.Bytes(), []byte("\r\n")) {
		b.WriteString("\r\n")
	}
	return b.Bytes(), nil
}

// oneLine keeps a header value on one line: control characters become
// spaces and runs of spaces collapse.
func oneLine(s string) string {
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool { return r < ' ' || r == 0x7f || r == ' ' }), " ")
}

// SMTPError is a failed SMTP step. Its code is smtp_auth when signing in
// failed or the server wants a sign-in.
type SMTPError struct {
	Server string
	Step   string
	Reply  int    // the server's reply code; 0 when none came
	Text   string // the server's reply text, or the network error
}

func (e *SMTPError) authProblem() bool {
	switch e.Reply {
	case 530, 534, 535, 538:
		return true
	}
	return false
}

// Code returns the GUI error code.
func (e *SMTPError) Code() string {
	if e.authProblem() {
		return events.CodeSMTPAuth
	}
	return ""
}

func (e *SMTPError) Error() string {
	switch {
	case e.Reply == 535 || e.Reply == 534 || e.Reply == 538:
		return fmt.Sprintf("The mail server %s refused the SMTP user name or password (%d %s). Check them in Settings, Email; Gmail and Outlook need an app password, not the account password", e.Server, e.Reply, e.Text)
	case e.Reply == 530:
		return fmt.Sprintf("The mail server %s wants a sign-in (%d %s). Fill in the SMTP user name and password in Settings, Email", e.Server, e.Reply, e.Text)
	case e.Reply != 0:
		return fmt.Sprintf("The mail server %s refused %s (%d %s)", e.Server, e.Step, e.Reply, e.Text)
	}
	return fmt.Sprintf("SMTP failed while %s on %s: %s", e.Step, e.Server, e.Text)
}

func (m *SMTP) wrap(ctx context.Context, step string, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	e := &SMTPError{Server: m.Server(), Step: step}
	var tp *textproto.Error
	if errors.As(err, &tp) {
		e.Reply, e.Text = tp.Code, shorten(m.scrub(tp.Msg))
		return e
	}
	e.Text = shorten(m.scrub(netReason(err)))
	return e
}

// scrub removes the password from server text (a broken server could echo
// it back).
func (m *SMTP) scrub(s string) string {
	if len(m.password) >= 4 {
		s = strings.ReplaceAll(s, m.password, "[redacted]")
	}
	return s
}

// loginAuth is the LOGIN mechanism, for servers that do not offer PLAIN.
// Like smtp.PlainAuth, it refuses to send the password unencrypted except
// to a loopback address.
type loginAuth struct {
	user, password, host string
	step                 int
}

func (a *loginAuth) Start(server *smtp.ServerInfo) (string, []byte, error) {
	if !server.TLS && !isLoopback(server.Name) {
		return "", nil, errors.New("unencrypted connection")
	}
	if server.Name != a.host {
		return "", nil, errors.New("wrong host name")
	}
	a.step = 0
	return "LOGIN", nil, nil
}

func (a *loginAuth) Next(fromServer []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	a.step++
	prompt := strings.ToLower(strings.TrimSpace(string(fromServer)))
	switch {
	case strings.HasPrefix(prompt, "user"), prompt == "" && a.step == 1:
		return []byte(a.user), nil
	case strings.HasPrefix(prompt, "pass"), prompt == "" && a.step == 2:
		return []byte(a.password), nil
	}
	return nil, fmt.Errorf("unexpected LOGIN prompt %q", prompt)
}
