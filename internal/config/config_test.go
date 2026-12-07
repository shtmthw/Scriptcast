package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// The 20 keys listed in docs/PLAN.md "Core CLI contract", in that order.
var planKeys = []string{
	"eleven_model", "eleven_voice", "eleven_output_format", "google_client_id", "drive_parent_folder",
	"drive_full_access", "share_mode", "save_local_copy", "whatsapp_mode", "wa_phone_number_id",
	"wa_template", "wa_template_lang", "wa_api_version", "default_country_code", "email_mode",
	"smtp_host", "smtp_port", "smtp_user", "smtp_from", "message_template",
}

func TestKeysMatchPlan(t *testing.T) {
	if got := Keys(); !slices.Equal(got, planKeys) {
		t.Errorf("Keys() = %v\nwant %v", got, planKeys)
	}
	data, err := json.Marshal(Defaults())
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	if len(m) != len(planKeys) {
		t.Errorf("JSON has %d keys, want %d: %s", len(m), len(planKeys), data)
	}
	for _, k := range planKeys {
		if _, ok := m[k]; !ok {
			t.Errorf("JSON is missing %q", k)
		}
	}
}

func TestDefaults(t *testing.T) {
	d := Defaults()
	checks := map[string]string{
		"eleven_model":         "eleven_multilingual_v2",
		"eleven_voice":         "",
		"eleven_output_format": "mp3_44100_128",
		"drive_parent_folder":  "",
		"drive_full_access":    "false",
		"share_mode":           "auto",
		"save_local_copy":      "true",
		"whatsapp_mode":        "click_to_chat",
		"wa_template":          "voiceover_ready",
		"wa_template_lang":     "en",
		"wa_api_version":       "v26.0",
		"default_country_code": "",
		"email_mode":           "drive_invite",
		"smtp_port":            "587",
		"message_template":     `The voiceover for "{title}" is ready: {link}`,
	}
	for k, want := range checks {
		got, ok := d.Get(k)
		if !ok || got != want {
			t.Errorf("default %s = %q (known %v), want %q", k, got, ok, want)
		}
	}
	if err := d.Validate(); err != nil {
		t.Errorf("defaults do not validate: %v", err)
	}
}

func TestLoadMissingFileGivesDefaults(t *testing.T) {
	c, warns, err := Load(filepath.Join(t.TempDir(), "nope", FileName))
	if err != nil || len(warns) != 0 {
		t.Fatalf("Load: %v %v", err, warns)
	}
	if c != Defaults() {
		t.Errorf("got %+v", c)
	}
}

func TestSaveLoadRoundTripAndPermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "scriptcast")
	path := filepath.Join(dir, FileName)
	c := Defaults()
	for k, v := range map[string]string{
		"eleven_model": "eleven_v3", "share_mode": "private", "smtp_port": "465",
		"save_local_copy": "no", "default_country_code": "+880", "message_template": "{title}\n{link}",
	} {
		if err := c.Set(k, v); err != nil {
			t.Fatalf("Set(%s, %s): %v", k, v, err)
		}
	}
	if err := Save(path, c); err != nil {
		t.Fatal(err)
	}
	got, warns, err := Load(path)
	if err != nil || len(warns) != 0 {
		t.Fatalf("Load: %v %v", err, warns)
	}
	if got != c {
		t.Errorf("round trip:\n got %+v\nwant %+v", got, c)
	}
	if got.DefaultCountryCode != "880" {
		t.Errorf("country code not normalised: %q", got.DefaultCountryCode)
	}
	assertMode(t, path, 0o600)
	assertMode(t, dir, 0o700)
	leftovers, _ := filepath.Glob(filepath.Join(dir, ".*tmp*"))
	if len(leftovers) != 0 {
		t.Errorf("temp files left behind: %v", leftovers)
	}
}

func TestSaveTightensExistingDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "scriptcast")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, FileName)
	if err := os.WriteFile(path, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Save(path, Defaults()); err != nil {
		t.Fatal(err)
	}
	assertMode(t, dir, 0o700)
	assertMode(t, path, 0o600)
}

func TestSetValidation(t *testing.T) {
	cases := []struct {
		key, value string
		ok         bool
	}{
		{"eleven_model", "eleven_flash_v2_5", true},
		{"eleven_model", "has space", false},
		{"eleven_voice", "Rachel - calm", true},
		{"eleven_voice", "21m00Tcm4TlvDq8ikWAM", true},
		{"eleven_voice", "two\nlines", false},
		{"eleven_output_format", "mp3_22050_32", true},
		{"eleven_output_format", "pcm_16000", false},
		{"drive_full_access", "true", true},
		{"drive_full_access", "on", true},
		{"drive_full_access", "maybe", false},
		{"share_mode", "anyone_with_link", true},
		{"share_mode", "public", false},
		{"whatsapp_mode", "cloud_api", true},
		{"whatsapp_mode", "web", false},
		{"wa_phone_number_id", "106540352242922", true},
		{"wa_phone_number_id", "+880", false},
		{"wa_template", "voiceover_ready", true},
		{"wa_template", "Voiceover Ready", false},
		{"wa_template_lang", "en_US", true},
		{"wa_template_lang", "english", false},
		{"wa_api_version", "v27.0", true},
		{"wa_api_version", "26", false},
		{"default_country_code", "880", true},
		{"default_country_code", "+1", true},
		{"default_country_code", "0880", false},
		{"default_country_code", "8801", false},
		{"email_mode", "smtp", true},
		{"email_mode", "gmail", false},
		{"smtp_host", "smtp.gmail.com", true},
		{"smtp_host", "smtp gmail", false},
		{"smtp_port", "465", true},
		{"smtp_port", "0", false},
		{"smtp_port", "70000", false},
		{"smtp_port", "abc", false},
		{"message_template", "Ready: {link}", true},
		{"message_template", "No link here", false},
	}
	for _, tc := range cases {
		c := Defaults()
		err := c.Set(tc.key, tc.value)
		if (err == nil) != tc.ok {
			t.Errorf("Set(%s, %q) err = %v, want ok=%v", tc.key, tc.value, err, tc.ok)
		}
		if err != nil && c != Defaults() {
			t.Errorf("failed Set(%s) still changed the config", tc.key)
		}
	}
}

func TestSetEmptyResetsToDefault(t *testing.T) {
	c := Defaults()
	if err := c.Set("share_mode", "private"); err != nil {
		t.Fatal(err)
	}
	if err := c.Set("smtp_port", "25"); err != nil {
		t.Fatal(err)
	}
	if err := c.Set("share_mode", ""); err != nil {
		t.Fatal(err)
	}
	if err := c.Set("smtp_port", ""); err != nil {
		t.Fatal(err)
	}
	if c != Defaults() {
		t.Errorf("not reset: %+v", c)
	}
}

func TestSetUnknownKey(t *testing.T) {
	c := Defaults()
	err := c.Set("elevenlabs_api_key", "sk_should_not_echo")
	var uk *UnknownKeyError
	if !errors.As(err, &uk) {
		t.Fatalf("want UnknownKeyError, got %v", err)
	}
	if strings.Contains(err.Error(), "sk_should_not_echo") {
		t.Errorf("error echoes the value: %v", err)
	}
}

func TestLoadWarnsOnUnknownKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	if err := os.WriteFile(path, []byte(`{"share_mode":"private","colour":"blue"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c, warns, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if c.ShareMode != "private" || c.ElevenModel != "eleven_multilingual_v2" {
		t.Errorf("got %+v", c)
	}
	if len(warns) != 1 || !strings.Contains(warns[0], "colour") {
		t.Errorf("warnings = %v", warns)
	}
}

func TestLoadRejectsBadFiles(t *testing.T) {
	for name, body := range map[string]string{
		"not json":   `{"share_mode":`,
		"wrong type": `{"smtp_port":"587"}`,
		"bad value":  `{"share_mode":"public"}`,
	} {
		path := filepath.Join(t.TempDir(), FileName)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := Load(path); err == nil {
			t.Errorf("%s: Load accepted %s", name, body)
		} else if !strings.Contains(err.Error(), path) {
			t.Errorf("%s: error does not name the file: %v", name, err)
		}
	}
}

func TestDirForEachOS(t *testing.T) {
	if got := dirFor("darwin", "/Users/a/Library/Application Support"); got != "/Users/a/Library/Application Support/Scriptcast" {
		t.Errorf("darwin: %s", got)
	}
	if got := dirFor("linux", "/home/a/.config"); got != "/home/a/.config/scriptcast" {
		t.Errorf("linux: %s", got)
	}
}

func TestPathUsesUserConfigDir(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("XDG_CONFIG_HOME only applies on Linux")
	}
	t.Setenv("XDG_CONFIG_HOME", "/tmp/xdg-test")
	p, err := Path()
	if err != nil || p != "/tmp/xdg-test/scriptcast/config.json" {
		t.Errorf("Path() = %q, %v", p, err)
	}
}

func assertMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := fi.Mode().Perm(); got != want {
		t.Errorf("%s mode = %o, want %o", path, got, want)
	}
}
