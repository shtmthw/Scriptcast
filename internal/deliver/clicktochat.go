package deliver

import (
	"net/url"
	"strings"
)

// ChatLink is the click-to-chat link that opens WhatsApp on a chat with p
// and text already typed; the user presses Send. native picks the
// whatsapp:// link for the macOS WhatsApp app; otherwise it is a wa.me
// link, which opens the app or WhatsApp Web (the only option on Linux).
func ChatLink(p Phone, text string, native bool) string {
	t := encodeText(text)
	if native {
		return "whatsapp://send?phone=" + p.Digits() + "&text=" + t
	}
	return "https://wa.me/" + p.Digits() + "?text=" + t
}

// encodeText percent-encodes text for a link query. Spaces become %20, not
// +, which some WhatsApp clients show literally.
func encodeText(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}

// Render fills the message_template: {title} and {link} are replaced in a
// single pass, so a title that contains "{link}" stays as written.
func Render(template, title, link string) string {
	return strings.NewReplacer("{title}", title, "{link}", link).Replace(template)
}
