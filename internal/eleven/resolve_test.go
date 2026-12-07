package eleven

import (
	"errors"
	"strings"
	"testing"

	"github.com/shtmthw/scriptcast/internal/events"
)

func TestIsVoiceID(t *testing.T) {
	for s, want := range map[string]bool{
		"21m00Tcm4TlvDq8ikWAM":  true,
		"voice000000000000001":  true,
		"Rachel":                false,
		"21m00Tcm4TlvDq8ikWA":   false, // 19
		"21m00Tcm4TlvDq8ikWAMx": false, // 21
		"21m00Tcm4TlvDq8ik WA":  false,
		"21m00Tcm4TlvDq8ik-WA":  false,
		"":                      false,
	} {
		if got := IsVoiceID(s); got != want {
			t.Errorf("IsVoiceID(%q) = %v", s, got)
		}
	}
}

func TestResolveVoice(t *testing.T) {
	voices := []Voice{
		{ID: "id000000000000000001", Name: "Rachel"},
		{ID: "id000000000000000002", Name: "Sarah - Mature, Reassuring, Confident"},
		{ID: "id000000000000000003", Name: "Aria"},
		{ID: "id000000000000000004", Name: "Ariana"},
		{ID: "id000000000000000005", Name: "Brian"},
		{ID: "id000000000000000006", Name: "brian"},
		{ID: "id000000000000000007", Name: "Hindi Narrator"},
		{ID: "id000000000000000008", Name: "Hindi Narrator v2"},
		{ID: "id000000000000000009", Name: "Laura - Upbeat"},
		{ID: "id000000000000000010", Name: "Laura - Calm"},
		{ID: "id000000000000000011", Name: "आवाज़ - हिंदी"},
		{ID: "id000000000000000012", Name: "Roger - Laid-Back, Casual"},
	}
	ok := []struct{ want, id string }{
		{"Rachel", "id000000000000000001"},
		{"  rachel ", "id000000000000000001"},                             // case-insensitive, trimmed
		{"SARAH - MATURE, REASSURING, CONFIDENT", "id000000000000000002"}, // exact beats the rest
		{"sarah", "id000000000000000002"},                                 // part before " - "
		{"Aria", "id000000000000000003"},                                  // exact beats the prefix of Ariana
		{"Arian", "id000000000000000004"},                                 // unique prefix
		{"Hindi Narrator", "id000000000000000007"},                        // exact beats the prefix
		{"Hindi Narrator v", "id000000000000000008"},                      // unique prefix
		{"आवाज़", "id000000000000000011"},                                 // Devanagari, part before " - "
		{"Rog", "id000000000000000012"},                                   // unique prefix of a full name
		{"id000000000000000003", "id000000000000000003"},                  // an ID in the list
		{"ZZZZZZZZZZZZZZZZZZZ1", "ZZZZZZZZZZZZZZZZZZZ1"},                  // an ID used as is
	}
	for _, tc := range ok {
		v, err := ResolveVoice(voices, tc.want)
		if err != nil || v.ID != tc.id {
			t.Errorf("ResolveVoice(%q) = %+v, %v; want %s", tc.want, v, err, tc.id)
		}
	}

	bad := []struct {
		want    string
		matches int
	}{
		{"Brian", 2},  // two exact matches
		{"Laura", 2},  // two voices before " - "
		{"Ar", 2},     // prefix of Aria and Ariana
		{"Hindi", 2},  // prefix of both narrators
		{"Nobody", 0}, // no match
		{"", 0},
		{"   ", 0},
	}
	for _, tc := range bad {
		_, err := ResolveVoice(voices, tc.want)
		var ve *VoiceError
		if !errors.As(err, &ve) {
			t.Errorf("ResolveVoice(%q) err = %v, want *VoiceError", tc.want, err)
			continue
		}
		if len(ve.Matches) != tc.matches {
			t.Errorf("ResolveVoice(%q) matches = %v, want %d", tc.want, ve.Matches, tc.matches)
		}
		if ErrorCode(err) != events.CodeVoiceNotFound {
			t.Errorf("ResolveVoice(%q) code = %q", tc.want, ErrorCode(err))
		}
		// Ambiguous names list every match by name and ID.
		for _, m := range ve.Matches {
			if !strings.Contains(err.Error(), m.Name) || !strings.Contains(err.Error(), m.ID) {
				t.Errorf("ResolveVoice(%q) message %q does not list %s (%s)", tc.want, err, m.Name, m.ID)
			}
		}
	}
	if _, err := ResolveVoice(voices, "Nobody"); !strings.Contains(err.Error(), `"Nobody"`) {
		t.Errorf("not-found message = %q", err)
	}
}
