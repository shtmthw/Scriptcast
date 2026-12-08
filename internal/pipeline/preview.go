package pipeline

import (
	"errors"

	"github.com/shtmthw/scriptcast/internal/config"
	"github.com/shtmthw/scriptcast/internal/deliver"
	"github.com/shtmthw/scriptcast/internal/eleven"
	"github.com/shtmthw/scriptcast/internal/script"
)

// Preview is the data of a `parse --json` result: what the GUI shows in a
// script's row and prefills, without any network call.
type Preview struct {
	File      string `json:"file"`
	Title     string `json:"title"`
	HasHeader bool   `json:"has_header"`
	// Voice, Model and Language are the header values ("" when unset).
	Voice    string `json:"voice"`
	Model    string `json:"model"`
	Language string `json:"language"`
	// EffectiveModel is the model a run would use: the header's, else the
	// eleven_model setting. EffectiveVoice likewise, "" when none is set.
	EffectiveModel string `json:"effective_model"`
	EffectiveVoice string `json:"effective_voice"`
	// WhatsApp and Email are the header lists as written, to prefill the
	// editable fields. Problems with them are in Warnings.
	WhatsApp   []string `json:"whatsapp"`
	Email      []string `json:"email"`
	Characters int      `json:"characters"`
	// Requests is the number of text-to-speech requests (5,000 characters
	// at most each, which every model allows).
	Requests int `json:"requests"`
	// MP3Path is where the local copy will be saved ("" when that is off).
	MP3Path  string   `json:"mp3_path"`
	Warnings []string `json:"warnings"`
}

// PreviewFile parses one script for the GUI's preview.
func PreviewFile(path string, cfg config.Config) (*Preview, error) {
	data, err := ReadScript(path)
	if err != nil {
		return nil, err
	}
	s, err := script.Parse(path, data)
	if err != nil {
		return nil, err
	}
	p := &Preview{
		File: path, Title: s.Title, HasHeader: s.HasHeader,
		Voice: s.Voice, Model: s.Model, Language: s.Language,
		EffectiveModel: firstNonEmpty(s.Model, cfg.ElevenModel, eleven.DefaultModel),
		EffectiveVoice: firstNonEmpty(s.Voice, cfg.ElevenVoice),
		WhatsApp:       nonNil(s.WhatsApp), Email: nonNil(s.Email),
		Characters: s.Characters,
		Requests:   len(eleven.Split(s.Text, eleven.ChunkLimit(0))),
		Warnings:   nonNil(s.Warnings),
	}
	if cfg.SaveLocalCopy {
		p.MP3Path = LocalMP3Path(path, s.Title)
	}
	if _, err := deliver.ParseRecipients(s.WhatsApp, s.Email, cfg.DefaultCountryCode); err != nil {
		var re *deliver.RecipientsError
		if errors.As(err, &re) {
			for _, e := range re.Errs {
				p.Warnings = append(p.Warnings, e.Error())
			}
		}
	}
	if p.EffectiveVoice == "" {
		p.Warnings = append(p.Warnings, `No voice is set: add a "voice:" line to the header or pick a voice`)
	}
	return p, nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
