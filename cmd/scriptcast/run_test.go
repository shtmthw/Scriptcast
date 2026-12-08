package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/shtmthw/scriptcast/internal/config"
	"github.com/shtmthw/scriptcast/internal/deliver/smtptest"
	"github.com/shtmthw/scriptcast/internal/deliver/watest"
	"github.com/shtmthw/scriptcast/internal/eleven"
	"github.com/shtmthw/scriptcast/internal/eleven/eleventest"
	"github.com/shtmthw/scriptcast/internal/google"
	"github.com/shtmthw/scriptcast/internal/google/googletest"
	"github.com/shtmthw/scriptcast/internal/mp3"
	"github.com/shtmthw/scriptcast/internal/pipeline"
	"github.com/shtmthw/scriptcast/internal/secrets"
)

// TestMain lets a test run the real binary's main() in a child process
// (for SIGTERM).
func TestMain(m *testing.M) {
	if os.Getenv("SCRIPTCAST_TEST_RUN_MAIN") == "1" {
		main()
		return
	}
	os.Exit(m.Run())
}

func runtimeIsDarwin() bool { return runtime.GOOS == "darwin" }

// world is every fake service wired to one harness.
type world struct {
	h      *harness
	eleven *eleventest.Server
	google *googletest.Server
	wa     *watest.Server
	mail   *smtptest.Server
	dir    string
}

func newWorld(t *testing.T, mod func(*config.Config)) *world {
	t.Helper()
	w := &world{dir: t.TempDir()}
	w.h, w.google = googleHarness(t)
	w.eleven = eleventest.New(cliKey)
	t.Cleanup(func() {
		w.eleven.Close()
		if v := w.eleven.Violations(); len(v) > 0 && !t.Failed() {
			t.Errorf("the ElevenLabs fake saw broken rules:\n%s", strings.Join(v, "\n"))
		}
	})
	t.Setenv(eleven.BaseURLEnv, w.eleven.URL)
	w.wa = watest.New(cliWAToken, cliWAPhoneID)
	w.wa.Version = config.Defaults().WAAPIVersion
	t.Cleanup(func() {
		w.wa.Close()
		if v := w.wa.Violations(); len(v) > 0 && !t.Failed() {
			t.Errorf("the WhatsApp fake saw broken rules:\n%s", strings.Join(v, "\n"))
		}
	})
	t.Setenv("SCRIPTCAST_WHATSAPP_BASE_URL", w.wa.URL)
	w.mail = smtptest.New(smtptest.Options{User: cliSMTPUser, Password: cliSMTPPass})
	t.Cleanup(func() {
		w.mail.Close()
		if v := w.mail.Violations(); len(v) > 0 && !t.Failed() {
			t.Errorf("the SMTP fake saw broken rules:\n%s", strings.Join(v, "\n"))
		}
	})

	w.h.importedClient(false)
	w.h.storeToken(w.google)
	w.h.setSecret(secrets.ElevenLabsAPIKey, cliKey)
	w.h.setSecret(secrets.WhatsAppToken, cliWAToken)
	w.h.setSecret(secrets.SMTPPassword, cliSMTPPass)
	cfg, _, err := config.Load(w.h.configPath())
	if err != nil {
		t.Fatal(err)
	}
	cfg.DefaultCountryCode = "880"
	cfg.WAPhoneNumberID = cliWAPhoneID
	cfg.SMTPHost, cfg.SMTPPort, cfg.SMTPUser = w.mail.Host, w.mail.Port, cliSMTPUser
	if mod != nil {
		mod(&cfg)
	}
	if err := config.Save(w.h.configPath(), cfg); err != nil {
		t.Fatal(err)
	}
	return w
}

func (w *world) script(name, body string) string {
	p := filepath.Join(w.dir, name)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		panic(err)
	}
	return p
}

type runEvent struct {
	Type     string           `json:"type"`
	Job      *int             `json:"job"`
	Step     string           `json:"step"`
	State    string           `json:"state"`
	Code     string           `json:"code"`
	Message  string           `json:"message"`
	Progress *float64         `json:"progress"`
	Data     *pipeline.Result `json:"data"`
	OK       *bool            `json:"ok"`
}

func runEvents(t *testing.T, out string) []runEvent {
	t.Helper()
	decodeEvents(t, out)
	var evs []runEvent
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		var e runEvent
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("%q: %v", line, err)
		}
		evs = append(evs, e)
	}
	return evs
}

func results(evs []runEvent) map[int]*pipeline.Result {
	out := map[int]*pipeline.Result{}
	for _, e := range evs {
		if e.Type == "result" && e.Job != nil {
			out[*e.Job] = e.Data
		}
	}
	return out
}

// stepStates lists "step:state" for one job, in order, without repeats.
func stepStates(evs []runEvent, job int) []string {
	var out []string
	for _, e := range evs {
		if e.Type == "step" && e.Job != nil && *e.Job == job {
			s := e.Step + ":" + e.State
			if len(out) == 0 || out[len(out)-1] != s {
				out = append(out, s)
			}
		}
	}
	return out
}

func errorsOf(evs []runEvent) []runEvent {
	var out []runEvent
	for _, e := range evs {
		if e.Type == "error" {
			out = append(out, e)
		}
	}
	return out
}

// testClient is the --client every run test passes.
const testClient = "Acme Media"

// clientFolder returns the one client folder directly in parent.
func (w *world) clientFolder(t *testing.T, parent string) googletest.Item {
	t.Helper()
	var out []googletest.Item
	for _, it := range w.google.Children(parent) {
		if it.IsClientFolder() {
			out = append(out, it)
		}
	}
	if len(out) != 1 {
		t.Fatalf("%d client folders in %s, want 1: %+v", len(out), parent, out)
	}
	return out[0]
}

// titleFolders returns the folders named title in parent.
func (w *world) titleFolders(parent, title string) []googletest.Item {
	var out []googletest.Item
	for _, it := range w.google.Children(parent) {
		if it.IsFolder() && it.Name == title {
			out = append(out, it)
		}
	}
	return out
}

const sampleScript = `title: Agentic AI Ep 3 - Tool Calling
voice: Rachel
model: eleven_multilingual_v2
language: hi
whatsapp: 01712345678
email: editor@example.com
---
पहला पैराग्राफ। यह एक परीक्षण है।

Second paragraph. It ends here.
`

// "Done when": an end-to-end test against all mocks passes.
func TestRunEndToEnd(t *testing.T) {
	w := newWorld(t, func(c *config.Config) { c.WhatsAppMode = config.WhatsAppCloudAPI })
	file := w.script("ep3.txt", sampleScript)
	code, out, errOut := w.h.run("", "run", "--json", "--client", testClient, file)
	if code != 0 {
		t.Fatalf("exit %d\n%s\n%s", code, out, errOut)
	}
	evs := runEvents(t, out)
	if last := evs[len(evs)-1]; last.Type != "done" || !*last.OK {
		t.Fatalf("last event %+v", last)
	}
	want := []string{"parse:running", "parse:done", "tts:running", "tts:done", "drive:running", "drive:done", "deliver:running", "deliver:done"}
	if got := stepStates(evs, 0); !slices.Equal(got, want) {
		t.Errorf("steps %q\nwant  %q", got, want)
	}
	res := results(evs)[0]
	if res == nil || !res.OK {
		t.Fatalf("result %+v", res)
	}
	const title = "Agentic AI Ep 3 - Tool Calling"
	if res.Title != title || res.VoiceID != eleventest.VoiceID(1) || res.Voice != "Rachel" || res.Model != "eleven_multilingual_v2" || res.Requests != 1 || res.CreditsLeft == nil || *res.CreditsLeft != 82000 {
		t.Errorf("result %+v", res)
	}
	// The parse step shows the estimate.
	for _, e := range evs {
		if e.Step == "parse" && e.State == "done" && e.Message != "66 characters · 1 request · 82,000 credits left" {
			t.Errorf("estimate %q", e.Message)
		}
	}

	// Local MP3 next to the script, valid and the same audio as uploaded.
	if res.MP3Path != filepath.Join(w.dir, title+".mp3") {
		t.Errorf("mp3_path %q", res.MP3Path)
	}
	local, err := os.ReadFile(res.MP3Path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mp3.Parse(local); err != nil {
		t.Errorf("local MP3: %v", err)
	}

	// Drive: the client folder, and in it one folder named after the title
	// with the MP3 and the script.
	client := w.clientFolder(t, googletest.RootID)
	if client.Name != testClient || res.Client != testClient || res.ClientFolderID != client.ID || len(client.Permissions) != 0 {
		t.Fatalf("client folder %+v, result client %q %q", client, res.Client, res.ClientFolderID)
	}
	if n := len(w.google.Children(googletest.RootID)); n != 1 {
		t.Errorf("%d items at the root, want only the client folder", n)
	}
	var folder googletest.Item
	if fs := w.titleFolders(client.ID, title); len(fs) == 1 {
		folder = fs[0]
	}
	if folder.ID == "" || res.FolderID != folder.ID || res.FolderURL != google.FolderURL(folder.ID) || !res.FolderCreated {
		t.Fatalf("folder %+v, result %+v", folder, res)
	}
	files := map[string][]byte{}
	for _, f := range w.google.Children(folder.ID) {
		files[f.Name] = f.Revisions[len(f.Revisions)-1].Data
	}
	if string(files[title+".txt"]) != sampleScript || string(files[title+".mp3"]) != string(local) || len(files) != 2 {
		t.Errorf("Drive files %d: txt ok %v, mp3 ok %v", len(files), string(files[title+".txt"]) == sampleScript, string(files[title+".mp3"]) == string(local))
	}
	// Sharing: link sharing for the WhatsApp recipient; the email recipient
	// gets a Drive invite (the default email mode), not a silent share.
	var anyone, users int
	for _, p := range folder.Permissions {
		switch p.Type {
		case "anyone":
			anyone++
		case "user":
			users++
			if p.SendNotificationEmail != "true" {
				t.Errorf("user permission without the invite: %+v", p)
			}
		}
	}
	if anyone != 1 || users != 1 {
		t.Errorf("permissions %+v", folder.Permissions)
	}
	if inv := w.google.Invites(); len(inv) != 1 || inv[0].To != "editor@example.com" || !strings.Contains(inv[0].Message, res.FolderURL) {
		t.Errorf("invites %+v", inv)
	}

	// TTS: Hindi sent to the fake, but no language_code to multilingual v2.
	calls := w.eleven.Calls()
	if len(calls) != 1 || calls[0].HasLanguageCode || !strings.Contains(calls[0].Text, "पहला") {
		t.Errorf("tts calls %+v", calls)
	}

	// WhatsApp template with the title and link.
	msgs := w.wa.Messages()
	if len(msgs) != 1 || msgs[0].To != "+8801712345678" || !slices.Equal(msgs[0].Params, []string{title, res.FolderURL}) {
		t.Errorf("whatsapp %+v", msgs)
	}
	var dl []string
	for _, d := range res.Deliveries {
		dl = append(dl, d.Channel+" "+d.To+" "+d.Status)
	}
	if !slices.Equal(dl, []string{"whatsapp +8801712345678 sent", "email editor@example.com sent"}) {
		t.Errorf("deliveries %q", dl)
	}
	noSecrets(t, out+errOut, cliKey, cliWAToken, cliSMTPPass, cliGoogleClientSecret)
}

func TestRunTwiceUpdatesInsteadOfDuplicating(t *testing.T) {
	w := newWorld(t, nil)
	file := w.script("ep.txt", "title: Same Title\nvoice: Rachel\n---\nHello there.\n")
	for i := range 2 {
		if code, out, errOut := w.h.run("", "run", "--json", "--client", testClient, file); code != 0 {
			t.Fatalf("run %d: exit %d\n%s\n%s", i+1, code, out, errOut)
		}
	}
	folders := w.titleFolders(w.clientFolder(t, googletest.RootID).ID, "Same Title")
	if len(folders) != 1 {
		t.Fatalf("%d folders", len(folders))
	}
	for _, f := range w.google.Children(folders[0].ID) {
		if len(f.Revisions) != 2 {
			t.Errorf("%s has %d revisions, want 2", f.Name, len(f.Revisions))
		}
	}
	if n := len(w.google.Children(folders[0].ID)); n != 2 {
		t.Errorf("%d files", n)
	}
}

func TestRunBatchCarriesOnAfterAFailure(t *testing.T) {
	w := newWorld(t, nil)
	good1 := w.script("one.txt", "voice: Rachel\n---\nFirst script.\n")
	bad := w.script("two.txt", "voice: Nobody At All\n---\nSecond script.\n")
	missing := filepath.Join(w.dir, "missing.txt")
	good2 := w.script("three.txt", "voice: Aria\n---\nThird script.\n")
	code, out, _ := w.h.run("", "run", "--json", "--client", testClient, good1, bad, missing, good2)
	if code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	evs := runEvents(t, out)
	res := results(evs)
	if res[0] == nil || !res[0].OK || res[3] == nil || !res[3].OK || res[1] != nil || res[2] != nil {
		t.Errorf("results %+v", res)
	}
	errs := errorsOf(evs)
	if len(errs) != 2 || *errs[0].Job != 1 || errs[0].Step != "parse" || errs[0].Code != "voice_not_found" || *errs[1].Job != 2 || !strings.Contains(errs[1].Message, "missing.txt") {
		t.Errorf("errors %+v", errs)
	}
	if got := stepStates(evs, 1); !slices.Equal(got, []string{"parse:running", "parse:failed", "tts:skipped", "drive:skipped", "deliver:skipped"}) {
		t.Errorf("job 1 steps %q", got)
	}
	if n := len(w.eleven.Calls()); n != 2 {
		t.Errorf("%d TTS calls, want 2 (no credits spent on the failed scripts)", n)
	}
	if last := evs[len(evs)-1]; *last.OK {
		t.Error("done ok=true")
	}
}

func TestRunChecksGoogleBeforeSpendingCredits(t *testing.T) {
	w := newWorld(t, nil)
	file := w.script("ep.txt", "voice: Rachel\n---\nText.\n")
	// The refresh token was revoked; the access token has expired.
	tok := &google.Token{AccessToken: "ya29.expired", RefreshToken: "1//revoked-refresh-token", Expiry: time.Now().Add(-time.Hour), Scope: googletest.ScopeDriveFile, ClientID: cliGoogleClientID}
	w.h.setSecret(secrets.GoogleToken, tok.JSON())
	code, out, _ := w.h.run("", "run", "--json", "--client", testClient, file)
	evs := runEvents(t, out)
	errs := errorsOf(evs)
	if code != 1 || len(errs) != 1 || errs[0].Code != "google_reauth" || errs[0].Step != "parse" {
		t.Errorf("exit %d, errors %+v", code, errs)
	}
	if n := len(w.eleven.Calls()); n != 0 {
		t.Errorf("%d TTS calls: credits were spent before the Drive check", n)
	}
}

func TestRunUpfrontSetupErrors(t *testing.T) {
	cases := []struct {
		name  string
		setup func(*world)
		code  string
	}{
		{"no ElevenLabs key", func(w *world) { _ = w.h.mem.Delete(context.Background(), secrets.ElevenLabsAPIKey) }, "eleven_auth"},
		{"Google not connected", func(w *world) { _ = w.h.mem.Delete(context.Background(), secrets.GoogleToken) }, "google_not_connected"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t, nil)
			tc.setup(w)
			file := w.script("ep.txt", "voice: Rachel\n---\nText.\n")
			code, out, _ := w.h.run("", "run", "--json", "--client", testClient, file)
			errs := errorsOf(runEvents(t, out))
			if code != 2 || len(errs) != 1 || errs[0].Code != tc.code {
				t.Errorf("exit %d, errors %+v", code, errs)
			}
		})
	}
}

func TestRunDeliverySetupFailsOnlyScriptsThatNeedIt(t *testing.T) {
	w := newWorld(t, func(c *config.Config) { c.WhatsAppMode = config.WhatsAppCloudAPI })
	_ = w.h.mem.Delete(context.Background(), secrets.WhatsAppToken)
	withWA := w.script("a.txt", "voice: Rachel\nwhatsapp: +8801712345678\n---\nA.\n")
	without := w.script("b.txt", "voice: Rachel\n---\nB.\n")
	code, out, _ := w.h.run("", "run", "--json", "--client", testClient, withWA, without)
	evs := runEvents(t, out)
	errs := errorsOf(evs)
	if code != 1 || len(errs) != 1 || *errs[0].Job != 0 || errs[0].Code != "whatsapp_auth" || errs[0].Step != "parse" {
		t.Errorf("exit %d, errors %+v", code, errs)
	}
	if r := results(evs)[1]; r == nil || !r.OK {
		t.Errorf("second script %+v", r)
	}
	if n := len(w.eleven.Calls()); n != 1 {
		t.Errorf("%d TTS calls, want 1", n)
	}
}

func TestRunFlagsAndClickToChat(t *testing.T) {
	w := newWorld(t, func(c *config.Config) { c.EmailMode = config.EmailSMTP; c.SMTPFrom = "Agency <" + cliSMTPUser + ">" })
	var opened []string
	w.h.open = func(u string) error { opened = append(opened, u); return nil }
	file := w.script("ep.txt", sampleScript)
	code, out, errOut := w.h.run("", "run", "--json", "--client", testClient, "--voice", "Aria", "--model", "eleven_flash_v2_5",
		"--whatsapp", "+447700900123, 01812345678", "--email", "boss@example.com", file)
	if code != 0 {
		t.Fatalf("exit %d\n%s\n%s", code, out, errOut)
	}
	res := results(runEvents(t, out))[0]
	if res.Voice != "Aria" || res.Model != "eleven_flash_v2_5" {
		t.Errorf("voice/model %q %q", res.Voice, res.Model)
	}
	calls := w.eleven.Calls()
	if len(calls) != 1 || calls[0].VoiceID != eleventest.VoiceID(3) || calls[0].ModelID != "eleven_flash_v2_5" || calls[0].LanguageCode != "hi" {
		t.Errorf("tts %+v", calls)
	}
	if len(opened) != 2 || !strings.HasPrefix(opened[0], "https://wa.me/447700900123?text=") || !strings.HasPrefix(opened[1], "https://wa.me/8801812345678?text=") {
		t.Errorf("opened %q", opened)
	}
	mails := w.mail.Messages()
	if len(mails) != 1 || mails[0].To[0] != "boss@example.com" {
		t.Errorf("mail %+v", mails)
	}
	// SMTP mode: the Drive step shares with the address (no Google invite).
	if inv := w.google.Invites(); len(inv) != 0 {
		t.Errorf("invites %+v", inv)
	}
	var st []string
	for _, d := range res.Deliveries {
		st = append(st, d.Status)
	}
	if !slices.Equal(st, []string{"opened", "opened", "sent"}) {
		t.Errorf("statuses %q", st)
	}

	// --no-open and an empty --whatsapp/--email clear the header's lists.
	opened = nil
	code, out, _ = w.h.run("", "run", "--json", "--client", testClient, "--no-open", "--email=", file)
	res = results(runEvents(t, out))[0]
	if code != 0 || len(opened) != 0 || len(res.Deliveries) != 1 || res.Deliveries[0].Status != "skipped" || !strings.Contains(res.Deliveries[0].Detail, "https://wa.me/8801712345678") {
		t.Errorf("exit %d, opened %q, deliveries %+v", code, opened, res.Deliveries)
	}
}

func TestRunDeliveryFailureIsReported(t *testing.T) {
	w := newWorld(t, func(c *config.Config) { c.WhatsAppMode = config.WhatsAppCloudAPI })
	w.wa.Templates = nil // not approved yet
	file := w.script("ep.txt", sampleScript)
	code, out, _ := w.h.run("", "run", "--json", "--client", testClient, file)
	evs := runEvents(t, out)
	errs := errorsOf(evs)
	if code != 1 || len(errs) != 1 || errs[0].Step != "deliver" || errs[0].Code != "whatsapp_template" || !strings.Contains(errs[0].Message, "+8801712345678") {
		t.Errorf("exit %d, errors %+v", code, errs)
	}
	res := results(evs)[0]
	if res == nil || res.OK || res.FolderURL == "" || len(res.Deliveries) != 2 || res.Deliveries[1].Status != "sent" {
		t.Errorf("result %+v", res)
	}
}

func TestRunDryRun(t *testing.T) {
	w := newWorld(t, nil)
	file := w.script("ep.txt", sampleScript)
	code, out, errOut := w.h.run("", "run", "--json", "--client", testClient, "--dry-run", file)
	if code != 0 {
		t.Fatalf("exit %d\n%s\n%s", code, out, errOut)
	}
	evs := runEvents(t, out)
	res := results(evs)[0]
	if !res.DryRun || res.VoiceID != eleventest.VoiceID(1) || res.Requests != 1 || res.FolderURL != "" || res.Client != testClient || res.ClientFolderID != "" {
		t.Errorf("result %+v", res)
	}
	if strings.Contains(out, "client_folder_id") {
		t.Error("a dry run reports client_folder_id")
	}
	if got := stepStates(evs, 0); !slices.Equal(got, []string{"parse:running", "parse:done", "tts:skipped", "drive:skipped", "deliver:skipped"}) {
		t.Errorf("steps %q", got)
	}
	if len(w.eleven.Calls()) != 0 || len(w.google.Children(googletest.RootID)) != 0 || len(w.wa.Messages()) != 0 {
		t.Error("a dry run spent credits, uploaded or sent")
	}
	if _, err := os.Stat(res.MP3Path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a dry run wrote %s", res.MP3Path)
	}
	// Without a key it still parses.
	_ = w.h.mem.Delete(context.Background(), secrets.ElevenLabsAPIKey)
	if code, out, _ := w.h.run("", "run", "--json", "--client", testClient, "--dry-run", file); code != 0 || !strings.Contains(out, "voices and credits are not checked") {
		t.Errorf("no key: exit %d %s", code, out)
	}
}

func TestRunHumanOutput(t *testing.T) {
	w := newWorld(t, nil)
	file := w.script("ep.txt", "title: Human Title\nvoice: Rachel\nemail: editor@example.com\n---\nText.\n")
	code, out, errOut := w.h.run("", "run", "--client", testClient, file)
	if code != 0 {
		t.Fatalf("exit %d\n%s\n%s", code, out, errOut)
	}
	for _, want := range []string{"Human Title\n", "  Drive:     Acme Media / Human Title\n", "  Folder:    https://drive.google.com/drive/folders/", "  MP3:       ", "  Shared:    editor@example.com can view", "  Email:     editor@example.com sent: Drive share invite"} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
	if !strings.Contains(errOut, "[script 1] tts: running") {
		t.Errorf("stderr:\n%s", errOut)
	}
}

func TestRunUsage(t *testing.T) {
	h := newHarness(t)
	if code, _, errOut := h.run("", "run"); code != 2 || !strings.Contains(errOut, "at least one script") {
		t.Errorf("exit %d %q", code, errOut)
	}
	if code, out, _ := h.run("", "run", "--json", "--bogus", "x.txt"); code != 2 {
		t.Errorf("exit %d", code)
	} else {
		lastDone(t, decodeEvents(t, out), false)
	}
}

func TestParseCommand(t *testing.T) {
	h := newHarness(t)
	h.saveConfig(func(c *config.Config) { c.DefaultCountryCode = "" })
	dir := t.TempDir()
	good := filepath.Join(dir, "ep.txt")
	if err := os.WriteFile(good, []byte(sampleScript), 0o644); err != nil {
		t.Fatal(err)
	}
	plain := filepath.Join(dir, "No Header.txt")
	if err := os.WriteFile(plain, []byte(strings.Repeat("A sentence here. ", 400)), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := h.run("", "parse", good, plain, filepath.Join(dir, "nope.txt"), "--json")
	if code != 1 {
		t.Fatalf("exit %d\n%s\n%s", code, out, errOut)
	}
	var previews []pipeline.Preview
	var errs int
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		var e struct {
			Type string           `json:"type"`
			Job  int              `json:"job"`
			Data pipeline.Preview `json:"data"`
		}
		_ = json.Unmarshal([]byte(line), &e)
		switch e.Type {
		case "result":
			previews = append(previews, e.Data)
		case "error":
			errs++
		}
	}
	if len(previews) != 2 || errs != 1 {
		t.Fatalf("%d previews, %d errors", len(previews), errs)
	}
	p := previews[0]
	if p.Title != "Agentic AI Ep 3 - Tool Calling" || p.Voice != "Rachel" || p.Language != "hi" || !slices.Equal(p.WhatsApp, []string{"01712345678"}) ||
		!slices.Equal(p.Email, []string{"editor@example.com"}) || p.Characters != 66 || p.Requests != 1 || !p.HasHeader ||
		p.MP3Path != filepath.Join(dir, "Agentic AI Ep 3 - Tool Calling.mp3") {
		t.Errorf("preview %+v", p)
	}
	// 017… without a default country code is a warning in the preview.
	if len(p.Warnings) != 1 || !strings.Contains(p.Warnings[0], "Default country code") {
		t.Errorf("warnings %q", p.Warnings)
	}
	q := previews[1]
	if q.Title != "No Header" || q.HasHeader || q.Characters != 6799 || q.Requests != 2 || q.EffectiveModel != "eleven_multilingual_v2" || q.EffectiveVoice != "" {
		t.Errorf("preview %+v", q)
	}
	if code, out, _ := h.run("", "parse", good); code != 0 || !strings.Contains(out, "Estimate:   66 characters · 1 request") {
		t.Errorf("human: %d %q", code, out)
	}
}

// "Done when": SIGTERM during TTS exits within 2 s with an error event.
func TestRunSIGTERMDuringTTS(t *testing.T) {
	srv := eleventest.New(cliKey)
	srv.Delay = time.Minute
	defer srv.Close()
	g := googletest.New(cliGoogleClientID, cliGoogleClientSecret)
	defer g.Close()
	access, refresh := g.IssueToken(googletest.ScopeDriveFile)
	tok := &google.Token{AccessToken: access, RefreshToken: refresh, Expiry: time.Now().Add(time.Hour), Scope: googletest.ScopeDriveFile, ClientID: cliGoogleClientID}

	home := t.TempDir()
	env := []string{
		"SCRIPTCAST_TEST_RUN_MAIN=1",
		"HOME=" + home, "XDG_CONFIG_HOME=" + filepath.Join(home, ".config"),
		"PATH=" + os.Getenv("PATH"),
		eleven.BaseURLEnv + "=" + srv.URL,
		"DBUS_SESSION_BUS_ADDRESS=disabled:",
		// Obviously fake values through the headless overrides.
		secrets.EnvVar(secrets.ElevenLabsAPIKey) + "=" + cliKey,
		secrets.EnvVar(secrets.GoogleToken) + "=" + tok.JSON(),
		secrets.EnvVar(secrets.GoogleClientSecret) + "=" + cliGoogleClientSecret,
	}
	for k, v := range g.Env() {
		env = append(env, k+"="+v)
	}
	cfgPath := filepath.Join(home, ".config", "scriptcast", "config.json")
	if runtimeIsDarwin() {
		cfgPath = filepath.Join(home, "Library", "Application Support", "Scriptcast", "config.json")
	}
	cfg := config.Defaults()
	cfg.GoogleClientID = cliGoogleClientID
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "ep.txt")
	if err := os.WriteFile(file, []byte("voice: Rachel\n---\nA long wait.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(os.Args[0], "run", "--json", "--client", testClient, file)
	cmd.Env = env
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()

	lines := make(chan string, 100)
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	var got []string
	deadline := time.After(30 * time.Second)
wait:
	for {
		select {
		case l, ok := <-lines:
			if !ok {
				t.Fatalf("the run ended before TTS started:\n%s", strings.Join(got, "\n"))
			}
			got = append(got, l)
			if strings.Contains(l, `"step":"tts"`) && strings.Contains(l, `"Request 1 of 1"`) {
				break wait
			}
		case <-deadline:
			t.Fatalf("TTS never started:\n%s", strings.Join(got, "\n"))
		}
	}
	time.Sleep(200 * time.Millisecond) // the request is in flight at the fake
	start := time.Now()
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	for l := range lines {
		got = append(got, l)
	}
	err = cmd.Wait()
	elapsed := time.Since(start)
	if elapsed > 2*time.Second {
		t.Errorf("exited %s after SIGTERM, want under 2 s", elapsed)
	}
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 1 {
		t.Errorf("exit: %v", err)
	}
	evs := runEvents(t, strings.Join(got, "\n"))
	errs := errorsOf(evs)
	if len(errs) != 1 || errs[0].Step != "tts" || errs[0].Message != "Cancelled" {
		t.Errorf("errors %+v", errs)
	}
	if last := evs[len(evs)-1]; last.Type != "done" || *last.OK {
		t.Errorf("last %+v", last)
	}
	t.Logf("exited %s after SIGTERM", elapsed.Round(time.Millisecond))
}

// Phase 10, mechanically: a script of about ten minutes of Hindi speech
// (~9,500 characters) is split into two requests, stitched, joined into one
// MP3 and filed. The real-account run is the owner's.
func TestRunTenMinuteHindiScript(t *testing.T) {
	w := newWorld(t, nil)
	para := "आज हम एजेंटिक एआई के बारे में बात करेंगे। एक भाषा मॉडल अपने आप केवल टेक्स्ट लिख सकता है, लेकिन टूल कॉलिंग से वह प्रोग्राम से काम करवा सकता है। "
	var b strings.Builder
	b.WriteString("title: दस मिनट का एपिसोड\nvoice: Hindi Narrator\nlanguage: hi\nmodel: eleven_v3\n---\n")
	for i := 0; b.Len() < 26000; i++ {
		b.WriteString(para)
		if i%6 == 5 {
			b.WriteString("\n\n")
		}
	}
	file := w.script("long.txt", b.String())
	code, out, errOut := w.h.run("", "run", "--json", "--client", testClient, file)
	if code != 0 {
		t.Fatalf("exit %d\n%s\n%s", code, out, errOut)
	}
	res := results(runEvents(t, out))[0]
	calls := w.eleven.Calls()
	if res.Characters < 9000 || res.Requests < 2 || res.Requests != len(calls) {
		t.Errorf("characters %d, requests %d, TTS calls %d", res.Characters, res.Requests, len(calls))
	}
	for i, c := range calls {
		// eleven_v3 takes language_code and no stitching; every chunk fits.
		if c.ModelID != "eleven_v3" || c.HasPreviousRequestIDs || c.LanguageCode != "hi" || utf8.RuneCountInString(c.Text) > 5000 {
			t.Errorf("call %d: model %s, stitched %v, language %q, %d characters", i, c.ModelID, c.HasPreviousRequestIDs, c.LanguageCode, utf8.RuneCountInString(c.Text))
		}
	}
	local, err := os.ReadFile(res.MP3Path)
	if err != nil {
		t.Fatal(err)
	}
	a, err := mp3.Parse(local)
	if err != nil {
		t.Fatal(err)
	}
	if a.Frames < 2 {
		t.Errorf("joined MP3 has %d frames", a.Frames)
	}
	if filepath.Base(res.MP3Path) != "दस मिनट का एपिसोड.mp3" {
		t.Errorf("mp3 name %q", res.MP3Path)
	}

	// The same script on multilingual v2: stitched, no language_code.
	before := len(w.eleven.Calls())
	if code, out, errOut := w.h.run("", "run", "--json", "--client", testClient, "--model", "eleven_multilingual_v2", file); code != 0 {
		t.Fatalf("exit %d\n%s\n%s", code, out, errOut)
	}
	calls = w.eleven.Calls()[before:]
	for i, c := range calls {
		if c.HasLanguageCode || (i > 0) != c.HasPreviousRequestIDs {
			t.Errorf("multilingual call %d: language %v, stitched %v", i, c.HasLanguageCode, c.HasPreviousRequestIDs)
		}
	}
}
