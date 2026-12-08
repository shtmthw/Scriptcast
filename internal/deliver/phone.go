package deliver

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/shtmthw/scriptcast/internal/events"
)

// Phone is a WhatsApp number in international form.
type Phone struct {
	// E164 is a plus sign, the country code and the number: +8801712345678.
	// The Cloud API's "to" takes this form; without the plus, Meta prepends
	// the business number's own country code.
	E164 string
	// Input is the number as the user wrote it.
	Input string
}

// Digits is the country code and number with no plus sign, as wa.me and
// whatsapp://send links take it.
func (p Phone) Digits() string { return strings.TrimPrefix(p.E164, "+") }

func (p Phone) String() string { return p.E164 }

// E.164 allows at most 15 digits after the plus. The shortest numbers in
// use (Niue, +683 and 4 digits) have 7.
const (
	minPhoneDigits = 7
	maxPhoneDigits = 15
)

// PhoneError is a WhatsApp number that cannot be used. Its code is
// phone_invalid.
type PhoneError struct {
	Input  string
	Reason string
}

func (e *PhoneError) Error() string {
	return fmt.Sprintf("WhatsApp number %q %s", e.Input, e.Reason)
}

// Code returns the GUI error code.
func (e *PhoneError) Code() string { return events.CodePhoneInvalid }

// NormalizePhone turns a number as people write it into E.164:
//
//	+880 1712-345678     international, kept as is
//	00880 1712 345678    00 is the international prefix: +8801712345678
//	01712345678          national: the leading 0 is dropped and the
//	                     default country code (for example 880) goes
//	                     in front; without one this is an error
//
// Spaces, hyphens, dots, slashes, brackets and a "(0)" after the country
// code are ignored, and digits in any script (Bengali, Devanagari, ...)
// count. A number with no +, 00 or 0 in front is refused rather than
// guessed at: it could be a full international number or a national one
// missing its 0, and the wrong guess messages a stranger.
//
// defaultCC is the default_country_code setting: 1 to 3 digits, "" when
// unset; a leading + is ignored.
func NormalizePhone(input, defaultCC string) (Phone, error) {
	bad := func(reason string) (Phone, error) {
		return Phone{}, &PhoneError{Input: input, Reason: reason}
	}
	s := strings.TrimSpace(input)
	if s == "" {
		return bad("is empty")
	}
	s = strings.ReplaceAll(s, "(0)", "")
	s = strings.ReplaceAll(s, "（0）", "")

	var b strings.Builder
	plus := false
	for _, r := range s {
		switch {
		case r == '+' || r == '＋':
			if plus || b.Len() > 0 {
				return bad("has a + that is not at the start")
			}
			plus = true
		case isSeparator(r):
		default:
			d, ok := digitValue(r)
			if !ok {
				return bad(fmt.Sprintf("contains %q; use only digits, spaces, hyphens and a leading +", r))
			}
			b.WriteByte(byte('0' + d))
		}
	}
	digits := b.String()
	if digits == "" {
		return bad("has no digits")
	}

	switch {
	case plus:
		// Already international.
	case strings.HasPrefix(digits, "00"):
		digits = digits[2:]
	case strings.HasPrefix(digits, "0"):
		cc := strings.TrimPrefix(strings.TrimSpace(defaultCC), "+")
		if cc == "" {
			return bad("starts with 0, so it needs the Default country code setting (for example 880). Set it in Settings, General, or write the number with + and the country code")
		}
		if !isCountryCode(cc) {
			return bad(fmt.Sprintf("starts with 0, but the Default country code %q is not 1 to 3 digits", defaultCC))
		}
		digits = cc + digits[1:]
	default:
		return bad("has no country code. Write it with + and the country code, for example +8801712345678, or with a leading 0 and the Default country code setting")
	}

	switch {
	case strings.HasPrefix(digits, "0"):
		return bad("has a country code that starts with 0")
	case len(digits) < minPhoneDigits:
		return bad("is too short to be a phone number with its country code")
	case len(digits) > maxPhoneDigits:
		return bad(fmt.Sprintf("is too long: a phone number has at most %d digits with its country code", maxPhoneDigits))
	}
	return Phone{E164: "+" + digits, Input: input}, nil
}

func isSeparator(r rune) bool {
	switch r {
	case '-', '.', '/', '(', ')', '（', '）':
		return true
	}
	return unicode.IsSpace(r) || unicode.Is(unicode.Pd, r) || r == '‎' || r == '‏'
}

// digitValue returns the value of a decimal digit in any script. Unicode
// encodes each script's digits as one run of ten, zero first, and the
// Nd ranges in the unicode package start at such a zero.
func digitValue(r rune) (int, bool) {
	if r >= '0' && r <= '9' {
		return int(r - '0'), true
	}
	if !unicode.Is(unicode.Nd, r) {
		return 0, false
	}
	for _, rg := range unicode.Nd.R16 {
		if lo, hi := rune(rg.Lo), rune(rg.Hi); r >= lo && r <= hi && rg.Stride == 1 {
			return int(r-lo) % 10, true
		}
	}
	for _, rg := range unicode.Nd.R32 {
		if lo, hi := rune(rg.Lo), rune(rg.Hi); r >= lo && r <= hi && rg.Stride == 1 {
			return int(r-lo) % 10, true
		}
	}
	return 0, false
}

func isCountryCode(cc string) bool {
	if len(cc) < 1 || len(cc) > 3 || cc[0] == '0' {
		return false
	}
	for _, c := range cc {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}
