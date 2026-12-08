package events

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"testing"
)

// The lines below are the event examples from docs/PLAN.md "Core CLI contract".
// Emitting them must produce byte-identical JSON lines.
func TestJSONMatchesPlanExamples(t *testing.T) {
	var out, log bytes.Buffer
	e := New(&out, &log, true)

	type delivery struct {
		Channel string `json:"channel"`
		To      string `json:"to"`
		Status  string `json:"status"`
		Detail  string `json:"detail"`
	}
	type result struct {
		Title      string     `json:"title"`
		FolderURL  string     `json:"folder_url"`
		MP3Path    string     `json:"mp3_path"`
		Characters int        `json:"characters"`
		Deliveries []delivery `json:"deliveries"`
	}

	e.Emit(Event{Type: TypeStep, Job: Int(0), Step: StepTTS, State: StateRunning, Message: "Request 2 of 4", Progress: Float(0.5)})
	e.Warn("No Secret Service found; secrets are in a 0600 file")
	e.Emit(Event{Type: TypeAuthURL, URL: "https://accounts.google.com/o/oauth2/v2/auth?..."})
	e.Emit(Event{Type: TypeError, Job: Int(0), Step: StepDrive, Code: CodeGoogleReauth, Message: "Google connection expired, reconnect in Settings"})
	e.Emit(Event{Type: TypeResult, Job: Int(0), Data: result{
		Title: "...", FolderURL: "...", MP3Path: "...", Characters: 4213,
		Deliveries: []delivery{{Channel: "whatsapp", To: "+8801712345678", Status: "sent", Detail: "wamid..."}},
	}})
	e.Done(true)

	want := strings.Join([]string{
		`{"type":"step","job":0,"step":"tts","state":"running","message":"Request 2 of 4","progress":0.5}`,
		`{"type":"warning","message":"No Secret Service found; secrets are in a 0600 file"}`,
		`{"type":"auth_url","url":"https://accounts.google.com/o/oauth2/v2/auth?..."}`,
		`{"type":"error","job":0,"step":"drive","code":"google_reauth","message":"Google connection expired, reconnect in Settings"}`,
		`{"type":"result","job":0,"data":{"title":"...","folder_url":"...","mp3_path":"...","characters":4213,"deliveries":[{"channel":"whatsapp","to":"+8801712345678","status":"sent","detail":"wamid..."}]}}`,
		`{"type":"done","ok":true}`,
	}, "\n") + "\n"
	if got := out.String(); got != want {
		t.Errorf("JSON lines differ\n got: %s\nwant: %s", got, want)
	}
	if log.Len() != 0 {
		t.Errorf("JSON mode wrote to stderr: %q", log.String())
	}
}

func TestDoneFalseKeepsOK(t *testing.T) {
	var out bytes.Buffer
	e := New(&out, &bytes.Buffer{}, true)
	e.Done(false)
	if got := out.String(); got != `{"type":"done","ok":false}`+"\n" {
		t.Errorf("got %q", got)
	}
}

func TestURLsAreNotHTMLEscaped(t *testing.T) {
	var out bytes.Buffer
	e := New(&out, &bytes.Buffer{}, true)
	e.Emit(Event{Type: TypeAuthURL, URL: "https://x.test/?a=1&b=<2>"})
	if !strings.Contains(out.String(), `"https://x.test/?a=1&b=<2>"`) {
		t.Errorf("URL was escaped: %s", out.String())
	}
}

func TestErrorWithoutCodeOmitsIt(t *testing.T) {
	var out bytes.Buffer
	e := New(&out, &bytes.Buffer{}, true)
	e.Error("", "bad flag")
	if got := out.String(); got != `{"type":"error","message":"bad flag"}`+"\n" {
		t.Errorf("got %q", got)
	}
}

func TestErrorCodesMatchPlan(t *testing.T) {
	want := []string{"eleven_auth", "eleven_quota", "voice_not_found", "google_not_connected", "google_reauth",
		"drive_error", "phone_invalid", "whatsapp_auth", "whatsapp_template", "smtp_auth", "client_invalid"}
	got := []string{CodeElevenAuth, CodeElevenQuota, CodeVoiceNotFound, CodeGoogleNotConnected, CodeGoogleReauth,
		CodeDriveError, CodePhoneInvalid, CodeWhatsAppAuth, CodeWhatsAppTemplate, CodeSMTPAuth, CodeClientInvalid}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("codes = %v, want %v", got, want)
	}
}

func TestRedactsSecretsInEveryField(t *testing.T) {
	const secret = "sk_live_0123456789abcdef"
	const awkward = `pa"ss\word<&>`
	var out, log bytes.Buffer
	e := New(&out, &log, true)
	e.AddSecret(secret)
	e.AddSecret(awkward)

	e.Error(CodeElevenAuth, "upstream said: invalid key "+secret)
	e.Emit(Event{Type: TypeLog, Message: "smtp: auth failed for " + awkward})
	e.Emit(Event{Type: TypeAuthURL, URL: "https://x.test/?token=" + secret})
	e.Result(map[string]string{"echo": secret, "pw": awkward}, nil)

	got := out.String()
	for _, leak := range []string{secret, awkward, `pa\"ss\\word`} {
		if strings.Contains(got, leak) {
			t.Errorf("output leaks %q:\n%s", leak, got)
		}
	}
	if c := strings.Count(got, "[redacted]"); c != 5 {
		t.Errorf("want 5 redactions, got %d:\n%s", c, got)
	}
	for _, line := range strings.Split(strings.TrimSpace(got), "\n") {
		var v map[string]any
		if err := json.Unmarshal([]byte(line), &v); err != nil {
			t.Errorf("redacted line is not JSON: %s: %v", line, err)
		}
	}
}

func TestRedactsInHumanMode(t *testing.T) {
	const secret = "tok-abcdefgh"
	var out, log bytes.Buffer
	e := New(&out, &log, false)
	e.AddSecret(secret)
	e.Error("", "failed with "+secret)
	e.Warn("warn " + secret)
	e.Result(nil, func(w io.Writer) { io.WriteString(w, "result "+secret+"\n") })
	if strings.Contains(out.String()+log.String(), secret) {
		t.Errorf("leak: stdout=%q stderr=%q", out.String(), log.String())
	}
}

func TestShortAndEmptySecretsAreIgnored(t *testing.T) {
	var out bytes.Buffer
	e := New(&out, &bytes.Buffer{}, true)
	e.AddSecret("")
	e.AddSecret("abc")
	e.Log("abc is fine")
	if !strings.Contains(out.String(), "abc is fine") {
		t.Errorf("short secret was redacted: %s", out.String())
	}
}

func TestHumanModeRouting(t *testing.T) {
	var out, log bytes.Buffer
	e := New(&out, &log, false)
	e.Emit(Event{Type: TypeStep, Job: Int(0), Step: StepTTS, State: StateRunning, Message: "Request 2 of 4", Progress: Float(0.5)})
	e.Warn("careful")
	e.Log("hello")
	e.Error(CodeDriveError, "boom")
	e.Emit(Event{Type: TypeAuthURL, URL: "https://accounts.google.com/x"})
	e.Result(struct{}{}, func(w io.Writer) { io.WriteString(w, "the result\n") })
	e.Done(true)

	if out.String() != "the result\n" {
		t.Errorf("stdout = %q, want only the human result", out.String())
	}
	for _, want := range []string{"tts", "Request 2 of 4", "50%", "warning: careful", "hello", "error: boom", "https://accounts.google.com/x"} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("stderr missing %q:\n%s", want, log.String())
		}
	}
}

func TestConcurrentEmitsStayOnePerLine(t *testing.T) {
	var out bytes.Buffer
	e := New(&out, &bytes.Buffer{}, true)
	var wg sync.WaitGroup
	for i := range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e.Emit(Event{Type: TypeStep, Job: Int(i), Step: StepParse, State: StateDone, Message: strings.Repeat("x", 500)})
		}()
	}
	wg.Wait()
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 50 {
		t.Fatalf("got %d lines, want 50", len(lines))
	}
	for _, l := range lines {
		var ev Event
		if err := json.Unmarshal([]byte(l), &ev); err != nil || ev.Type != TypeStep {
			t.Fatalf("bad line %q: %v", l, err)
		}
	}
}

func TestUnencodableDataBecomesErrorEvent(t *testing.T) {
	var out bytes.Buffer
	e := New(&out, &bytes.Buffer{}, true)
	e.Result(map[string]any{"f": func() {}}, nil)
	var ev Event
	if err := json.Unmarshal(out.Bytes(), &ev); err != nil {
		t.Fatalf("not JSON: %q", out.String())
	}
	if ev.Type != TypeError {
		t.Errorf("type = %q, want error", ev.Type)
	}
}

// bugs.txt item 2: an event must stay one line for every line splitter the
// apps (or anyone) might use. Swift's bytes.lines and Python's
// str.splitlines also split at U+0085, U+2028, U+2029 and the C0 separators;
// encoding/json escaped all of those but U+0085.
func TestEveryEventIsOneLineForAnySplitter(t *testing.T) {
	breakers := []string{"\n", "\r", "\v", "\f", "\x1c", "\x1d", "\x1e", "\u0085", " ", " "}
	var nasty strings.Builder
	for _, b := range breakers {
		nasty.WriteString("Ep" + b + "5 ")
	}
	text := nasty.String() + "…" // a real ellipsis stays as it is
	secret := "sk_live\u0085secret"

	var out bytes.Buffer
	e := New(&out, &bytes.Buffer{}, true)
	e.AddSecret(secret)
	e.Emit(Event{Type: TypeError, Job: Int(0), Step: StepParse, Message: text + " key " + secret})
	e.Result(map[string]any{"title": text, "file": "/tmp/Ep\u00855.txt"}, nil)
	e.Warn(text)

	raw := out.String()
	for _, b := range breakers[1:] { // the final "\n" of each line is allowed
		if strings.Contains(raw, b) {
			t.Errorf("raw output holds %q: %q", b, raw)
		}
	}
	if strings.Contains(raw, secret) || strings.Contains(raw, "secret") {
		t.Errorf("secret leaked: %q", raw)
	}
	if !strings.Contains(raw, `\u0085`) || !strings.Contains(raw, "…") {
		t.Errorf("want \\u0085 escaped and the ellipsis kept: %q", raw)
	}
	// Splitting on every line break Python's splitlines knows gives
	// exactly the three events, each decoding back to the same text.
	lines := strings.FieldsFunc(raw, func(r rune) bool {
		return r == '\n' || r == '\r' || r == '\v' || r == '\f' || r == 0x1c || r == 0x1d || r == 0x1e || r == 0x85 || r == 0x2028 || r == 0x2029
	})
	if len(lines) != 3 {
		t.Fatalf("%d lines, want 3: %q", len(lines), raw)
	}
	var ev Event
	if err := json.Unmarshal([]byte(lines[0]), &ev); err != nil || ev.Message != text+" key [redacted]" {
		t.Errorf("error event: %v, message %q", err, ev.Message)
	}
	var res struct {
		Data map[string]string `json:"data"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &res); err != nil || res.Data["title"] != text || res.Data["file"] != "/tmp/Ep\u00855.txt" {
		t.Errorf("result event: %v, data %q", err, res.Data)
	}
}
