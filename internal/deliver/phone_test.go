package deliver

import (
	"errors"
	"strings"
	"testing"
	"unicode"

	"github.com/shtmthw/scriptcast/internal/events"
)

// "Done when": +880…, 00880… and 017… with and without a default country code.
func TestNormalizePhone(t *testing.T) {
	const want = "+8801712345678"
	cases := []struct {
		in, cc string
		want   string // "" means an error
		errHas string
	}{
		// +880…
		{"+8801712345678", "", want, ""},
		{"+8801712345678", "880", want, ""},
		{"+8801712345678", "91", want, ""}, // a default code never touches a + number
		{"+880 1712-345678", "", want, ""},
		{"+880 (171) 234-5678", "", want, ""},
		{"  +880.1712.345.678  ", "", want, ""},
		{"＋8801712345678", "", want, ""}, // fullwidth plus
		// 00880…
		{"008801712345678", "", want, ""},
		{"008801712345678", "880", want, ""},
		{"00880 1712 345678", "", want, ""},
		{"00 880 1712-345678", "91", want, ""},
		// 017…
		{"01712345678", "880", want, ""},
		{"01712345678", "+880", want, ""},
		{"017-1234-5678", "880", want, ""},
		{"0171 234 5678", " 880 ", want, ""},
		{"01712345678", "", "", "starts with 0, so it needs the Default country code setting (for example 880)"},
		{"017-1234-5678", "", "", "Default country code"},
		// Digits in other scripts.
		{"০১৭১২৩৪৫৬৭৮", "880", want, ""},       // Bengali
		{"+৮৮০১৭১২৩৪৫৬৭৮", "", want, ""},       // Bengali with +
		{"०१७१२३४५६७८", "880", want, ""},       // Devanagari
		{"\u200e+8801712345678", "", want, ""}, // copied with a direction mark
		{"++8801712345678", "", "", "+ that is not at the start"},
		// Other countries.
		{"+44 (0)20 7946 0018", "", "+442079460018", ""},
		{"07700 900123", "44", "+447700900123", ""},
		{"+1 (415) 555-0100", "", "+14155550100", ""},
		{"+6834001", "", "+6834001", ""}, // Niue: 7 digits
		// Refused.
		{"8801712345678", "880", "", "has no country code"},
		{"1712345678", "880", "", "has no country code"},
		{"", "880", "", "is empty"},
		{"   ", "880", "", "is empty"},
		{"+", "", "", "has no digits"},
		{"+880-17123-4567x8", "", "", "contains 'x'"},
		{"880+1712345678", "", "", "+ that is not at the start"},
		{"+0880171234567", "", "", "country code that starts with 0"},
		{"0001712345678", "880", "", "country code that starts with 0"},
		{"+88017", "", "", "too short"},
		{"+8801712345678901", "", "", "too long"},
		{"01712345678", "0880", "", "is not 1 to 3 digits"},
		{"01712345678", "8800", "", "is not 1 to 3 digits"},
		{"+880 1712 345678; rm -rf /", "", "", "contains ';'"},
	}
	for _, tc := range cases {
		p, err := NormalizePhone(tc.in, tc.cc)
		if tc.want != "" {
			if err != nil || p.E164 != tc.want {
				t.Errorf("NormalizePhone(%q, %q) = %q, %v; want %q", tc.in, tc.cc, p.E164, err, tc.want)
				continue
			}
			if p.Input != tc.in || p.Digits() != strings.TrimPrefix(tc.want, "+") {
				t.Errorf("NormalizePhone(%q) = %+v, digits %q", tc.in, p, p.Digits())
			}
			continue
		}
		var pe *PhoneError
		if !errors.As(err, &pe) {
			t.Errorf("NormalizePhone(%q, %q) = %q, %v; want a *PhoneError", tc.in, tc.cc, p.E164, err)
			continue
		}
		if !strings.Contains(err.Error(), tc.errHas) {
			t.Errorf("NormalizePhone(%q, %q) error %q, want it to contain %q", tc.in, tc.cc, err, tc.errHas)
		}
		if pe.Code() != events.CodePhoneInvalid {
			t.Errorf("code %q", pe.Code())
		}
	}
}

// The plan: "Without it, fail with a message that says exactly that."
func TestLeadingZeroWithoutCountryCodeSaysSo(t *testing.T) {
	_, err := NormalizePhone("01712345678", "")
	want := `WhatsApp number "01712345678" starts with 0, so it needs the Default country code setting (for example 880). Set it in Settings, General, or write the number with + and the country code`
	if err == nil || err.Error() != want {
		t.Errorf("error = %v\nwant   %s", err, want)
	}
}

// digitValue relies on every Nd range starting at a zero, ten digits a run.
func TestDigitValueCoversEveryScript(t *testing.T) {
	check := func(lo, hi, stride uint32) {
		if stride != 1 || (hi-lo+1)%10 != 0 {
			t.Errorf("Nd range %#x-%#x stride %d is not whole runs of ten", lo, hi, stride)
		}
		for r := lo; r <= hi; r++ {
			d, ok := digitValue(rune(r))
			if !ok || d != int(r-lo)%10 {
				t.Errorf("digitValue(%#x) = %d, %v", r, d, ok)
			}
		}
	}
	for _, r := range unicode.Nd.R16 {
		check(uint32(r.Lo), uint32(r.Hi), uint32(r.Stride))
	}
	for _, r := range unicode.Nd.R32 {
		check(r.Lo, r.Hi, r.Stride)
	}
	for _, r := range "a+-٫" {
		if _, ok := digitValue(r); ok {
			t.Errorf("digitValue(%q) ok", r)
		}
	}
}
