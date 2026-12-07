package eleven

import (
	"context"
	"fmt"
	"net/url"
	"strings"
)

// Voice is one voice the account can use (GET /v2/voices).
type Voice struct {
	ID          string            `json:"voice_id"`
	Name        string            `json:"name"`
	Category    string            `json:"category,omitempty"` // premade, cloned, generated, professional, ...
	Description string            `json:"description,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
	PreviewURL  string            `json:"preview_url,omitempty"`
}

const (
	voicesPageSize = 100 // the API's maximum
	maxVoicePages  = 100
)

// Voices returns every voice in the account, following next_page_token.
func (c *Client) Voices(ctx context.Context) ([]Voice, error) {
	var all []Voice
	seen := map[string]bool{}
	token := ""
	for range maxVoicePages {
		q := url.Values{"page_size": {fmt.Sprint(voicesPageSize)}, "include_total_count": {"false"}}
		if token != "" {
			q.Set("next_page_token", token)
		}
		var page struct {
			Voices        []Voice `json:"voices"`
			HasMore       bool    `json:"has_more"`
			NextPageToken string  `json:"next_page_token"`
		}
		if err := c.getJSON(ctx, "/v2/voices", q, &page); err != nil {
			return nil, err
		}
		all = append(all, page.Voices...)
		if !page.HasMore || page.NextPageToken == "" {
			return all, nil
		}
		if seen[page.NextPageToken] {
			return nil, fmt.Errorf("ElevenLabs sent the same page of voices twice; try again later")
		}
		seen[page.NextPageToken] = true
		token = page.NextPageToken
	}
	return nil, fmt.Errorf("ElevenLabs has more than %d voices; Scriptcast stopped listing them", maxVoicePages*voicesPageSize)
}

// Language is one language a model speaks.
type Language struct {
	ID   string `json:"language_id"` // such as "hi"
	Name string `json:"name"`
}

// Model is one ElevenLabs model (GET /v1/models).
type Model struct {
	ID          string
	Name        string
	Description string
	TTS         bool // can do text-to-speech
	// MaxChars is the model's per-request character limit, 0 if not given.
	MaxChars  int
	Languages []Language
}

// Models returns every model the account can see, text-to-speech or not.
func (c *Client) Models(ctx context.Context) ([]Model, error) {
	var raw []struct {
		ModelID     string     `json:"model_id"`
		Name        string     `json:"name"`
		Description string     `json:"description"`
		TTS         bool       `json:"can_do_text_to_speech"`
		Languages   []Language `json:"languages"`
		// The current limit field; the two below are deprecated but kept
		// as a fallback.
		MaxText       int `json:"maximum_text_length_per_request"`
		MaxSubscribed int `json:"max_characters_request_subscribed_user"`
	}
	if err := c.getJSON(ctx, "/v1/models", nil, &raw); err != nil {
		return nil, err
	}
	models := make([]Model, 0, len(raw))
	for _, r := range raw {
		m := Model{ID: r.ModelID, Name: r.Name, Description: r.Description, TTS: r.TTS, MaxChars: r.MaxText, Languages: r.Languages}
		if m.MaxChars <= 0 {
			m.MaxChars = max(r.MaxSubscribed, 0)
		}
		models = append(models, m)
	}
	return models, nil
}

// FindModel returns the model with the given ID.
func FindModel(models []Model, id string) (Model, bool) {
	for _, m := range models {
		if m.ID == id {
			return m, true
		}
	}
	return Model{}, false
}

// SupportsStitching reports whether a model takes previous_request_ids.
// eleven_v3 does not.
func SupportsStitching(modelID string) bool {
	return modelID != "eleven_v3" && !strings.HasPrefix(modelID, "eleven_v3_")
}

// SupportsLanguageCode reports whether language_code may be sent to a model.
// Multilingual v2 rejects it; other models use it or ignore it.
func SupportsLanguageCode(modelID string) bool {
	switch modelID {
	case "eleven_multilingual_v2", "eleven_multilingual_v1", "eleven_monolingual_v1":
		return false
	}
	return true
}

// Subscription is the account's plan and credits (GET /v1/user/subscription).
type Subscription struct {
	Tier           string `json:"tier"`
	CharacterCount int    `json:"character_count"` // credits used this period
	CharacterLimit int    `json:"character_limit"`
	NextResetUnix  int64  `json:"next_character_count_reset_unix"`
	Status         string `json:"status"`
	CanExtend      bool   `json:"can_extend_character_limit"` // usage-based billing beyond the limit
}

// CharactersLeft is the credits left this period, never below zero.
func (s Subscription) CharactersLeft() int { return max(s.CharacterLimit-s.CharacterCount, 0) }

// Subscription returns the account's credits. A key without the user_read
// permission gets an error for which IsMissingPermission is true.
func (c *Client) Subscription(ctx context.Context) (*Subscription, error) {
	var s Subscription
	if err := c.getJSON(ctx, "/v1/user/subscription", nil, &s); err != nil {
		return nil, err
	}
	return &s, nil
}
