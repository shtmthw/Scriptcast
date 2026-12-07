package eleven

import (
	"fmt"
	"strings"

	"github.com/shtmthw/scriptcast/internal/events"
)

// IsVoiceID reports whether s has the shape of an ElevenLabs voice ID:
// 20 ASCII letters and digits.
func IsVoiceID(s string) bool {
	if len(s) != 20 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if !('a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9') {
			return false
		}
	}
	return true
}

// VoiceError means a voice name matched no voice, or more than one.
type VoiceError struct {
	Want    string
	Matches []Voice // empty when nothing matched
}

// Code is events.CodeVoiceNotFound, so the GUI opens the voice picker.
func (e *VoiceError) Code() string { return events.CodeVoiceNotFound }

func (e *VoiceError) Error() string {
	switch {
	case e.Want == "":
		return "No voice chosen; pick one in the app or add a \"voice:\" line to the script"
	case len(e.Matches) == 0:
		return fmt.Sprintf("No voice named %q in this ElevenLabs account; check the name or pick a voice in the app", e.Want)
	}
	list := make([]string, len(e.Matches))
	for i, v := range e.Matches {
		list[i] = fmt.Sprintf("%s (%s)", v.Name, v.ID)
	}
	return fmt.Sprintf("%q matches %d voices: %s. Use the full name or the voice ID", e.Want, len(e.Matches), strings.Join(list, ", "))
}

// ResolveVoice finds the voice the script or the GUI names. A voice ID is
// used as is. A name is matched case-insensitively against voices: first the
// whole name, then the part before " - " (ElevenLabs names voices like
// "Sarah - Mature, Reassuring"), then a unique prefix. The first rule with any
// match decides; two or more matches is an error that lists them.
func ResolveVoice(voices []Voice, want string) (Voice, error) {
	w := strings.TrimSpace(want)
	if w == "" {
		return Voice{}, &VoiceError{}
	}
	if IsVoiceID(w) {
		for _, v := range voices {
			if v.ID == w {
				return v, nil
			}
		}
		return Voice{ID: w}, nil
	}
	lower := strings.ToLower(w)
	rules := []func(Voice) bool{
		func(v Voice) bool { return strings.EqualFold(strings.TrimSpace(v.Name), w) },
		func(v Voice) bool {
			before, _, ok := strings.Cut(v.Name, " - ")
			return ok && strings.EqualFold(strings.TrimSpace(before), w)
		},
		func(v Voice) bool { return strings.HasPrefix(strings.ToLower(v.Name), lower) },
	}
	for _, match := range rules {
		var found []Voice
		for _, v := range voices {
			if match(v) {
				found = append(found, v)
			}
		}
		switch len(found) {
		case 0:
			continue
		case 1:
			return found[0], nil
		default:
			return Voice{}, &VoiceError{Want: w, Matches: found}
		}
	}
	return Voice{}, &VoiceError{Want: w}
}
