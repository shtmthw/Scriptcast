// Package smtptest is a fake SMTP server for tests. It listens on
// 127.0.0.1, can offer STARTTLS or speak implicit TLS (SMTPS) with a
// throwaway certificate, checks AUTH PLAIN and LOGIN, and records every
// message. It also records broken rules: signing in or sending before
// STARTTLS when TLS was offered, 8-bit data without 8BITMIME, bare LF line
// ends, over-long lines and missing headers.
package smtptest

import (
	"bufio"
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"fmt"
	"math/big"
	"net"
	"net/textproto"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Options configure the fake.
type Options struct {
	// User and Password, when User is set, are the only accepted sign-in,
	// and MAIL needs one.
	User, Password string
	// Mechanisms offered after AUTH; default PLAIN LOGIN.
	Mechanisms []string
	// STARTTLS offers an upgrade to TLS.
	STARTTLS bool
	// ImplicitTLS speaks TLS from the first byte (port 465 style).
	ImplicitTLS bool
	// RejectRcpt addresses get 550.
	RejectRcpt []string
}

// Message is one accepted message.
type Message struct {
	From     string
	To       []string
	Data     []byte // as received, dot-unstuffed, CRLF line ends
	TLS      bool
	AuthUser string
	AuthMech string
}

// Server is the fake.
type Server struct {
	Options
	Host string
	Port int

	ln   net.Listener
	cert tls.Certificate
	pool *x509.CertPool
	wg   sync.WaitGroup

	mu         sync.Mutex
	messages   []Message
	violations []string
	sessions   int
	authFails  int
}

// New starts a fake on 127.0.0.1 with a random port.
func New(opts Options) *Server {
	if len(opts.Mechanisms) == 0 {
		opts.Mechanisms = []string{"PLAIN", "LOGIN"}
	}
	s := &Server{Options: opts, Host: "127.0.0.1"}
	s.cert, s.pool = selfSigned()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	s.ln = ln
	s.Port = ln.Addr().(*net.TCPAddr).Port
	s.wg.Add(1)
	go s.accept()
	return s
}

// Addr is host:port.
func (s *Server) Addr() string { return net.JoinHostPort(s.Host, strconv.Itoa(s.Port)) }

// CertPool trusts the fake's certificate.
func (s *Server) CertPool() *x509.CertPool { return s.pool }

// Close stops the fake and waits for its sessions to end.
func (s *Server) Close() {
	s.ln.Close()
	s.wg.Wait()
}

// Messages returns the accepted messages.
func (s *Server) Messages() []Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.messages)
}

// Sessions returns how many connections were made.
func (s *Server) Sessions() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessions
}

// AuthFailures returns how many sign-ins were refused.
func (s *Server) AuthFailures() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.authFails
}

// Violations returns the broken rules seen so far.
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

func (s *Server) accept() {
	defer s.wg.Done()
	for {
		c, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		s.sessions++
		s.mu.Unlock()
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.session(c)
		}()
	}
}

type session struct {
	s        *Server
	conn     net.Conn
	tp       *textproto.Conn
	tls      bool
	helo     bool
	authUser string
	authMech string
	from     string
	to       []string
	inMail   bool
}

func (s *Server) session(c net.Conn) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(30 * time.Second))
	ss := &session{s: s, conn: c}
	if s.ImplicitTLS {
		tc := tls.Server(c, &tls.Config{Certificates: []tls.Certificate{s.cert}, MinVersion: tls.VersionTLS12})
		if err := tc.Handshake(); err != nil {
			return
		}
		ss.conn, ss.tls = tc, true
	}
	ss.tp = textproto.NewConn(ss.conn)
	ss.reply(220, "fake.test ESMTP ready")
	for {
		line, err := ss.tp.ReadLine()
		if err != nil {
			return
		}
		verb, arg, _ := strings.Cut(line, " ")
		if !ss.handle(strings.ToUpper(verb), arg) {
			return
		}
	}
}

func (ss *session) reply(code int, lines ...string) {
	for i, l := range lines {
		sep := " "
		if i < len(lines)-1 {
			sep = "-"
		}
		_ = ss.tp.PrintfLine("%d%s%s", code, sep, l)
	}
}

func (ss *session) offersTLS() bool { return ss.s.STARTTLS && !ss.tls }

func (ss *session) handle(verb, arg string) bool {
	s := ss.s
	switch verb {
	case "EHLO":
		ss.helo, ss.inMail, ss.from, ss.to = true, false, "", nil
		lines := []string{"fake.test greets " + arg, "8BITMIME", "SIZE 10485760"}
		if ss.offersTLS() {
			lines = append(lines, "STARTTLS")
		}
		lines = append(lines, "AUTH "+strings.Join(s.Mechanisms, " "))
		ss.reply(250, lines...)
	case "HELO":
		ss.helo = true
		ss.reply(250, "fake.test")
	case "STARTTLS":
		if !ss.offersTLS() {
			ss.reply(502, "5.5.1 STARTTLS not offered")
			return true
		}
		ss.reply(220, "2.0.0 Ready to start TLS")
		tc := tls.Server(ss.conn, &tls.Config{Certificates: []tls.Certificate{s.cert}, MinVersion: tls.VersionTLS12})
		if err := tc.Handshake(); err != nil {
			return false
		}
		ss.conn, ss.tls, ss.helo = tc, true, false
		ss.tp = textproto.NewConn(tc)
		ss.authUser = ""
	case "AUTH":
		ss.auth(arg)
	case "MAIL":
		if ss.offersTLS() {
			s.violate("MAIL sent before STARTTLS, which the server offered")
		}
		if !ss.helo {
			ss.reply(503, "5.5.1 EHLO first")
			return true
		}
		if s.User != "" && ss.authUser == "" {
			ss.reply(530, "5.7.0 Authentication required")
			return true
		}
		addr, ok := path(arg, "FROM:")
		if !ok {
			ss.reply(501, "5.5.4 Syntax: MAIL FROM:<address>")
			return true
		}
		ss.inMail, ss.from, ss.to = true, addr, nil
		ss.reply(250, "2.1.0 OK")
	case "RCPT":
		if !ss.inMail {
			ss.reply(503, "5.5.1 MAIL first")
			return true
		}
		addr, ok := path(arg, "TO:")
		if !ok {
			ss.reply(501, "5.5.4 Syntax: RCPT TO:<address>")
			return true
		}
		if slices.Contains(s.RejectRcpt, strings.ToLower(addr)) {
			ss.reply(550, "5.1.1 <"+addr+">: Recipient address rejected: User unknown")
			return true
		}
		ss.to = append(ss.to, addr)
		ss.reply(250, "2.1.5 OK")
	case "DATA":
		if len(ss.to) == 0 {
			ss.reply(503, "5.5.1 RCPT first")
			return true
		}
		ss.reply(354, "End data with <CR><LF>.<CR><LF>")
		data, err := ss.readData()
		if err != nil {
			return false
		}
		ss.check(data)
		s.mu.Lock()
		s.messages = append(s.messages, Message{From: ss.from, To: ss.to, Data: data, TLS: ss.tls, AuthUser: ss.authUser, AuthMech: ss.authMech})
		s.mu.Unlock()
		ss.inMail, ss.from, ss.to = false, "", nil
		ss.reply(250, "2.0.0 OK queued as FAKE")
	case "RSET":
		ss.inMail, ss.from, ss.to = false, "", nil
		ss.reply(250, "2.0.0 OK")
	case "NOOP":
		ss.reply(250, "2.0.0 OK")
	case "QUIT":
		ss.reply(221, "2.0.0 Bye")
		return false
	default:
		ss.reply(502, "5.5.2 Command not recognised")
	}
	return true
}

func path(arg, prefix string) (string, bool) {
	if !strings.HasPrefix(strings.ToUpper(arg), prefix) {
		return "", false
	}
	rest := strings.TrimSpace(arg[len(prefix):])
	if !strings.HasPrefix(rest, "<") {
		return "", false
	}
	end := strings.Index(rest, ">")
	if end < 0 {
		return "", false
	}
	return rest[1:end], true
}

func (ss *session) auth(arg string) {
	s := ss.s
	if ss.offersTLS() {
		s.violate("AUTH sent before STARTTLS, which the server offered")
	}
	mech, initial, _ := strings.Cut(arg, " ")
	mech = strings.ToUpper(mech)
	if !slices.Contains(s.Mechanisms, mech) {
		ss.reply(504, "5.5.4 Unrecognized authentication type")
		return
	}
	var user, pass string
	switch mech {
	case "PLAIN":
		if initial == "" {
			ss.reply(334, "")
			l, err := ss.tp.ReadLine()
			if err != nil {
				return
			}
			initial = l
		}
		raw, err := base64.StdEncoding.DecodeString(initial)
		parts := strings.Split(string(raw), "\x00")
		if err != nil || len(parts) != 3 {
			ss.reply(501, "5.5.2 Bad PLAIN response")
			return
		}
		user, pass = parts[1], parts[2]
	case "LOGIN":
		ss.reply(334, base64.StdEncoding.EncodeToString([]byte("Username:")))
		l, err := ss.tp.ReadLine()
		if err != nil {
			return
		}
		u, err := base64.StdEncoding.DecodeString(l)
		if err != nil {
			ss.reply(501, "5.5.2 Bad base64")
			return
		}
		ss.reply(334, base64.StdEncoding.EncodeToString([]byte("Password:")))
		l, err = ss.tp.ReadLine()
		if err != nil {
			return
		}
		p, err := base64.StdEncoding.DecodeString(l)
		if err != nil {
			ss.reply(501, "5.5.2 Bad base64")
			return
		}
		user, pass = string(u), string(p)
	default:
		ss.reply(504, "5.5.4 Unrecognized authentication type")
		return
	}
	if s.User == "" || user != s.User || pass != s.Password {
		s.mu.Lock()
		s.authFails++
		s.mu.Unlock()
		ss.reply(535, "5.7.8 Authentication credentials invalid")
		return
	}
	ss.authUser, ss.authMech = user, mech
	ss.reply(235, "2.7.0 Authentication successful")
}

// readData reads the DATA section raw (so line ends can be checked) and
// undoes dot-stuffing.
func (ss *session) readData() ([]byte, error) {
	r := ss.tp.R
	var out bytes.Buffer
	for {
		line, err := r.ReadBytes('\n')
		if err != nil {
			return nil, err
		}
		if !bytes.HasSuffix(line, []byte("\r\n")) {
			ss.s.violate("DATA line %q ends in a bare LF", shorten(line))
		}
		if string(line) == ".\r\n" || string(line) == ".\n" {
			return out.Bytes(), nil
		}
		if bytes.HasPrefix(line, []byte(".")) {
			line = line[1:]
		}
		out.Write(line)
	}
}

func shorten(b []byte) string {
	if len(b) > 40 {
		return string(b[:40]) + "…"
	}
	return string(b)
}

// check records broken message rules.
func (ss *session) check(data []byte) {
	s := ss.s
	for _, b := range data {
		if b >= 0x80 {
			s.violate("the message has 8-bit bytes; headers need RFC 2047 words and the body a 7-bit transfer encoding")
			break
		}
	}
	head, _, found := bytes.Cut(data, []byte("\r\n\r\n"))
	if !found {
		s.violate("the message has no blank line after the headers")
	}
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		if len(sc.Bytes()) > 998 {
			s.violate("a message line is longer than 998 characters")
			break
		}
	}
	for _, h := range []string{"From", "To", "Subject", "Date", "Message-ID", "MIME-Version", "Content-Type"} {
		if !bytes.Contains(append([]byte("\r\n"), head...), []byte("\r\n"+h+": ")) {
			s.violate("the message has no %s header", h)
		}
	}
}

// selfSigned makes a throwaway certificate for 127.0.0.1 and localhost.
func selfSigned() (tls.Certificate, *x509.CertPool) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "smtptest"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:              []string{"localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		panic(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		panic(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: cert}, pool
}
