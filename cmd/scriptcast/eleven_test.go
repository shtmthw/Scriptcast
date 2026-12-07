package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/shtmthw/scriptcast/internal/eleven"
	"github.com/shtmthw/scriptcast/internal/eleven/eleventest"
)

const cliKey = "sk_cli_test_key_000000000001"

// elevenHarness is a harness whose ElevenLabs key is set and whose base URL
// points at a fake ElevenLabs.
func elevenHarness(t *testing.T) (*harness, *eleventest.Server) {
	h := newHarness(t)
	srv := eleventest.New(cliKey)
	t.Cleanup(srv.Close)
	t.Setenv(eleven.BaseURLEnv, srv.URL)
	if err := h.mem.Set(context.Background(), "elevenlabs_api_key", cliKey); err != nil {
		t.Fatal(err)
	}
	return h, srv
}

func resultData(t *testing.T, out string, v any) {
	t.Helper()
	evs := decodeEvents(t, out)
	lastDone(t, evs, true)
	for _, e := range evs {
		if e.Type == "result" {
			if err := json.Unmarshal(e.Data, v); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatalf("no result event in %q", out)
}

func TestVoicesJSON(t *testing.T) {
	h, srv := elevenHarness(t)
	srv.PageCap = 2
	code, out, errOut := h.run("", "voices", "--json")
	if code != 0 {
		t.Fatalf("exit %d: %s %s", code, out, errOut)
	}
	if strings.Contains(out+errOut, cliKey) {
		t.Fatal("output shows the API key")
	}
	var data struct {
		Voices []struct {
			VoiceID     string            `json:"voice_id"`
			Name        string            `json:"name"`
			Category    string            `json:"category"`
			Description string            `json:"description"`
			Labels      map[string]string `json:"labels"`
			PreviewURL  string            `json:"preview_url"`
		} `json:"voices"`
	}
	resultData(t, out, &data)
	var names []string
	for _, v := range data.Voices {
		names = append(names, v.Name)
	}
	// Every page, sorted by name for the picker.
	want := []string{"Aria", "Ariana", "Hindi Narrator", "Rachel", "Sarah - Mature, Reassuring, Confident"}
	if strings.Join(names, "|") != strings.Join(want, "|") {
		t.Errorf("names = %q, want %q", names, want)
	}
	r := data.Voices[3]
	if r.VoiceID != eleventest.VoiceID(1) || r.Category != "premade" || r.Description != "Calm narration" || r.Labels["accent"] != "american" || r.PreviewURL == "" {
		t.Errorf("Rachel = %+v", r)
	}
}

func TestVoicesHuman(t *testing.T) {
	h, _ := elevenHarness(t)
	code, out, _ := h.run("", "voices")
	if code != 0 || !strings.Contains(out, "Rachel") || !strings.Contains(out, eleventest.VoiceID(1)) {
		t.Errorf("exit %d:\n%s", code, out)
	}
}

func TestModelsJSON(t *testing.T) {
	h, _ := elevenHarness(t)
	code, out, errOut := h.run("", "models", "--json")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	var data struct {
		Models []struct {
			ModelID              string `json:"model_id"`
			Name                 string `json:"name"`
			MaxCharacters        int    `json:"max_characters"`
			SupportsStitching    bool   `json:"supports_stitching"`
			SupportsLanguageCode bool   `json:"supports_language_code"`
			Languages            []struct {
				LanguageID string `json:"language_id"`
				Name       string `json:"name"`
			} `json:"languages"`
		} `json:"models"`
	}
	resultData(t, out, &data)
	got := map[string]int{}
	for i, m := range data.Models {
		got[m.ModelID] = i
	}
	if _, ok := got["eleven_multilingual_sts_v2"]; ok {
		t.Error("lists a model that cannot do text-to-speech")
	}
	if len(data.Models) != 5 {
		t.Errorf("%d models, want the 5 text-to-speech ones", len(data.Models))
	}
	v3 := data.Models[got["eleven_v3"]]
	if v3.MaxCharacters != 5000 || v3.SupportsStitching || !v3.SupportsLanguageCode {
		t.Errorf("eleven_v3 = %+v", v3)
	}
	mv2 := data.Models[got["eleven_multilingual_v2"]]
	if mv2.MaxCharacters != 10000 || !mv2.SupportsStitching || mv2.SupportsLanguageCode || len(mv2.Languages) != 3 || mv2.Languages[1].LanguageID != "hi" {
		t.Errorf("eleven_multilingual_v2 = %+v", mv2)
	}
	if code, out, _ := h.run("", "models"); code != 0 || !strings.Contains(out, "eleven_v3") {
		t.Errorf("human: exit %d\n%s", code, out)
	}
}

type quotaJSON struct {
	Available      bool   `json:"available"`
	Message        string `json:"message"`
	Tier           string `json:"tier"`
	CharacterCount int    `json:"character_count"`
	CharacterLimit int    `json:"character_limit"`
	CharactersLeft int    `json:"characters_left"`
	NextResetUnix  int64  `json:"next_reset_unix"`
	Status         string `json:"status"`
}

func TestQuotaJSON(t *testing.T) {
	h, _ := elevenHarness(t)
	code, out, errOut := h.run("", "quota", "--json")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	var q quotaJSON
	resultData(t, out, &q)
	if !q.Available || q.Tier != "creator" || q.CharacterCount != 18000 || q.CharacterLimit != 100000 || q.CharactersLeft != 82000 || q.NextResetUnix != 1798761600 || q.Status != "active" {
		t.Errorf("quota = %+v", q)
	}
	if code, out, _ := h.run("", "quota"); code != 0 || !strings.Contains(out, "82,000") {
		t.Errorf("human: exit %d\n%s", code, out)
	}
}

// The plan: skip the credits line quietly if the key lacks permission.
func TestQuotaWithoutUserReadIsNotAFailure(t *testing.T) {
	h, srv := elevenHarness(t)
	srv.NoUserRead = true
	code, out, _ := h.run("", "quota", "--json")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	var q quotaJSON
	resultData(t, out, &q)
	if q.Available || !strings.Contains(q.Message, "user_read") {
		t.Errorf("quota = %+v", q)
	}
	for _, e := range decodeEvents(t, out) {
		if e.Type == "error" {
			t.Errorf("error event: %+v", e)
		}
	}
}

func TestElevenCommandsWithoutAKey(t *testing.T) {
	h, _ := elevenHarness(t)
	if err := h.mem.Delete(context.Background(), "elevenlabs_api_key"); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{"voices", "models", "quota"} {
		code, out, _ := h.run("", cmd, "--json")
		evs := decodeEvents(t, out)
		lastDone(t, evs, false)
		if code != 2 || evs[0].Type != "error" || evs[0].Code != "eleven_auth" || !strings.Contains(evs[0].Message, "secret set elevenlabs_api_key") {
			t.Errorf("%s: exit %d, events %+v", cmd, code, evs)
		}
	}
}

func TestElevenCommandsWithAWrongKey(t *testing.T) {
	h, _ := elevenHarness(t)
	const wrong = "sk_cli_wrong_key_0000000002"
	h.env["SCRIPTCAST_SECRET_ELEVENLABS_API_KEY"] = wrong // the headless override wins
	for _, cmd := range []string{"voices", "models", "quota"} {
		code, out, errOut := h.run("", cmd, "--json")
		evs := decodeEvents(t, out)
		lastDone(t, evs, false)
		if code != 1 || evs[0].Type != "error" || evs[0].Code != "eleven_auth" {
			t.Errorf("%s: exit %d, events %+v", cmd, code, evs)
		}
		if strings.Contains(out+errOut, wrong) {
			t.Errorf("%s: output shows the key", cmd)
		}
	}
}

func TestElevenCommandsUnreachable(t *testing.T) {
	h, srv := elevenHarness(t)
	srv.Close()
	code, out, _ := h.run("", "models", "--json")
	evs := decodeEvents(t, out)
	lastDone(t, evs, false)
	if code != 1 || evs[0].Type != "error" || !strings.Contains(evs[0].Message, "ElevenLabs") {
		t.Errorf("exit %d, events %+v", code, evs)
	}
}

func TestElevenCommandsBadBaseURL(t *testing.T) {
	h, _ := elevenHarness(t)
	t.Setenv(eleven.BaseURLEnv, "http://example.com")
	code, out, _ := h.run("", "voices", "--json")
	evs := decodeEvents(t, out)
	lastDone(t, evs, false)
	if code != 2 || !strings.Contains(evs[0].Message, eleven.BaseURLEnv) {
		t.Errorf("exit %d, events %+v", code, evs)
	}
}

func TestElevenCommandsTakeNoArguments(t *testing.T) {
	h, srv := elevenHarness(t)
	for _, cmd := range []string{"voices", "models", "quota"} {
		if code, out, _ := h.run("", cmd, "extra", "--json"); code != 2 {
			t.Errorf("%s extra: exit %d", cmd, code)
		} else {
			lastDone(t, decodeEvents(t, out), false)
		}
	}
	if len(srv.VoiceQueries()) != 0 {
		t.Error("a usage error still called ElevenLabs")
	}
}
