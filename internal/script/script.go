// Package script reads a Scriptcast script file: an optional "key: value"
// header above a line containing only "---", then the text to voice.
// The format is described in docs/PLAN.md, "Script file format".
package script

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxBytes is the largest script accepted (docs/PLAN.md security checklist).
const MaxBytes = 1 << 20

// Header keys.
const (
	KeyTitle    = "title"
	KeyVoice    = "voice"
	KeyModel    = "model"
	KeyLanguage = "language"
	KeyWhatsApp = "whatsapp"
	KeyEmail    = "email"
)

var knownKeys = []string{KeyTitle, KeyVoice, KeyModel, KeyLanguage, KeyWhatsApp, KeyEmail}

const separator = "---"

// Script is a parsed script file. Header values are empty when the header
// does not set them.
type Script struct {
	Title    string // header title, else the file name minus ".txt"
	Voice    string // voice name or ID, as written
	Model    string
	Language string // ISO 639-1, lower case
	WhatsApp []string
	Email    []string

	HasHeader  bool
	Text       string // the text to voice
	Characters int    // Unicode code points in Text
	Warnings   []string
}

// Error is a problem that stops a script from being used. Line is 1-based,
// or 0 when the problem concerns the whole file.
type Error struct {
	File string
	Line int
	Msg  string
}

func (e *Error) Error() string {
	if e.Line > 0 {
		return fmt.Sprintf("%s: line %d: %s", e.File, e.Line, e.Msg)
	}
	return fmt.Sprintf("%s: %s", e.File, e.Msg)
}

// ParseFile reads and parses the script at path, refusing files over MaxBytes.
func ParseFile(path string) (*Script, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxBytes+1))
	if err != nil {
		return nil, err
	}
	return Parse(path, data)
}

// Parse parses a script. name is the file's name or path; its base name gives
// the default title and prefixes error messages.
func Parse(name string, data []byte) (*Script, error) {
	base := filepath.Base(name)
	fail := func(line int, format string, args ...any) (*Script, error) {
		return nil, &Error{File: base, Line: line, Msg: fmt.Sprintf(format, args...)}
	}

	text, err := normalize(data)
	if err != nil {
		return fail(0, "%s", err)
	}
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRightFunc(l, unicode.IsSpace)
	}

	s := &Script{}
	body := lines
	if sep := separatorLine(lines); sep >= 0 {
		header, ok, warning := readHeader(lines[:sep])
		if ok {
			s.HasHeader = true
			body = lines[sep+1:]
			if err := s.apply(header); err != nil {
				err.File = base
				return nil, err
			}
		} else if warning != "" {
			s.Warnings = append(s.Warnings, warning)
		}
	}

	s.Text = trimBlank(strings.Join(body, "\n"))
	if s.Text == "" {
		return fail(0, "has no script text")
	}
	s.Characters = Characters(s.Text)

	if s.Title == "" {
		s.Title = trimBlank(titleFromFileName(base))
		if s.Title == "" {
			return fail(0, `has no title: add a "title:" line above "---" or rename the file`)
		}
		// Found by FuzzParse: a Linux file name need not be UTF-8, and the
		// title becomes a Drive folder name and JSON text.
		if !utf8.ValidString(s.Title) || strings.ContainsFunc(s.Title, unicode.IsControl) {
			return fail(0, `has a file name that is not plain text, so it cannot be the title: add a "title:" line above "---" or rename the file`)
		}
	}
	return s, nil
}

// Characters counts Unicode code points, the unit ElevenLabs bills by.
func Characters(s string) int { return utf8.RuneCountInString(s) }

// SplitList splits a comma-separated list, trims each item and drops empty
// items and exact repeats.
func SplitList(s string) []string {
	var out []string
	for _, item := range strings.Split(s, ",") {
		item = strings.TrimSpace(item)
		if item == "" || slices.Contains(out, item) {
			continue
		}
		out = append(out, item)
	}
	return out
}

// normalize checks that data is UTF-8 text, strips a BOM and turns CRLF and
// lone CR into LF.
func normalize(data []byte) (string, error) {
	if len(data) > MaxBytes {
		return "", fmt.Errorf("is larger than 1 MB; split it into several scripts")
	}
	if bytes.HasPrefix(data, []byte{0xFF, 0xFE}) || bytes.HasPrefix(data, []byte{0xFE, 0xFF}) {
		return "", fmt.Errorf("is saved as UTF-16; save it as UTF-8 text")
	}
	data = bytes.TrimPrefix(data, []byte("\ufeff"))
	if bytes.IndexByte(data, 0) >= 0 {
		return "", fmt.Errorf("contains NUL bytes, so it is not plain text; save it as UTF-8 text")
	}
	if !utf8.Valid(data) {
		return "", fmt.Errorf("is not valid UTF-8; save it as UTF-8 text")
	}
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	return strings.ReplaceAll(text, "\r", "\n"), nil
}

// separatorLine returns the index of the first "---" line, or -1.
func separatorLine(lines []string) int {
	for i, l := range lines {
		if strings.TrimSpace(l) == separator {
			return i
		}
	}
	return -1
}

type field struct {
	key, value string
	line       int // 1-based
}

// readHeader reports whether every line is blank or a known "key: value".
// When it is not, but some line is a known key, the warning explains why the
// block was read as script.
func readHeader(lines []string) (fields []field, ok bool, warning string) {
	firstBad := -1
	for i, l := range lines {
		if strings.TrimSpace(l) == "" {
			continue
		}
		key, value, isKey := splitKey(l)
		if isKey && slices.Contains(knownKeys, key) {
			fields = append(fields, field{key: key, value: value, line: i + 1})
			continue
		}
		if firstBad < 0 {
			firstBad = i
		}
	}
	if firstBad < 0 {
		return fields, true, ""
	}
	if len(fields) == 0 {
		return nil, false, "" // ordinary script text that happens to contain "---"
	}
	key, _, isKey := splitKey(lines[firstBad])
	if isKey {
		return nil, false, fmt.Sprintf(`line %d: %q is not a header key (%s), so the whole file is read as script`,
			firstBad+1, key, strings.Join(knownKeys, ", "))
	}
	return nil, false, fmt.Sprintf(`line %d above "---" is not a "key: value" header line, so the whole file is read as script`,
		firstBad+1)
}

// splitKey splits "key: value". isKey is false when the text before the
// colon cannot be a key (empty, too long, or not a single word).
func splitKey(line string) (key, value string, isKey bool) {
	k, v, found := strings.Cut(line, ":")
	if !found {
		return "", "", false
	}
	k = strings.ToLower(strings.TrimSpace(k))
	if k == "" || len(k) > 20 {
		return "", "", false
	}
	for _, r := range k {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return "", "", false
		}
	}
	return k, trimBlank(v), true
}

// trimBlank trims whitespace and invisible format characters (a stray
// byte order mark, zero-width spaces) from both ends. FuzzParse found a
// script whose whole text was a byte order mark after a space. Format
// characters inside the text stay: Bengali and Devanagari need the
// zero-width joiners.
func trimBlank(s string) string {
	return strings.TrimFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.Is(unicode.Cf, r) })
}

func (s *Script) apply(fields []field) *Error {
	seen := map[string]bool{}
	for _, f := range fields {
		if seen[f.key] && f.key != KeyWhatsApp && f.key != KeyEmail {
			s.Warnings = append(s.Warnings, fmt.Sprintf("line %d: %q appears more than once; using the last value", f.line, f.key))
		}
		seen[f.key] = true
		switch f.key {
		case KeyTitle:
			if f.value == "" {
				return &Error{Line: f.line, Msg: `the "title:" line is empty`}
			}
			s.Title = f.value
		case KeyVoice:
			s.Voice = f.value
		case KeyModel:
			s.Model = f.value
		case KeyLanguage:
			if f.value != "" && !isLanguageCode(f.value) {
				return &Error{Line: f.line, Msg: fmt.Sprintf(`language %q must be a two-letter ISO 639-1 code such as "hi"`, f.value)}
			}
			s.Language = strings.ToLower(f.value)
		case KeyWhatsApp:
			s.WhatsApp = appendNew(s.WhatsApp, SplitList(f.value))
		case KeyEmail:
			s.Email = appendNew(s.Email, SplitList(f.value))
		}
	}
	return nil
}

func isLanguageCode(v string) bool {
	if len(v) != 2 {
		return false
	}
	for _, r := range v {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			return false
		}
	}
	return true
}

func titleFromFileName(base string) string {
	if ext := filepath.Ext(base); strings.EqualFold(ext, ".txt") {
		return strings.TrimSuffix(base, ext)
	}
	return base
}

func appendNew(list, items []string) []string {
	for _, it := range items {
		if !slices.Contains(list, it) {
			list = append(list, it)
		}
	}
	return list
}
