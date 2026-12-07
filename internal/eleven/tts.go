package eleven

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shtmthw/scriptcast/internal/mp3"
)

const (
	// MaxStitchIDs is the API's limit on previous_request_ids.
	MaxStitchIDs = 3
	// StitchMaxAge keeps request IDs safely under the API's two-hour limit.
	StitchMaxAge = 110 * time.Minute
)

// SpeechRequest is one script to voice.
type SpeechRequest struct {
	VoiceID string // a voice ID; see ResolveVoice for names
	ModelID string // default DefaultModel
	Text    string
	// LanguageCode is an ISO 639-1 code. It is sent only to models that
	// take it (see SupportsLanguageCode).
	LanguageCode string
	OutputFormat string // an mp3_* format, default DefaultOutputFormat
	// MaxChars is the model's per-request limit (Model.MaxChars), 0 if
	// unknown. Requests never exceed MaxChunkChars either way.
	MaxChars int
	// Progress, when set, is called before each request (1-based).
	Progress func(request, total int)
}

// Speech is a voiced script.
type Speech struct {
	// Audio is the joined MP3: every chunk's audio frames with no tags and no
	// Xing/Info header. Write Audio.Data to a .mp3 file.
	Audio      *mp3.Audio
	Requests   int
	Characters int // code points sent
	// CharacterCost is the sum of the character-cost response headers;
	// CostReported is false if any response lacked one.
	CharacterCost int
	CostReported  bool
	RequestIDs    []string // from the request-id response headers, in order
	Warnings      []string
}

type ttsBody struct {
	Text               string   `json:"text"`
	ModelID            string   `json:"model_id"`
	LanguageCode       string   `json:"language_code,omitempty"`
	PreviousRequestIDs []string `json:"previous_request_ids,omitempty"`
}

type stitchID struct {
	id string
	at time.Time
}

// recentIDs returns up to MaxStitchIDs of the newest IDs younger than
// StitchMaxAge, oldest first and newest last, as the API wants them.
func recentIDs(ids []stitchID, now time.Time) []string {
	var out []string
	for _, s := range ids {
		if now.Sub(s.at) < StitchMaxAge {
			out = append(out, s.id)
		}
	}
	return out[max(0, len(out)-MaxStitchIDs):]
}

const noRequestIDWarning = "ElevenLabs sent no request-id header, so the chunks were voiced without request stitching; listen for changes in tone where they join"

// Speak splits req.Text under the model's limit, voices the chunks in order
// and joins the MP3 answers. Each request passes the IDs of up to three
// earlier requests as previous_request_ids (newest last) so the voice stays
// continuous, except on eleven_v3, which does not support it. 429 and 5xx
// answers are retried; see Client.MaxRetries.
func (c *Client) Speak(ctx context.Context, req SpeechRequest) (*Speech, error) {
	if strings.TrimSpace(req.VoiceID) == "" {
		return nil, &VoiceError{}
	}
	model := req.ModelID
	if model == "" {
		model = DefaultModel
	}
	format := req.OutputFormat
	if format == "" {
		format = DefaultOutputFormat
	}
	if !strings.HasPrefix(format, "mp3_") {
		return nil, fmt.Errorf("output format %q is not MP3; Scriptcast joins MP3 chunks only", format)
	}
	chunks := Split(req.Text, ChunkLimit(req.MaxChars))
	if len(chunks) == 0 {
		return nil, errors.New("the script has no text to voice")
	}
	lang := ""
	if SupportsLanguageCode(model) {
		lang = req.LanguageCode
	}
	stitch := SupportsStitching(model)

	sp := &Speech{Requests: len(chunks), CostReported: true}
	r := request{
		method: http.MethodPost,
		path:   "/v1/text-to-speech/" + url.PathEscape(req.VoiceID),
		query:  url.Values{"output_format": {format}},
		accept: "audio/mpeg",
		op:     opTTS,
	}
	var (
		history []stitchID
		parts   [][]byte
	)
	for i, text := range chunks {
		fail := func(err error) (*Speech, error) {
			if len(chunks) > 1 {
				err = fmt.Errorf("request %d of %d: %w", i+1, len(chunks), err)
			}
			return nil, err
		}
		if req.Progress != nil {
			req.Progress(i+1, len(chunks))
		}
		body := ttsBody{Text: text, ModelID: model, LanguageCode: lang}
		if stitch {
			body.PreviousRequestIDs = recentIDs(history, c.now())
		}
		r.body = body

		var (
			audio []byte
			id    string
			cost  string
		)
		err := c.do(ctx, r, func(resp *http.Response) error {
			b, err := io.ReadAll(io.LimitReader(resp.Body, maxAudioBytes+1))
			if err != nil {
				return fmt.Errorf("the audio download from ElevenLabs broke off (%s)", c.redact(netReason(err)))
			}
			if len(b) > maxAudioBytes {
				return fmt.Errorf("ElevenLabs sent more than %d MB of audio for one request", maxAudioBytes>>20)
			}
			audio = b
			id = strings.TrimSpace(resp.Header.Get("request-id"))
			cost = strings.TrimSpace(resp.Header.Get("character-cost"))
			return nil
		})
		if err != nil {
			return fail(err)
		}
		// Check each answer now, before spending credits on the next chunk.
		if _, err := mp3.Parse(audio); err != nil {
			return fail(fmt.Errorf("ElevenLabs sent something that is not MP3 audio (%v)", err))
		}
		parts = append(parts, audio)
		sp.Characters += utf8.RuneCountInString(text)
		if n, err := strconv.Atoi(cost); err == nil && n >= 0 {
			sp.CharacterCost += n
		} else {
			sp.CostReported = false
		}
		if id == "" {
			if stitch && len(chunks) > 1 && !strings.Contains(strings.Join(sp.Warnings, "\n"), noRequestIDWarning) {
				sp.Warnings = append(sp.Warnings, noRequestIDWarning)
			}
			continue
		}
		sp.RequestIDs = append(sp.RequestIDs, id)
		history = append(history, stitchID{id: id, at: c.now()})
	}
	joined, err := mp3.Join(parts...)
	if err != nil {
		return nil, fmt.Errorf("cannot join the audio from ElevenLabs: %w", err)
	}
	sp.Audio = joined
	return sp, nil
}
