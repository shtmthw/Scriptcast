// Package config loads and saves the non-secret settings file:
// ~/Library/Application Support/Scriptcast/config.json on macOS and
// ~/.config/scriptcast/config.json (or $XDG_CONFIG_HOME/scriptcast) on Linux.
// The file is 0600 in a 0700 directory. Secrets never go here.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// FileName is the settings file inside Dir.
const FileName = "config.json"

// Allowed values of the enumerated settings.
const (
	ShareAuto           = "auto"
	ShareAnyoneWithLink = "anyone_with_link"
	SharePrivate        = "private"

	WhatsAppClickToChat = "click_to_chat"
	WhatsAppCloudAPI    = "cloud_api"

	EmailDriveInvite = "drive_invite"
	EmailSMTP        = "smtp"
)

// Config holds every setting from docs/PLAN.md, in the plan's order.
type Config struct {
	ElevenModel        string `json:"eleven_model"`
	ElevenVoice        string `json:"eleven_voice"`
	ElevenOutputFormat string `json:"eleven_output_format"`
	GoogleClientID     string `json:"google_client_id"`
	DriveParentFolder  string `json:"drive_parent_folder"`
	DriveFullAccess    bool   `json:"drive_full_access"`
	ShareMode          string `json:"share_mode"`
	SaveLocalCopy      bool   `json:"save_local_copy"`
	WhatsAppMode       string `json:"whatsapp_mode"`
	WAPhoneNumberID    string `json:"wa_phone_number_id"`
	WATemplate         string `json:"wa_template"`
	WATemplateLang     string `json:"wa_template_lang"`
	WAAPIVersion       string `json:"wa_api_version"`
	DefaultCountryCode string `json:"default_country_code"`
	EmailMode          string `json:"email_mode"`
	SMTPHost           string `json:"smtp_host"`
	SMTPPort           int    `json:"smtp_port"`
	SMTPUser           string `json:"smtp_user"`
	SMTPFrom           string `json:"smtp_from"`
	MessageTemplate    string `json:"message_template"`
}

// Defaults returns the settings used when a key is absent from the file.
// Empty strings mean "not set": no voice override (use the file's), My Drive
// root, no default country code, no SMTP server.
func Defaults() Config {
	return Config{
		ElevenModel:        "eleven_multilingual_v2",
		ElevenOutputFormat: "mp3_44100_128",
		ShareMode:          ShareAuto,
		SaveLocalCopy:      true,
		WhatsAppMode:       WhatsAppClickToChat,
		WATemplate:         "voiceover_ready",
		WATemplateLang:     "en",
		WAAPIVersion:       "v26.0",
		EmailMode:          EmailDriveInvite,
		SMTPPort:           587,
		MessageTemplate:    `The voiceover for "{title}" is ready: {link}`,
	}
}

// Dir returns the per-user Scriptcast config directory.
func Dir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("cannot find the user config directory: %w", err)
	}
	return dirFor(runtime.GOOS, base), nil
}

func dirFor(goos, base string) string {
	if goos == "darwin" {
		return filepath.Join(base, "Scriptcast")
	}
	return filepath.Join(base, "scriptcast")
}

// Path returns the settings file path.
func Path() (string, error) {
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, FileName), nil
}

// field describes one setting. check validates a non-empty string form and
// returns it normalised.
type field struct {
	key   string
	get   func(*Config) string
	set   func(*Config, string) error
	check func(string) (string, error)
}

var fields = []field{
	str("eleven_model", func(c *Config) *string { return &c.ElevenModel }, pattern(`^[A-Za-z0-9_.-]+$`, "a model ID such as eleven_multilingual_v2")),
	str("eleven_voice", func(c *Config) *string { return &c.ElevenVoice }, singleLine),
	str("eleven_output_format", func(c *Config) *string { return &c.ElevenOutputFormat }, pattern(`^mp3_[0-9]{4,5}_[0-9]{2,3}$`, "an MP3 format such as mp3_44100_128")),
	str("google_client_id", func(c *Config) *string { return &c.GoogleClientID }, pattern(`^\S+$`, "an OAuth client ID with no spaces")),
	str("drive_parent_folder", func(c *Config) *string { return &c.DriveParentFolder }, pattern(`^[A-Za-z0-9_-]+$`, "a Drive folder ID")),
	boolean("drive_full_access", func(c *Config) *bool { return &c.DriveFullAccess }),
	str("share_mode", func(c *Config) *string { return &c.ShareMode }, oneOf(ShareAuto, ShareAnyoneWithLink, SharePrivate)),
	boolean("save_local_copy", func(c *Config) *bool { return &c.SaveLocalCopy }),
	str("whatsapp_mode", func(c *Config) *string { return &c.WhatsAppMode }, oneOf(WhatsAppClickToChat, WhatsAppCloudAPI)),
	str("wa_phone_number_id", func(c *Config) *string { return &c.WAPhoneNumberID }, pattern(`^[0-9]+$`, "the numeric phone number ID from WhatsApp Manager")),
	str("wa_template", func(c *Config) *string { return &c.WATemplate }, pattern(`^[a-z0-9_]+$`, "a template name in lower case, digits and underscores")),
	str("wa_template_lang", func(c *Config) *string { return &c.WATemplateLang }, pattern(`^[a-z]{2,3}(_[A-Z]{2})?$`, "a language code such as en or en_US")),
	str("wa_api_version", func(c *Config) *string { return &c.WAAPIVersion }, pattern(`^v[0-9]+\.[0-9]+$`, "a Graph API version such as v26.0")),
	str("default_country_code", func(c *Config) *string { return &c.DefaultCountryCode }, countryCode),
	str("email_mode", func(c *Config) *string { return &c.EmailMode }, oneOf(EmailDriveInvite, EmailSMTP)),
	str("smtp_host", func(c *Config) *string { return &c.SMTPHost }, pattern(`^\S+$`, "a host name with no spaces")),
	integer("smtp_port", func(c *Config) *int { return &c.SMTPPort }, 1, 65535),
	str("smtp_user", func(c *Config) *string { return &c.SMTPUser }, singleLine),
	str("smtp_from", func(c *Config) *string { return &c.SMTPFrom }, singleLine),
	str("message_template", func(c *Config) *string { return &c.MessageTemplate }, messageTemplate),
}

// Keys returns every setting name in the plan's order.
func Keys() []string {
	keys := make([]string, len(fields))
	for i, f := range fields {
		keys[i] = f.key
	}
	return keys
}

func lookup(key string) (field, bool) {
	for _, f := range fields {
		if f.key == key {
			return f, true
		}
	}
	return field{}, false
}

// UnknownKeyError is returned by Set for a key that is not a setting.
type UnknownKeyError struct{ Key string }

func (e *UnknownKeyError) Error() string {
	return fmt.Sprintf("unknown setting %q (settings: %s)", e.Key, strings.Join(Keys(), ", "))
}

// Get returns a setting as a string.
func (c *Config) Get(key string) (string, bool) {
	f, ok := lookup(key)
	if !ok {
		return "", false
	}
	return f.get(c), true
}

// Set validates and stores one setting. An empty value restores the default.
// On error c is unchanged, and the error never repeats the value of an
// unknown key (it may be a secret typed in the wrong place).
func (c *Config) Set(key, value string) error {
	f, ok := lookup(key)
	if !ok {
		return &UnknownKeyError{Key: key}
	}
	if value == "" {
		d := Defaults()
		value = f.get(&d)
	}
	if value != "" {
		v, err := f.check(value)
		if err != nil {
			return fmt.Errorf("%s: %w", key, err)
		}
		value = v
	}
	return f.set(c, value)
}

// Validate checks every setting.
func (c *Config) Validate() error {
	for _, f := range fields {
		if v := f.get(c); v != "" {
			if _, err := f.check(v); err != nil {
				return fmt.Errorf("%s: %w", f.key, err)
			}
		} else if d := Defaults(); f.get(&d) != "" {
			return fmt.Errorf("%s must not be empty", f.key)
		}
	}
	return nil
}

// Load reads the settings file. A missing file gives Defaults. Keys absent
// from the file keep their defaults; unknown keys produce warnings.
func Load(path string) (Config, []string, error) {
	c := Defaults()
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil, nil
	}
	if err != nil {
		return c, nil, fmt.Errorf("cannot read %s: %w", path, err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return c, nil, fmt.Errorf("%s is not valid JSON: %w", path, err)
	}
	var warnings []string
	for k := range raw {
		if _, ok := lookup(k); !ok {
			warnings = append(warnings, fmt.Sprintf("%s: unknown setting %q is ignored", path, k))
		}
	}
	sort.Strings(warnings)
	if err := json.Unmarshal(data, &c); err != nil {
		return Defaults(), nil, fmt.Errorf("%s has a value of the wrong type: %w", path, err)
	}
	if err := c.Validate(); err != nil {
		return Defaults(), nil, fmt.Errorf("%s: %w", path, err)
	}
	return c, warnings, nil
}

// Save validates c and writes it with WritePrivate.
func Save(path string, c Config) error {
	if err := c.Validate(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return WritePrivate(path, append(data, '\n'))
}

// WritePrivate atomically replaces path with data, as a 0600 file in a 0700
// directory (created if needed, tightened if it already exists).
func WritePrivate(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp) // no-op after a successful rename
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Field constructors and validators.

func str(key string, p func(*Config) *string, check func(string) (string, error)) field {
	return field{
		key:   key,
		get:   func(c *Config) string { return *p(c) },
		set:   func(c *Config, v string) error { *p(c) = v; return nil },
		check: check,
	}
}

func boolean(key string, p func(*Config) *bool) field {
	return field{
		key: key,
		get: func(c *Config) string { return strconv.FormatBool(*p(c)) },
		set: func(c *Config, v string) error {
			b, err := parseBool(v)
			if err != nil {
				return err
			}
			*p(c) = b
			return nil
		},
		check: func(v string) (string, error) {
			b, err := parseBool(v)
			return strconv.FormatBool(b), err
		},
	}
}

func parseBool(v string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "true", "yes", "on", "1":
		return true, nil
	case "false", "no", "off", "0":
		return false, nil
	}
	return false, errors.New("must be true or false")
}

func integer(key string, p func(*Config) *int, lo, hi int) field {
	check := func(v string) (string, error) {
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil || n < lo || n > hi {
			return "", fmt.Errorf("must be a whole number from %d to %d", lo, hi)
		}
		return strconv.Itoa(n), nil
	}
	return field{
		key: key,
		get: func(c *Config) string { return strconv.Itoa(*p(c)) },
		set: func(c *Config, v string) error {
			n, err := strconv.Atoi(v)
			if err != nil {
				return err
			}
			*p(c) = n
			return nil
		},
		check: check,
	}
}

func oneOf(allowed ...string) func(string) (string, error) {
	return func(v string) (string, error) {
		if slices.Contains(allowed, v) {
			return v, nil
		}
		return "", fmt.Errorf("must be one of %s", strings.Join(allowed, ", "))
	}
}

func pattern(expr, what string) func(string) (string, error) {
	re := regexp.MustCompile(expr)
	return func(v string) (string, error) {
		if !re.MatchString(v) {
			return "", errors.New("must be " + what)
		}
		return v, nil
	}
}

func singleLine(v string) (string, error) {
	if strings.ContainsAny(v, "\r\n\x00") {
		return "", errors.New("must be a single line")
	}
	return v, nil
}

var countryCodeRE = regexp.MustCompile(`^[1-9][0-9]{0,2}$`)

func countryCode(v string) (string, error) {
	v = strings.TrimPrefix(strings.TrimSpace(v), "+")
	if !countryCodeRE.MatchString(v) {
		return "", errors.New("must be a country calling code of 1 to 3 digits, such as 880")
	}
	return v, nil
}

func messageTemplate(v string) (string, error) {
	if strings.ContainsRune(v, 0) {
		return "", errors.New("must not contain NUL")
	}
	if !strings.Contains(v, "{link}") {
		return "", errors.New("must contain {link}")
	}
	return v, nil
}
