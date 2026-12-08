package deliver

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/shtmthw/scriptcast/internal/config"
	"github.com/shtmthw/scriptcast/internal/secrets"
)

// TestLiveWhatsAppTemplate sends the configured template through the real
// WhatsApp Cloud API: the Phase 5 "Meta's test number delivers the
// template to your phone" check. It uses the saved settings
// (wa_phone_number_id, wa_template, wa_template_lang, wa_api_version,
// default_country_code) and the stored whatsapp_token (or
// SCRIPTCAST_SECRET_WHATSAPP_TOKEN), and is skipped unless
// SCRIPTCAST_LIVE_WHATSAPP_TO is set to your own number, which must be on
// the test number's allowed recipient list.
//
//	SCRIPTCAST_LIVE_WHATSAPP_TO=+8801XXXXXXXXX go test ./internal/deliver -run Live -v
//
// With wa_template=hello_world and wa_template_lang=en_US it works before
// voiceover_ready is approved. The test passes when Meta accepts the
// message; the check itself is that it arrives on the phone.
func TestLiveWhatsAppTemplate(t *testing.T) {
	to := os.Getenv("SCRIPTCAST_LIVE_WHATSAPP_TO")
	if to == "" {
		t.Skip("set SCRIPTCAST_LIVE_WHATSAPP_TO to your WhatsApp number to send a real template message")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	path, err := config.Path()
	if err != nil {
		t.Fatal(err)
	}
	cfg, _, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := config.Dir()
	if err != nil {
		t.Fatal(err)
	}
	store, err := secrets.Open(ctx, secrets.Options{FallbackDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	token, err := store.Get(ctx, secrets.WhatsAppToken)
	if err != nil {
		t.Fatalf("no WhatsApp token (%v); run: scriptcast secret set whatsapp_token", err)
	}
	p, err := NormalizePhone(to, cfg.DefaultCountryCode)
	if err != nil {
		t.Fatal(err)
	}
	c, err := NewCloudAPI(WhatsAppBaseURLFromEnv(), token, CloudAPISettings{
		PhoneNumberID: cfg.WAPhoneNumberID, Template: cfg.WATemplate, Language: cfg.WATemplateLang, APIVersion: cfg.WAAPIVersion,
	})
	if err != nil {
		t.Fatal(err)
	}
	c.Log = func(s string) { t.Log(s) }
	sent, err := c.SendTemplate(ctx, p, "Scriptcast live test", "https://drive.google.com/drive/my-drive")
	if err != nil {
		t.Fatalf("%v (code %q)", err, ErrorCode(err))
	}
	t.Logf("Meta accepted %q (%s) for %s: message ID %s, wa_id %s, status %q. Now check the phone.", cfg.WATemplate, cfg.WATemplateLang, p.E164, sent.MessageID, sent.WAID, sent.Status)
}
