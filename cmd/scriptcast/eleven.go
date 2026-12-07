package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/shtmthw/scriptcast/internal/eleven"
	"github.com/shtmthw/scriptcast/internal/events"
	"github.com/shtmthw/scriptcast/internal/secrets"
)

// elevenCommand parses the flags of voices, models and quota (only --json),
// reads the API key and builds a client. When client is nil, the command
// has already reported the problem and should return code.
func elevenCommand(ctx context.Context, a *app, name string, args []string) (ev *events.Emitter, client *eleven.Client, code int) {
	usage := "scriptcast " + name + " [--json]"
	fs := newFlagSet(name)
	jsonOut := jsonFlag(fs)
	pos, err := parseArgs(fs, args)
	ev = events.New(a.stdout, a.stderr, *jsonOut || (err != nil && hasJSONFlag(args)))
	if err != nil {
		return ev, nil, flagError(a, ev, usage, err)
	}
	if len(pos) > 0 {
		return ev, nil, usageError(ev, name+" takes no arguments")
	}
	store, err := a.openSecrets(ctx)
	if err != nil {
		return ev, nil, failure(ev, "cannot open the secrets store: "+err.Error())
	}
	key, err := store.Get(ctx, secrets.ElevenLabsAPIKey)
	switch {
	case errors.Is(err, secrets.ErrNotFound):
		ev.Error(events.CodeElevenAuth, "No ElevenLabs API key is set. Add it in Settings, Accounts, or pipe it into \"scriptcast secret set elevenlabs_api_key\"")
		ev.Done(false)
		return ev, nil, exitUsage
	case err != nil:
		return ev, nil, failure(ev, "cannot read elevenlabs_api_key: "+err.Error())
	}
	ev.AddSecret(key)
	client, err = eleven.New(eleven.BaseURLFromEnv(), key)
	if err != nil {
		if errors.Is(err, eleven.ErrBadAPIKey) {
			ev.Error(events.CodeElevenAuth, err.Error())
			ev.Done(false)
			return ev, nil, exitUsage
		}
		return ev, nil, usageError(ev, eleven.BaseURLEnv+": "+err.Error())
	}
	client.Log = ev.Log
	return ev, client, exitOK
}

// elevenFailure reports an ElevenLabs error with its GUI code and returns 1.
func elevenFailure(ctx context.Context, ev *events.Emitter, err error) int {
	msg := err.Error()
	if ctx.Err() != nil {
		msg = "Cancelled"
	}
	ev.Error(eleven.ErrorCode(err), msg)
	ev.Done(false)
	return exitFailed
}

// voices

type voicesData struct {
	Voices []eleven.Voice `json:"voices"`
}

func cmdVoices(ctx context.Context, a *app, args []string) int {
	ev, c, code := elevenCommand(ctx, a, "voices", args)
	if c == nil {
		return code
	}
	voices, err := c.Voices(ctx)
	if err != nil {
		return elevenFailure(ctx, ev, err)
	}
	sort.SliceStable(voices, func(i, j int) bool {
		return strings.ToLower(voices[i].Name) < strings.ToLower(voices[j].Name)
	})
	if voices == nil {
		voices = []eleven.Voice{}
	}
	ev.Result(voicesData{Voices: voices}, func(w io.Writer) {
		for _, v := range voices {
			fmt.Fprintf(w, "%-40s %s  %s\n", v.Name, v.ID, v.Category)
		}
		fmt.Fprintf(w, "%d voices\n", len(voices))
	})
	ev.Done(true)
	return exitOK
}

// models

type modelData struct {
	ModelID              string            `json:"model_id"`
	Name                 string            `json:"name"`
	Description          string            `json:"description,omitempty"`
	MaxCharacters        int               `json:"max_characters"` // per request; 0 if ElevenLabs did not say
	Languages            []eleven.Language `json:"languages"`
	SupportsStitching    bool              `json:"supports_stitching"`
	SupportsLanguageCode bool              `json:"supports_language_code"`
}

type modelsData struct {
	Models []modelData `json:"models"`
}

func cmdModels(ctx context.Context, a *app, args []string) int {
	ev, c, code := elevenCommand(ctx, a, "models", args)
	if c == nil {
		return code
	}
	models, err := c.Models(ctx)
	if err != nil {
		return elevenFailure(ctx, ev, err)
	}
	data := modelsData{Models: []modelData{}}
	for _, m := range models {
		if !m.TTS {
			continue // the picker lists text-to-speech models only
		}
		langs := m.Languages
		if langs == nil {
			langs = []eleven.Language{}
		}
		data.Models = append(data.Models, modelData{
			ModelID: m.ID, Name: m.Name, Description: m.Description, MaxCharacters: m.MaxChars, Languages: langs,
			SupportsStitching: eleven.SupportsStitching(m.ID), SupportsLanguageCode: eleven.SupportsLanguageCode(m.ID),
		})
	}
	ev.Result(data, func(w io.Writer) {
		for _, m := range data.Models {
			limit := "limit unknown"
			if m.MaxCharacters > 0 {
				limit = thousands(int64(m.MaxCharacters)) + " characters per request"
			}
			fmt.Fprintf(w, "%-26s %-34s %s\n", m.ModelID, m.Name, limit)
		}
	})
	ev.Done(true)
	return exitOK
}

// quota

type quotaData struct {
	// Available is false when the key may not read the subscription; the
	// GUI then hides the credits line (Message says why).
	Available bool   `json:"available"`
	Message   string `json:"message,omitempty"`
	*quotaNumbers
}

type quotaNumbers struct {
	Tier           string `json:"tier"`
	CharacterCount int    `json:"character_count"`
	CharacterLimit int    `json:"character_limit"`
	CharactersLeft int    `json:"characters_left"`
	NextResetUnix  int64  `json:"next_reset_unix,omitempty"`
	Status         string `json:"status"`
	CanExtend      bool   `json:"can_extend"`
}

func cmdQuota(ctx context.Context, a *app, args []string) int {
	ev, c, code := elevenCommand(ctx, a, "quota", args)
	if c == nil {
		return code
	}
	sub, err := c.Subscription(ctx)
	if eleven.IsMissingPermission(err) {
		data := quotaData{Message: err.Error()}
		ev.Result(data, func(w io.Writer) { fmt.Fprintln(w, "Credits unknown: "+data.Message) })
		ev.Done(true)
		return exitOK
	}
	if err != nil {
		return elevenFailure(ctx, ev, err)
	}
	data := quotaData{Available: true, quotaNumbers: &quotaNumbers{
		Tier: sub.Tier, CharacterCount: sub.CharacterCount, CharacterLimit: sub.CharacterLimit,
		CharactersLeft: sub.CharactersLeft(), NextResetUnix: sub.NextResetUnix, Status: sub.Status, CanExtend: sub.CanExtend,
	}}
	ev.Result(data, func(w io.Writer) {
		fmt.Fprintf(w, "%s of %s credits left (%s plan, %s)", thousands(int64(sub.CharactersLeft())), thousands(int64(sub.CharacterLimit)), sub.Tier, sub.Status)
		if sub.NextResetUnix > 0 {
			fmt.Fprintf(w, "; resets %s", time.Unix(sub.NextResetUnix, 0).Format("2 Jan 2006"))
		}
		fmt.Fprintln(w)
	})
	ev.Done(true)
	return exitOK
}

// thousands formats n with comma separators: 82000 -> "82,000".
func thousands(n int64) string {
	s := strconv.FormatInt(n, 10)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	var b strings.Builder
	for i, r := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	if neg {
		return "-" + b.String()
	}
	return b.String()
}
