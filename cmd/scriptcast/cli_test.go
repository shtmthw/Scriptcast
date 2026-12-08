package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/shtmthw/scriptcast/internal/buildinfo"
	"github.com/shtmthw/scriptcast/internal/config"
	"github.com/shtmthw/scriptcast/internal/secrets"
)

type harness struct {
	t     *testing.T
	dir   string
	mem   *secrets.Memory
	store *secrets.Store
	env   map[string]string
	// open replaces the browser; tests never open a real one.
	open func(url string) error
	// native is the macOS WhatsApp app check; nil means not installed.
	native func() bool
}

func newHarness(t *testing.T) *harness {
	h := &harness{t: t, dir: t.TempDir(), mem: secrets.NewMemory(), env: map[string]string{}}
	h.store = &secrets.Store{Backend: h.mem, LookupEnv: func(k string) (string, bool) { v, ok := h.env[k]; return v, ok }}
	return h
}

func (h *harness) configPath() string { return filepath.Join(h.dir, "scriptcast", "config.json") }

func (h *harness) run(stdin string, args ...string) (code int, stdout, stderr string) {
	return h.runCtx(context.Background(), stdin, args...)
}

func (h *harness) runCtx(ctx context.Context, stdin string, args ...string) (code int, stdout, stderr string) {
	var out, errb bytes.Buffer
	a := &app{
		stdin:       strings.NewReader(stdin),
		stdout:      &out,
		stderr:      &errb,
		stdinIsTTY:  func() bool { return false },
		configPath:  func() (string, error) { return h.configPath(), nil },
		openSecrets: func(context.Context) (*secrets.Store, error) { return h.store, nil },
		openURL: func(_ context.Context, u string) error {
			if h.open == nil {
				h.t.Errorf("a test tried to open a browser at %s", u)
				return errors.New("no browser in tests")
			}
			return h.open(u)
		},
		nativeWhatsApp: h.native,
	}
	code = a.main(ctx, args)
	return code, out.String(), errb.String()
}

type event struct {
	Type    string          `json:"type"`
	Code    string          `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
	OK      *bool           `json:"ok"`
}

// decodeEvents fails unless every stdout line is one JSON event.
func decodeEvents(t *testing.T, stdout string) []event {
	t.Helper()
	var evs []event
	for _, line := range strings.Split(strings.TrimSuffix(stdout, "\n"), "\n") {
		var e event
		if err := json.Unmarshal([]byte(line), &e); err != nil || e.Type == "" {
			t.Fatalf("stdout line is not an event: %q (%v)", line, err)
		}
		evs = append(evs, e)
	}
	return evs
}

func lastDone(t *testing.T, evs []event, ok bool) {
	t.Helper()
	last := evs[len(evs)-1]
	if last.Type != "done" || last.OK == nil || *last.OK != ok {
		t.Fatalf("last event = %+v, want done ok=%v", last, ok)
	}
}

func TestVersion(t *testing.T) {
	h := newHarness(t)
	code, out, _ := h.run("", "version")
	want := "scriptcast " + buildinfo.Version + " (commit " + buildinfo.CommitID() + ")\n"
	if code != 0 || out != want {
		t.Errorf("version = %d %q, want 0 %q", code, out, want)
	}
	if code, _, _ := h.run("", "version", "extra"); code != 2 {
		t.Errorf("version extra = %d, want 2", code)
	}
}

func TestHelpAndUnknownCommands(t *testing.T) {
	h := newHarness(t)
	if code, out, _ := h.run("", "help"); code != 0 || !strings.Contains(out, "scriptcast secret set NAME") {
		t.Errorf("help = %d %q", code, out)
	}
	if code, _, errOut := h.run(""); code != 2 || !strings.Contains(errOut, "Usage") {
		t.Errorf("no args = %d %q", code, errOut)
	}
	if code, _, errOut := h.run("", "frobnicate"); code != 2 || !strings.Contains(errOut, "unknown command") {
		t.Errorf("unknown = %d %q", code, errOut)
	}
}

func TestSecretSetRoundTripsThroughStdin(t *testing.T) {
	h := newHarness(t)
	const key = "sk_9f8e7d6c5b4a39281706"
	code, out, errOut := h.run("  "+key+"\r\n", "secret", "set", "elevenlabs_api_key")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	got, err := h.mem.Get(context.Background(), "elevenlabs_api_key")
	if err != nil || got != key {
		t.Fatalf("stored %q, %v; want %q", got, err, key)
	}
	if out != "" {
		t.Errorf("stdout = %q, want nothing", out)
	}
	if strings.Contains(errOut, key) {
		t.Errorf("stderr shows the secret: %q", errOut)
	}
	if !strings.Contains(errOut, "Saved elevenlabs_api_key") {
		t.Errorf("stderr = %q", errOut)
	}

	// Overwrite, then delete.
	if code, _, _ := h.run("second-value-1234", "secret", "set", "elevenlabs_api_key"); code != 0 {
		t.Fatal("overwrite failed")
	}
	if got, _ := h.mem.Get(context.Background(), "elevenlabs_api_key"); got != "second-value-1234" {
		t.Errorf("after overwrite: %q", got)
	}
	if code, _, _ := h.run("", "secret", "delete", "elevenlabs_api_key"); code != 0 {
		t.Fatal("delete failed")
	}
	if _, err := h.mem.Get(context.Background(), "elevenlabs_api_key"); !errors.Is(err, secrets.ErrNotFound) {
		t.Errorf("after delete: %v", err)
	}
	if code, _, _ := h.run("", "secret", "delete", "elevenlabs_api_key"); code != 0 {
		t.Error("deleting a missing secret must succeed")
	}
}

func TestSecretSetRefusesTheValueAsAnArgument(t *testing.T) {
	h := newHarness(t)
	const leaked = "sk_typed_on_the_command_line"
	code, out, errOut := h.run("", "secret", "set", "elevenlabs_api_key", leaked)
	if code != 2 {
		t.Errorf("exit %d, want 2", code)
	}
	if strings.Contains(out+errOut, leaked) {
		t.Errorf("output echoes the value: %q %q", out, errOut)
	}
	if !strings.Contains(errOut, "stdin") {
		t.Errorf("message does not point to stdin: %q", errOut)
	}
	if _, err := h.mem.Get(context.Background(), "elevenlabs_api_key"); !errors.Is(err, secrets.ErrNotFound) {
		t.Error("value was stored")
	}
}

func TestSecretSetRejectsBadInput(t *testing.T) {
	h := newHarness(t)
	cases := map[string]struct {
		stdin string
		args  []string
	}{
		"no name":        {"x-value-1", []string{"secret", "set"}},
		"unknown name":   {"x-value-1", []string{"secret", "set", "api_key"}},
		"empty stdin":    {"", []string{"secret", "set", "smtp_password"}},
		"only spaces":    {" \n\t", []string{"secret", "set", "smtp_password"}},
		"too long":       {strings.Repeat("x", secrets.MaxValueLen+1), []string{"secret", "set", "smtp_password"}},
		"no subcommand":  {"", []string{"secret"}},
		"bad subcommand": {"", []string{"secret", "get", "smtp_password"}},
		"delete no name": {"", []string{"secret", "delete"}},
		"unknown flag":   {"x-value-1", []string{"secret", "set", "--force", "smtp_password"}},
	}
	for name, tc := range cases {
		if code, _, _ := h.run(tc.stdin, tc.args...); code != 2 {
			t.Errorf("%s: exit %d, want 2", name, code)
		}
	}
	if len(h.mem.Snapshot()) != 0 {
		t.Errorf("something was stored: %v", h.mem.Snapshot())
	}
}

func TestSecretSetWarnsAboutEnvOverride(t *testing.T) {
	h := newHarness(t)
	h.env["SCRIPTCAST_SECRET_WHATSAPP_TOKEN"] = "from-env-0001"
	code, _, errOut := h.run("stored-0002", "secret", "set", "whatsapp_token")
	if code != 0 || !strings.Contains(errOut, "SCRIPTCAST_SECRET_WHATSAPP_TOKEN") {
		t.Errorf("exit %d, stderr %q", code, errOut)
	}
	if strings.Contains(errOut, "from-env-0001") {
		t.Error("stderr shows the env value")
	}
}

func TestSecretSetWarnsAboutPlaintextFallback(t *testing.T) {
	h := newHarness(t)
	h.store.Warning = "No Secret Service found; secrets are in a 0600 file"
	h.store.Detail = "secret-tool is not installed"
	code, _, errOut := h.run("pw-12345", "secret", "set", "smtp_password")
	if code != 0 || !strings.Contains(errOut, "No Secret Service found") {
		t.Errorf("exit %d, stderr %q", code, errOut)
	}
}

func TestSecretSetBackendErrorIsRedacted(t *testing.T) {
	h := newHarness(t)
	const value = "sk_backend_echoes_me_77"
	h.mem.SetErr = errors.New("keychain refused item " + value)
	code, out, errOut := h.run(value, "secret", "set", "elevenlabs_api_key")
	if code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
	if strings.Contains(out+errOut, value) {
		t.Errorf("error output leaks the value: %q", errOut)
	}
	if !strings.Contains(errOut, "[redacted]") {
		t.Errorf("stderr = %q", errOut)
	}
}

type statusJSON struct {
	Version        string `json:"version"`
	Commit         string `json:"commit"`
	OS             string `json:"os"`
	Arch           string `json:"arch"`
	ConfigPath     string `json:"config_path"`
	SecretsBackend string `json:"secrets_backend"`
	SecretsWarning string `json:"secrets_warning"`
	Secrets        []struct {
		Name   string `json:"name"`
		Set    bool   `json:"set"`
		Source string `json:"source"`
	} `json:"secrets"`
	Connected    map[string]bool `json:"connected"`
	GoogleClient string          `json:"google_client"`
	WhatsAppMode string          `json:"whatsapp_mode"`
	EmailMode    string          `json:"email_mode"`
}

func TestStatusJSON(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	const key = "sk_status_must_not_show"
	if err := h.mem.Set(ctx, "elevenlabs_api_key", key); err != nil {
		t.Fatal(err)
	}
	if err := h.mem.Set(ctx, "whatsapp_token", "wa-token-0001"); err != nil {
		t.Fatal(err)
	}
	h.env["SCRIPTCAST_SECRET_GOOGLE_TOKEN"] = `{"refresh_token":"env-token-0001"}`

	code, out, _ := h.run("", "status", "--json")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	if strings.Contains(out, key) || strings.Contains(out, "wa-token-0001") || strings.Contains(out, "env-token-0001") {
		t.Fatalf("status leaks a secret: %s", out)
	}
	evs := decodeEvents(t, out)
	lastDone(t, evs, true)
	if len(evs) != 2 || evs[0].Type != "result" {
		t.Fatalf("events = %+v, want result + done", evs)
	}
	var st statusJSON
	if err := json.Unmarshal(evs[0].Data, &st); err != nil {
		t.Fatal(err)
	}
	if st.Version != buildinfo.Version || st.Commit == "" || st.OS == "" || st.Arch == "" {
		t.Errorf("version info: %+v", st)
	}
	if st.ConfigPath != h.configPath() || st.SecretsBackend != "memory" || st.SecretsWarning != "" {
		t.Errorf("paths/backend: %+v", st)
	}
	var names []string
	got := map[string]string{}
	for _, s := range st.Secrets {
		names = append(names, s.Name)
		if s.Set {
			got[s.Name] = s.Source
		}
	}
	if !slices.Equal(names, secrets.Names()) {
		t.Errorf("secret names = %v", names)
	}
	want := map[string]string{"elevenlabs_api_key": "memory", "whatsapp_token": "memory", "google_token": "env"}
	if len(got) != len(want) {
		t.Errorf("set secrets = %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("secret %s source = %q, want %q", k, got[k], v)
		}
	}
	// whatsapp_cloud_api also needs wa_phone_number_id, which is unset.
	wantConn := map[string]bool{"elevenlabs": true, "google": true, "whatsapp_cloud_api": false, "smtp": false}
	for k, v := range wantConn {
		if st.Connected[k] != v {
			t.Errorf("connected[%s] = %v, want %v", k, st.Connected[k], v)
		}
	}
	if st.WhatsAppMode != "click_to_chat" || st.EmailMode != "drive_invite" {
		t.Errorf("modes: %+v", st)
	}
	if wantClient := map[bool]string{true: "built_in", false: "none"}[buildinfo.GoogleClientID != ""]; st.GoogleClient != wantClient {
		t.Errorf("google_client = %q, want %q", st.GoogleClient, wantClient)
	}

	// Importing a client JSON stores the ID in config; that wins over the built-in client.
	if code, _, errOut := h.run("", "config", "set", "google_client_id=123-abc.apps.googleusercontent.com", "wa_phone_number_id=106540352242922"); code != 0 {
		t.Fatalf("config set: %s", errOut)
	}
	_, out, _ = h.run("", "status", "--json")
	st = statusJSON{}
	if err := json.Unmarshal(decodeEvents(t, out)[0].Data, &st); err != nil {
		t.Fatal(err)
	}
	if st.GoogleClient != "imported" || !st.Connected["whatsapp_cloud_api"] {
		t.Errorf("after config set: %+v", st)
	}
}

func TestStatusJSONReportsPlaintextFallback(t *testing.T) {
	h := newHarness(t)
	h.store.Warning = "No Secret Service found; secrets are in a 0600 file"
	h.store.Detail = "secret-tool is not installed"
	code, out, _ := h.run("", "status", "--json")
	evs := decodeEvents(t, out)
	if code != 0 || evs[0].Type != "warning" || evs[0].Message != h.store.Warning {
		t.Fatalf("exit %d, events %+v", code, evs)
	}
	var st statusJSON
	if err := json.Unmarshal(evs[1].Data, &st); err != nil {
		t.Fatal(err)
	}
	if st.SecretsWarning != h.store.Warning {
		t.Errorf("secrets_warning = %q", st.SecretsWarning)
	}
}

func TestStatusHuman(t *testing.T) {
	h := newHarness(t)
	if err := h.mem.Set(context.Background(), "smtp_password", "pw-human-0001"); err != nil {
		t.Fatal(err)
	}
	code, out, _ := h.run("", "status")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	for _, want := range []string{"scriptcast " + buildinfo.Version, h.configPath(), "smtp_password", "not set"} {
		if !strings.Contains(out, want) {
			t.Errorf("status output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "pw-human-0001") {
		t.Error("status shows a secret")
	}
}

func TestStatusSurvivesSecretsStoreFailure(t *testing.T) {
	h := newHarness(t)
	var out, errb bytes.Buffer
	a := &app{
		stdin: strings.NewReader(""), stdout: &out, stderr: &errb,
		stdinIsTTY:  func() bool { return false },
		configPath:  func() (string, error) { return h.configPath(), nil },
		openSecrets: func(context.Context) (*secrets.Store, error) { return nil, errors.New("dbus exploded") },
	}
	if code := a.main(context.Background(), []string{"status", "--json"}); code != 0 {
		t.Fatalf("exit %d", code)
	}
	evs := decodeEvents(t, out.String())
	var st statusJSON
	if err := json.Unmarshal(evs[len(evs)-2].Data, &st); err != nil {
		t.Fatal(err)
	}
	if st.SecretsBackend != "unavailable" || evs[0].Type != "warning" {
		t.Errorf("events %+v, status %+v", evs, st)
	}
}

func TestConfigShowJSONDefaults(t *testing.T) {
	h := newHarness(t)
	code, out, _ := h.run("", "config", "show", "--json")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	evs := decodeEvents(t, out)
	lastDone(t, evs, true)
	var got config.Config
	if err := json.Unmarshal(evs[0].Data, &got); err != nil {
		t.Fatal(err)
	}
	if got != config.Defaults() {
		t.Errorf("got %+v", got)
	}
	var keys map[string]any
	_ = json.Unmarshal(evs[0].Data, &keys)
	if len(keys) != len(config.Keys()) {
		t.Errorf("data has %d keys, want %d", len(keys), len(config.Keys()))
	}
	if _, err := os.Stat(h.configPath()); !os.IsNotExist(err) {
		t.Error("config show created the config file")
	}
}

func TestConfigSetThenShow(t *testing.T) {
	h := newHarness(t)
	code, out, errOut := h.run("", "config", "set", "eleven_model=eleven_v3", "share_mode=private", "smtp_port=465", "message_template=Done: {title} {link}")
	if code != 0 || out != "" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	fi, err := os.Stat(h.configPath())
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("config file: %v %v", fi, err)
	}
	_, out, _ = h.run("", "config", "show", "--json")
	var got config.Config
	if err := json.Unmarshal(decodeEvents(t, out)[0].Data, &got); err != nil {
		t.Fatal(err)
	}
	if got.ElevenModel != "eleven_v3" || got.ShareMode != "private" || got.SMTPPort != 465 || got.MessageTemplate != "Done: {title} {link}" {
		t.Errorf("got %+v", got)
	}
	_, out, _ = h.run("", "config", "show")
	if !strings.Contains(out, "eleven_model") || !strings.Contains(out, "eleven_v3") {
		t.Errorf("human show:\n%s", out)
	}
}

func TestConfigSetIsAllOrNothing(t *testing.T) {
	h := newHarness(t)
	if code, _, _ := h.run("", "config", "set", "share_mode=private"); code != 0 {
		t.Fatal("first set failed")
	}
	before, _ := os.ReadFile(h.configPath())
	for _, args := range [][]string{
		{"eleven_model=eleven_v3", "share_mode=public"},
		{"eleven_model=eleven_v3", "no_equals_sign"},
		{"eleven_model=eleven_v3", "colour=blue"},
		{},
	} {
		code, _, _ := h.run("", append([]string{"config", "set"}, args...)...)
		if code != 2 {
			t.Errorf("config set %v = %d, want 2", args, code)
		}
	}
	after, _ := os.ReadFile(h.configPath())
	if !bytes.Equal(before, after) {
		t.Errorf("config changed by a failed set:\n%s\n->\n%s", before, after)
	}
}

func TestConfigSetPointsSecretsToStdin(t *testing.T) {
	h := newHarness(t)
	code, _, errOut := h.run("", "config", "set", "elevenlabs_api_key=sk_not_a_setting_123")
	if code != 2 || !strings.Contains(errOut, "secret set elevenlabs_api_key") {
		t.Errorf("exit %d, stderr %q", code, errOut)
	}
	if strings.Contains(errOut, "sk_not_a_setting_123") {
		t.Error("stderr echoes the value")
	}
}

func TestBrokenConfigFileIsExit2(t *testing.T) {
	h := newHarness(t)
	if err := os.MkdirAll(filepath.Dir(h.configPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(h.configPath(), []byte("{nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"status", "--json"}, {"config", "show", "--json"}} {
		code, out, _ := h.run("", args...)
		evs := decodeEvents(t, out)
		lastDone(t, evs, false)
		if code != 2 || evs[0].Type != "error" || !strings.Contains(evs[0].Message, h.configPath()) {
			t.Errorf("%v: exit %d, events %+v", args, code, evs)
		}
	}
	if code, _, _ := h.run("", "config", "set", "share_mode=private"); code != 2 {
		t.Errorf("config set on a broken file = %d, want 2", code)
	}
}

func TestJSONUsageErrorsAreEvents(t *testing.T) {
	h := newHarness(t)
	for _, args := range [][]string{
		{"status", "--bogus", "--json"},
		{"status", "extra", "--json"},
		{"config", "show", "--json", "extra"},
		{"frobnicate", "--json"},
	} {
		code, out, _ := h.run("", args...)
		if code != 2 {
			t.Errorf("%v: exit %d, want 2", args, code)
			continue
		}
		evs := decodeEvents(t, out)
		lastDone(t, evs, false)
		if evs[0].Type != "error" || evs[0].Message == "" {
			t.Errorf("%v: events %+v", args, evs)
		}
	}
}

func TestCommandsNotBuiltYet(t *testing.T) {
	h := newHarness(t)
	for _, cmd := range []string{"run", "parse"} {
		code, _, errOut := h.run("", cmd)
		if code != 2 || !strings.Contains(errOut, "not built yet") {
			t.Errorf("%s: exit %d, stderr %q", cmd, code, errOut)
		}
		code, out, _ := h.run("", cmd, "--json")
		if code != 2 {
			t.Errorf("%s --json: exit %d", cmd, code)
		}
		lastDone(t, decodeEvents(t, out), false)
	}
}

func TestHelpFlagOnSubcommand(t *testing.T) {
	h := newHarness(t)
	if code, out, _ := h.run("", "status", "-h"); code != 0 || !strings.Contains(out, "status") {
		t.Errorf("status -h = %d %q", code, out)
	}
}

// The contract writes "scriptcast parse FILE --json", so flags may follow positionals.
func TestParseArgsAllowsFlagsAnywhere(t *testing.T) {
	cases := []struct {
		args     []string
		wantPos  []string
		wantJSON bool
		wantV    string
	}{
		{[]string{"FILE", "--json"}, []string{"FILE"}, true, ""},
		{[]string{"--json", "A", "B"}, []string{"A", "B"}, true, ""},
		{[]string{"A", "--voice", "Rachel", "B", "--json"}, []string{"A", "B"}, true, "Rachel"},
		{[]string{"A", "--", "--json", "-x"}, []string{"A", "--json", "-x"}, false, ""},
		{[]string{"-"}, []string{"-"}, false, ""},
		{nil, nil, false, ""},
	}
	for _, tc := range cases {
		fs := flag.NewFlagSet("t", flag.ContinueOnError)
		j := fs.Bool("json", false, "")
		v := fs.String("voice", "", "")
		pos, err := parseArgs(fs, tc.args)
		if err != nil || !slices.Equal(pos, tc.wantPos) || *j != tc.wantJSON || *v != tc.wantV {
			t.Errorf("parseArgs(%q) = %q json=%v voice=%q err=%v", tc.args, pos, *j, *v, err)
		}
	}
}
