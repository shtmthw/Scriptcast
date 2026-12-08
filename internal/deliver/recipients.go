package deliver

import (
	"errors"
	"fmt"
	"net/mail"
	"strings"
)

// Recipients are the checked WhatsApp numbers and email addresses of one
// script, without repeats.
type Recipients struct {
	WhatsApp []Phone
	Email    []string
}

// Empty reports whether there is no one to send to.
func (r Recipients) Empty() bool { return len(r.WhatsApp) == 0 && len(r.Email) == 0 }

// EmailError is an email address that cannot be used. No GUI button fixes
// it, so it has no error code.
type EmailError struct {
	Input  string
	Reason string
}

func (e *EmailError) Error() string { return fmt.Sprintf("email address %q %s", e.Input, e.Reason) }

// ParseEmail checks one address and returns it bare ("Name <a@b.c>" gives
// "a@b.c").
func ParseEmail(input string) (string, error) {
	s := strings.TrimSpace(input)
	if s == "" {
		return "", &EmailError{Input: input, Reason: "is empty"}
	}
	if strings.ContainsAny(s, "\r\n\x00") {
		return "", &EmailError{Input: input, Reason: "contains a line break"}
	}
	a, err := mail.ParseAddress(s)
	if err != nil {
		return "", &EmailError{Input: input, Reason: "is not a valid address"}
	}
	local, domain, ok := strings.Cut(a.Address, "@")
	if !ok || local == "" || domain == "" || strings.HasPrefix(domain, "[") {
		return "", &EmailError{Input: input, Reason: "is not a valid address"}
	}
	return a.Address, nil
}

// ParseRecipients normalises the WhatsApp numbers (see NormalizePhone) and
// checks the email addresses. Repeats are dropped, keeping the first. When
// any recipient is invalid, the error lists every invalid one; it wraps a
// *PhoneError when a number is among them, so its code is phone_invalid.
func ParseRecipients(whatsapp, email []string, defaultCC string) (Recipients, error) {
	var r Recipients
	var errs []error
	seen := map[string]bool{}
	for _, n := range whatsapp {
		if strings.TrimSpace(n) == "" {
			continue
		}
		p, err := NormalizePhone(n, defaultCC)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if !seen[p.E164] {
			seen[p.E164] = true
			r.WhatsApp = append(r.WhatsApp, p)
		}
	}
	for _, e := range email {
		if strings.TrimSpace(e) == "" {
			continue
		}
		a, err := ParseEmail(e)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if key := strings.ToLower(a); !seen[key] {
			seen[key] = true
			r.Email = append(r.Email, a)
		}
	}
	if len(errs) > 0 {
		return r, &RecipientsError{Errs: errs}
	}
	return r, nil
}

// RecipientsError lists every invalid recipient.
type RecipientsError struct{ Errs []error }

func (e *RecipientsError) Error() string {
	msgs := make([]string, len(e.Errs))
	for i, err := range e.Errs {
		msgs[i] = err.Error()
	}
	return strings.Join(msgs, "; ")
}

func (e *RecipientsError) Unwrap() []error { return e.Errs }

// Code is phone_invalid when a WhatsApp number is invalid, else "".
func (e *RecipientsError) Code() string {
	var p *PhoneError
	if errors.As(e, &p) {
		return p.Code()
	}
	return ""
}
