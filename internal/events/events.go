// Package events writes the core's output: one JSON event per line on stdout
// in --json mode, or human-readable text otherwise. Every string that leaves
// through an Emitter is scrubbed of the secrets registered with AddSecret.
package events

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
)

// Event types.
const (
	TypeStep    = "step"
	TypeLog     = "log"
	TypeWarning = "warning"
	TypeAuthURL = "auth_url"
	TypeError   = "error"
	TypeResult  = "result"
	TypeDone    = "done"
)

// Pipeline steps.
const (
	StepParse   = "parse"
	StepTTS     = "tts"
	StepDrive   = "drive"
	StepDeliver = "deliver"
)

// Step states.
const (
	StatePending = "pending"
	StateRunning = "running"
	StateDone    = "done"
	StateFailed  = "failed"
	StateSkipped = "skipped"
)

// Error codes the GUIs map to buttons. Errors with no GUI action leave Code empty.
const (
	CodeElevenAuth         = "eleven_auth"
	CodeElevenQuota        = "eleven_quota"
	CodeVoiceNotFound      = "voice_not_found"
	CodeGoogleNotConnected = "google_not_connected"
	CodeGoogleReauth       = "google_reauth"
	CodeDriveError         = "drive_error"
	CodePhoneInvalid       = "phone_invalid"
	CodeWhatsAppAuth       = "whatsapp_auth"
	CodeWhatsAppTemplate   = "whatsapp_template"
	CodeSMTPAuth           = "smtp_auth"
	// CodeClientInvalid is a missing, blank or refused --client name (a
	// usage error: nothing was called or spent).
	CodeClientInvalid = "client_invalid"
)

// Event is one line of --json output. Field order matches docs/PLAN.md.
type Event struct {
	Type     string   `json:"type"`
	Job      *int     `json:"job,omitempty"`
	Step     string   `json:"step,omitempty"`
	State    string   `json:"state,omitempty"`
	Code     string   `json:"code,omitempty"`
	Message  string   `json:"message,omitempty"`
	Progress *float64 `json:"progress,omitempty"`
	URL      string   `json:"url,omitempty"`
	Data     any      `json:"data,omitempty"`
	OK       *bool    `json:"ok,omitempty"`
}

// Int, Float and Bool return pointers for the optional Event fields.
func Int(v int) *int           { return &v }
func Float(v float64) *float64 { return &v }
func Bool(v bool) *bool        { return &v }

const (
	redacted = "[redacted]"
	// Secrets shorter than this are not redacted, to avoid mangling ordinary text.
	minSecretLen = 4
)

// Emitter is safe for concurrent use; each event is written with one Write call.
type Emitter struct {
	mu      sync.Mutex
	json    bool
	out     io.Writer
	log     io.Writer
	secrets []string
}

// New returns an Emitter. In JSON mode every event goes to stdout as one JSON
// line. Otherwise step, log, warning, auth_url and error go to stderr as text,
// and Result's human renderer writes to stdout.
func New(stdout, stderr io.Writer, jsonMode bool) *Emitter {
	return &Emitter{json: jsonMode, out: stdout, log: stderr}
}

// JSON reports whether the Emitter writes JSON events.
func (e *Emitter) JSON() bool { return e.json }

// AddSecret registers a value that must never appear in output.
func (e *Emitter) AddSecret(s string) {
	if len(s) < minSecretLen {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, have := range e.secrets {
		if have == s {
			return
		}
	}
	e.secrets = append(e.secrets, s)
	// Longest first, so a secret that contains another is replaced whole.
	sort.Slice(e.secrets, func(i, j int) bool { return len(e.secrets[i]) > len(e.secrets[j]) })
}

// Redact replaces every registered secret in s.
func (e *Emitter) Redact(s string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.redact(s)
}

func (e *Emitter) redact(s string) string {
	for _, sec := range e.secrets {
		s = strings.ReplaceAll(s, sec, redacted)
	}
	return s
}

// redactJSON replaces secrets as they appear inside encoded JSON strings.
func (e *Emitter) redactJSON(b []byte) []byte {
	for _, sec := range e.secrets {
		b = bytes.ReplaceAll(b, jsonEscape(sec), []byte(redacted))
	}
	return b
}

func jsonEscape(s string) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	b := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
	return b[1 : len(b)-1]
}

// rawNEL is U+0085 (NEXT LINE) in UTF-8, and escapedNEL its JSON escape.
var (
	rawNEL     = []byte("\u0085")
	escapedNEL = []byte(`\u0085`)
)

// oneLine makes an encoded event safe for any line splitter: encoding/json
// already escapes every other character that a reader may take for a line
// break (control characters, U+2028, U+2029) but leaves U+0085 as it is,
// and Swift's bytes.lines and Python's str.splitlines split there, so one
// event became two broken halves. 0xC2 0x85 can only be U+0085, because
// 0xC2 never continues another character, and encoding/json writes valid
// UTF-8, so the bytes only ever appear inside a string, where \u0085 means
// the same thing.
func oneLine(b []byte) []byte {
	return bytes.ReplaceAll(b, rawNEL, escapedNEL)
}

// Emit writes one event.
func (e *Emitter) Emit(ev Event) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.json {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(ev); err != nil {
			buf.Reset()
			_ = enc.Encode(Event{Type: TypeError, Job: ev.Job, Step: ev.Step, Message: "internal error: cannot encode a " + ev.Type + " event: " + err.Error()})
		}
		_, _ = e.out.Write(oneLine(e.redactJSON(buf.Bytes())))
		return
	}
	if ev.Type == TypeResult || ev.Type == TypeDone {
		return // Result renders human output itself; done has none.
	}
	_, _ = io.WriteString(e.log, e.redact(humanLine(ev))+"\n")
}

func humanLine(ev Event) string {
	var prefix string
	if ev.Job != nil {
		prefix = fmt.Sprintf("[script %d] ", *ev.Job+1)
	}
	switch ev.Type {
	case TypeStep:
		s := fmt.Sprintf("%s%s: %s", prefix, ev.Step, ev.State)
		if ev.Message != "" {
			s += ", " + ev.Message
		}
		if ev.Progress != nil {
			s += fmt.Sprintf(" (%.0f%%)", *ev.Progress*100)
		}
		return s
	case TypeWarning:
		return prefix + "warning: " + ev.Message
	case TypeError:
		if ev.Step != "" {
			return fmt.Sprintf("%serror in %s step: %s", prefix, ev.Step, ev.Message)
		}
		return prefix + "error: " + ev.Message
	case TypeAuthURL:
		return "Open this link in your browser to continue: " + ev.URL
	default:
		return prefix + ev.Message
	}
}

// Log writes a log event.
func (e *Emitter) Log(msg string) { e.Emit(Event{Type: TypeLog, Message: msg}) }

// Warn writes a warning event.
func (e *Emitter) Warn(msg string) { e.Emit(Event{Type: TypeWarning, Message: msg}) }

// Error writes an error event that belongs to no pipeline step.
func (e *Emitter) Error(code, msg string) { e.Emit(Event{Type: TypeError, Code: code, Message: msg}) }

// Result writes a result event in JSON mode, or calls human with stdout otherwise.
func (e *Emitter) Result(data any, human func(w io.Writer)) {
	if e.json {
		e.Emit(Event{Type: TypeResult, Data: data})
		return
	}
	if human == nil {
		return
	}
	var buf bytes.Buffer
	human(&buf)
	e.mu.Lock()
	defer e.mu.Unlock()
	_, _ = io.WriteString(e.out, e.redact(buf.String()))
}

// Done writes the final event.
func (e *Emitter) Done(ok bool) { e.Emit(Event{Type: TypeDone, OK: Bool(ok)}) }
