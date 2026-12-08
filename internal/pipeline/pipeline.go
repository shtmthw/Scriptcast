// Package pipeline runs the four steps for each script of a batch: parse,
// voiceover (ElevenLabs), Drive, deliver. A failure stops that script,
// names the failed step and its cause, and the rest of the batch carries
// on. Everything is reported as events (see internal/events); nothing is
// printed directly.
package pipeline

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/shtmthw/scriptcast/internal/config"
	"github.com/shtmthw/scriptcast/internal/deliver"
	"github.com/shtmthw/scriptcast/internal/eleven"
	"github.com/shtmthw/scriptcast/internal/events"
	"github.com/shtmthw/scriptcast/internal/google"
	"github.com/shtmthw/scriptcast/internal/script"
)

// Options are the run command's flags.
type Options struct {
	Voice string // --voice: a name or ID; wins over the file's voice
	Model string // --model
	// WhatsApp and Email replace every script's header lists when their
	// flag was given (WhatsAppSet, EmailSet), even when empty.
	WhatsApp, Email       []string
	WhatsAppSet, EmailSet bool
	// DryRun parses, checks and estimates; nothing is voiced, uploaded or sent.
	DryRun bool
	// NoOpen reports click-to-chat links instead of opening them.
	NoOpen bool
	// Client is the client's name, normalised (google.NormalizeClientName).
	// Every script of the run goes in this client's Drive folder:
	// <parent>/<client>/<title>.
	Client string
}

// TTS is the ElevenLabs client (*eleven.Client).
type TTS interface {
	Voices(ctx context.Context) ([]eleven.Voice, error)
	Models(ctx context.Context) ([]eleven.Model, error)
	Subscription(ctx context.Context) (*eleven.Subscription, error)
	Speak(ctx context.Context, req eleven.SpeechRequest) (*eleven.Speech, error)
}

// Drive is the Google Drive client (*google.Drive).
type Drive interface {
	EnsureClientFolder(ctx context.Context, name, parent string) (*google.ClientFolder, error)
	Publish(ctx context.Context, req google.PublishRequest) (*google.PublishResult, error)
	Invite(ctx context.Context, fileID, email, message string) (string, error)
}

// Senders are the delivery channels the settings call for. A setup error
// (missing token, SMTP host, ...) fails only the scripts that need that
// channel, before any credits are spent.
type Senders struct {
	CloudAPI       deliver.TemplateSender
	CloudAPIErr    error
	Mailer         deliver.Mailer
	MailerErr      error
	Open           func(ctx context.Context, link string) error
	NativeWhatsApp bool
}

// Runner runs a batch. Set the fields, then call Run once.
type Runner struct {
	Config  config.Config
	Options Options
	// TTS may be nil only in a dry run (no ElevenLabs key): voices and
	// credits are then not checked.
	TTS TTS
	// ConnectDrive checks the Google connection (refreshing the token if
	// needed) and returns the client. It is called once, before the
	// first voiceover, so a lost connection costs no credits.
	ConnectDrive func(ctx context.Context) (Drive, error)
	Senders      Senders
	Events       *events.Emitter
	// WriteFile saves the local MP3; default writeFileAtomic.
	WriteFile func(path string, data []byte) error

	voices      []eleven.Voice
	voicesErr   error
	voicesDone  bool
	models      []eleven.Model
	modelsErr   error
	modelsDone  bool
	creditsLeft *int
	creditsDone bool
	drive       Drive
	driveErr    error
	driveDone   bool
	client      *google.ClientFolder
	clientErr   error
	clientDone  bool
	titles      []string // titles seen so far in this run, trimmed
	mp3Paths    []string // local MP3 paths claimed so far in this run, absolute
}

// Result is the data of a job's result event. It extends the contract's
// example (title, folder_url, mp3_path, characters, deliveries).
type Result struct {
	File  string `json:"file"`
	Title string `json:"title"`
	// Client is the client folder's actual name (an existing folder keeps
	// its own case), or in a dry run the normalised name typed.
	Client string `json:"client"`
	// ClientFolderID is the client folder; left out in a dry run.
	ClientFolderID string             `json:"client_folder_id,omitempty"`
	OK             bool               `json:"ok"`
	DryRun         bool               `json:"dry_run,omitempty"`
	Voice          string             `json:"voice,omitempty"`
	VoiceID        string             `json:"voice_id,omitempty"`
	Model          string             `json:"model"`
	Characters     int                `json:"characters"`
	Requests       int                `json:"requests"`
	CreditsLeft    *int               `json:"credits_left,omitempty"`
	CharacterCost  *int               `json:"character_cost,omitempty"`
	MP3Path        string             `json:"mp3_path,omitempty"`
	FolderID       string             `json:"folder_id,omitempty"`
	FolderURL      string             `json:"folder_url,omitempty"`
	FolderCreated  bool               `json:"folder_created,omitempty"`
	Sharing        []google.Grant     `json:"sharing,omitempty"`
	Deliveries     []deliver.Delivery `json:"deliveries"`
}

// stepError is a failed step: the error code for the GUI and the message.
type stepError struct {
	code string
	msg  string
}

func (e *stepError) Error() string { return e.msg }

func fail(code, msg string) *stepError { return &stepError{code: code, msg: msg} }

// job is one script in the batch.
type job struct {
	n       int
	file    string
	data    []byte
	s       *script.Script
	rcpt    deliver.Recipients
	voiceIn string // as requested: flag, header or setting
	model   eleven.Model
	res     Result
}

var steps = []string{events.StepParse, events.StepTTS, events.StepDrive, events.StepDeliver}

// Run runs every file in order and reports whether all succeeded.
func (r *Runner) Run(ctx context.Context, files []string) bool {
	ok := true
	for i, f := range files {
		if ctx.Err() != nil {
			ok = false
			break
		}
		if !r.runJob(ctx, i, f) {
			ok = false
		}
	}
	return ok
}

func (r *Runner) step(j *job, step, state, msg string, progress *float64) {
	r.Events.Emit(events.Event{Type: events.TypeStep, Job: events.Int(j.n), Step: step, State: state, Message: msg, Progress: progress})
}

func (r *Runner) warn(j *job, msg string) {
	r.Events.Emit(events.Event{Type: events.TypeWarning, Job: events.Int(j.n), Message: msg})
}

func (r *Runner) log(j *job, msg string) {
	r.Events.Emit(events.Event{Type: events.TypeLog, Job: events.Int(j.n), Message: msg})
}

func (r *Runner) errorEvent(j *job, step, code, msg string) {
	r.Events.Emit(events.Event{Type: events.TypeError, Job: events.Int(j.n), Step: step, Code: code, Message: msg})
}

// failStep reports a failed step and marks the later ones skipped.
func (r *Runner) failStep(ctx context.Context, j *job, step string, err error) bool {
	code, msg := "", err.Error()
	var se *stepError
	if errors.As(err, &se) {
		code = se.code
	}
	if ctx.Err() != nil {
		code, msg = "", "Cancelled"
	}
	r.step(j, step, events.StateFailed, "", nil)
	r.errorEvent(j, step, code, msg)
	after := false
	for _, s := range steps {
		if after {
			r.step(j, s, events.StateSkipped, "", nil)
		}
		if s == step {
			after = true
		}
	}
	return false
}

func (r *Runner) runJob(ctx context.Context, n int, file string) bool {
	j := &job{n: n, file: file, res: Result{File: file, Client: r.clientName(), Deliveries: []deliver.Delivery{}}}

	r.step(j, events.StepParse, events.StateRunning, filepath.Base(file), nil)
	if err := r.parse(ctx, j); err != nil {
		return r.failStep(ctx, j, events.StepParse, err)
	}
	r.step(j, events.StepParse, events.StateDone, Estimate(j.res.Characters, j.res.Requests, j.res.CreditsLeft), events.Float(1))

	if r.Options.DryRun {
		for _, s := range steps[1:] {
			r.step(j, s, events.StateSkipped, "dry run", nil)
		}
		j.res.OK, j.res.DryRun = true, true
		r.result(j)
		return true
	}

	r.step(j, events.StepTTS, events.StateRunning, "", events.Float(0))
	mp3, err := r.voice(ctx, j)
	if err != nil {
		return r.failStep(ctx, j, events.StepTTS, err)
	}
	r.step(j, events.StepTTS, events.StateDone, ttsDoneMessage(j), events.Float(1))

	r.step(j, events.StepDrive, events.StateRunning, "", events.Float(0))
	if err := r.upload(ctx, j, mp3); err != nil {
		return r.failStep(ctx, j, events.StepDrive, err)
	}
	r.step(j, events.StepDrive, events.StateDone, j.res.FolderURL, events.Float(1))

	ok := r.deliver(ctx, j)
	j.res.OK = ok
	r.result(j)
	return ok
}

func ttsDoneMessage(j *job) string {
	if j.res.MP3Path != "" {
		return "Saved " + j.res.MP3Path
	}
	return fmt.Sprintf("%d of %d requests", j.res.Requests, j.res.Requests)
}

// clientName is the client folder's name once found, else the name typed.
func (r *Runner) clientName() string {
	if r.client != nil {
		return r.client.Name
	}
	return r.Options.Client
}

func (r *Runner) result(j *job) {
	if r.Events.JSON() {
		r.Events.Emit(events.Event{Type: events.TypeResult, Job: events.Int(j.n), Data: j.res})
		return
	}
	r.Events.Result(j.res, func(w io.Writer) { PrintResult(w, j.res) })
}

// PrintResult writes a job's result for people.
func PrintResult(w io.Writer, res Result) {
	fmt.Fprintln(w, res.Title)
	if res.Client != "" {
		fmt.Fprintf(w, "  Drive:     %s / %s\n", res.Client, res.Title)
	}
	if res.DryRun {
		fmt.Fprintf(w, "  Dry run:   %s\n", Estimate(res.Characters, res.Requests, res.CreditsLeft))
		fmt.Fprintf(w, "  Voice:     %s\n  Model:     %s\n", res.Voice, res.Model)
		if res.MP3Path != "" {
			fmt.Fprintf(w, "  Local MP3: %s (not written)\n", res.MP3Path)
		}
		return
	}
	if res.FolderURL != "" {
		fmt.Fprintf(w, "  Folder:    %s\n", res.FolderURL)
	}
	if res.MP3Path != "" {
		fmt.Fprintf(w, "  MP3:       %s\n", res.MP3Path)
	}
	for _, g := range res.Sharing {
		who := g.EmailAddress
		if g.Type == "anyone" {
			who = "anyone with the link"
		}
		state := "can view"
		if g.Error != "" {
			state = "NOT shared: " + g.Error
		}
		fmt.Fprintf(w, "  Shared:    %s %s\n", who, state)
	}
	for _, d := range res.Deliveries {
		line := d.Status
		switch d.Status {
		case deliver.StatusOpened:
			line = "opened, press Send in WhatsApp"
		case deliver.StatusSent, deliver.StatusFailed, deliver.StatusSkipped:
			if d.Detail != "" {
				line += ": " + d.Detail
			}
		}
		fmt.Fprintf(w, "  %-10s %s %s\n", channelName(d.Channel)+":", d.To, line)
	}
}

// Step 1: parse, check recipients and setup, resolve voice and model,
// estimate. Nothing here spends credits.

func (r *Runner) parse(ctx context.Context, j *job) error {
	data, err := ReadScript(j.file)
	if err != nil {
		return err
	}
	s, err := script.Parse(j.file, data)
	if err != nil {
		return err
	}
	j.data, j.s = data, s
	j.res.Title, j.res.Characters = s.Title, s.Characters
	for _, w := range s.Warnings {
		r.warn(j, w)
	}
	if err := r.claimTitle(s.Title); err != nil {
		return err
	}
	if r.SaveLocal() {
		if err := r.claimLocalMP3(LocalMP3Path(j.file, s.Title)); err != nil {
			return err
		}
	}

	wa, em := s.WhatsApp, s.Email
	if r.Options.WhatsAppSet {
		wa = r.Options.WhatsApp
	}
	if r.Options.EmailSet {
		em = r.Options.Email
	}
	rcpt, err := deliver.ParseRecipients(wa, em, r.Config.DefaultCountryCode)
	if err != nil {
		var re *deliver.RecipientsError
		code := ""
		if errors.As(err, &re) {
			code = re.Code()
		}
		return fail(code, err.Error())
	}
	j.rcpt = rcpt
	if err := r.checkSenders(j); err != nil {
		return err
	}

	// Model and its per-request limit.
	modelID := firstNonEmpty(r.Options.Model, s.Model, r.Config.ElevenModel, eleven.DefaultModel)
	j.model = eleven.Model{ID: modelID}
	if r.TTS != nil {
		models, err := r.loadModels(ctx)
		switch {
		case err != nil:
			r.warn(j, "Could not read the ElevenLabs model list ("+err.Error()+"); splitting at 5,000 characters per request")
		default:
			m, ok := eleven.FindModel(models, modelID)
			if !ok || !m.TTS {
				return fail("", fmt.Sprintf("ElevenLabs has no text-to-speech model %q for this account; pick a model in the app or fix the model: line", modelID))
			}
			j.model = m
		}
	}
	j.res.Model = j.model.ID
	j.res.Requests = len(eleven.Split(s.Text, eleven.ChunkLimit(j.model.MaxChars)))
	if s.Language != "" && !eleven.SupportsLanguageCode(j.model.ID) {
		r.log(j, fmt.Sprintf("%s does not take a language code, so language %q is not sent (the model detects the language itself)", j.model.ID, s.Language))
	}

	// Voice.
	j.voiceIn = firstNonEmpty(r.Options.Voice, s.Voice, r.Config.ElevenVoice)
	if j.voiceIn == "" {
		return fail(events.CodeVoiceNotFound, `No voice is set: add a "voice:" line to the script header, pick a voice in the app, or pass --voice`)
	}
	j.res.Voice = j.voiceIn
	if r.TTS != nil {
		if eleven.IsVoiceID(j.voiceIn) {
			j.res.VoiceID = j.voiceIn
		} else {
			voices, err := r.loadVoices(ctx)
			if err != nil {
				return fail(eleven.ErrorCode(err), "Could not read the ElevenLabs voices: "+err.Error())
			}
			v, err := eleven.ResolveVoice(voices, j.voiceIn)
			if err != nil {
				return fail(eleven.ErrorCode(err), err.Error())
			}
			j.res.Voice, j.res.VoiceID = v.Name, v.ID
		}
	}

	// Credits.
	if r.TTS != nil {
		j.res.CreditsLeft = r.loadCredits(ctx, j)
		if left := j.res.CreditsLeft; left != nil && *left < j.res.Characters {
			r.warn(j, fmt.Sprintf("This script has %s characters but the ElevenLabs account has %s credits left; the voiceover may stop part way", thousands(j.res.Characters), thousands(*left)))
		}
	}
	if r.SaveLocal() {
		j.res.MP3Path = LocalMP3Path(j.file, s.Title)
	}

	// Google, before any credits are spent: the connection, then the
	// client folder (looked up once per run).
	if !r.Options.DryRun {
		d, err := r.connectDrive(ctx)
		if err != nil {
			code := google.ErrorCode(err)
			if errors.Is(err, google.ErrNoClient) {
				code = events.CodeGoogleNotConnected
			}
			return fail(code, err.Error())
		}
		cf, err := r.clientFolder(ctx, d)
		if err != nil {
			code := google.ErrorCode(err)
			var ce *google.ClientNameError
			switch {
			case errors.As(err, &ce):
				code = events.CodeClientInvalid
			case code == "":
				code = events.CodeDriveError
			}
			return fail(code, err.Error())
		}
		j.res.Client, j.res.ClientFolderID = cf.Name, cf.ID
	}
	return ctx.Err()
}

// claimTitle refuses a title already used by an earlier script of this
// run (ignoring case): both would use the folder <client>/<title>, and the
// later one would replace the earlier one's files.
func (r *Runner) claimTitle(title string) error {
	title = strings.TrimSpace(title)
	for _, t := range r.titles {
		if strings.EqualFold(t, title) {
			return fail("", fmt.Sprintf("Another script in this run is also titled %q: both would use the folder %s/%s and the later one would replace the earlier one's files. Change one title: line, or run them separately.", title, r.clientName(), title))
		}
	}
	r.titles = append(r.titles, title)
	return nil
}

// claimLocalMP3 refuses a local MP3 file already claimed by an earlier
// script of this run. Different titles can still share one: SafeFileName
// turns "/", "\" and ":" into "-" and cuts at 200 bytes, so "Ep 5/1" and
// "Ep 5:1" are both "Ep 5-1.mp3". Paths are compared ignoring case, because
// a Mac's default disk does: there "Ep-5.mp3" and "ep-5.mp3" are one file.
// (APFS also ignores Unicode normalisation; the standard library has no NFC,
// so names that differ only that way are not caught.)
func (r *Runner) claimLocalMP3(path string) error {
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	for _, p := range r.mp3Paths {
		if strings.EqualFold(p, path) {
			return fail("", fmt.Sprintf("Another script in this run saves its voiceover to the same local file, %q, so the later one would replace the earlier one's MP3. Change one title: line, or run them separately.", filepath.Base(path)))
		}
	}
	r.mp3Paths = append(r.mp3Paths, path)
	return nil
}

// clientFolder finds or creates the run's client folder, once per run. A
// failure is kept, so every script fails at parse with it; a cancelled
// lookup is tried again by the next script.
func (r *Runner) clientFolder(ctx context.Context, d Drive) (*google.ClientFolder, error) {
	if !r.clientDone {
		r.client, r.clientErr = d.EnsureClientFolder(ctx, r.Options.Client, r.Config.DriveParentFolder)
		r.clientDone = ctx.Err() == nil
	}
	return r.client, r.clientErr
}

// SaveLocal reports whether the MP3 is saved next to the script.
func (r *Runner) SaveLocal() bool { return r.Config.SaveLocalCopy }

func (r *Runner) checkSenders(j *job) error {
	if len(j.rcpt.WhatsApp) > 0 && r.Config.WhatsAppMode == config.WhatsAppCloudAPI && r.Senders.CloudAPIErr != nil {
		return fail(deliver.ErrorCode(r.Senders.CloudAPIErr), r.Senders.CloudAPIErr.Error())
	}
	if len(j.rcpt.Email) > 0 && r.Config.EmailMode == config.EmailSMTP && r.Senders.MailerErr != nil {
		return fail(deliver.ErrorCode(r.Senders.MailerErr), r.Senders.MailerErr.Error())
	}
	if len(j.rcpt.Email) > 0 && r.Config.EmailMode == config.EmailDriveInvite && r.Config.ShareMode == config.SharePrivate {
		r.warn(j, "Sharing is set to private, so no Drive invite will be sent to the email recipients")
	}
	return nil
}

func (r *Runner) loadModels(ctx context.Context) ([]eleven.Model, error) {
	if !r.modelsDone {
		r.models, r.modelsErr = r.TTS.Models(ctx)
		r.modelsDone = r.modelsErr == nil || ctx.Err() == nil
	}
	return r.models, r.modelsErr
}

func (r *Runner) loadVoices(ctx context.Context) ([]eleven.Voice, error) {
	if !r.voicesDone {
		r.voices, r.voicesErr = r.TTS.Voices(ctx)
		r.voicesDone = r.voicesErr == nil
	}
	return r.voices, r.voicesErr
}

// loadCredits returns the credits left, or nil when the key may not read
// them (the plan: skip quietly) or the call failed.
func (r *Runner) loadCredits(ctx context.Context, j *job) *int {
	if !r.creditsDone {
		sub, err := r.TTS.Subscription(ctx)
		switch {
		case err == nil:
			n := sub.CharactersLeft()
			r.creditsLeft = &n
		case eleven.IsMissingPermission(err):
		default:
			r.log(j, "Could not read the ElevenLabs credits: "+err.Error())
		}
		r.creditsDone = true
	}
	return r.creditsLeft
}

func (r *Runner) connectDrive(ctx context.Context) (Drive, error) {
	if !r.driveDone {
		if r.ConnectDrive == nil {
			r.driveErr = google.ErrNotConnected
		} else {
			r.drive, r.driveErr = r.ConnectDrive(ctx)
		}
		// A cancelled check is tried again by the next script.
		r.driveDone = ctx.Err() == nil
	}
	return r.drive, r.driveErr
}

// Step 2: voiceover.

func (r *Runner) voice(ctx context.Context, j *job) ([]byte, error) {
	if r.TTS == nil {
		return nil, fail(events.CodeElevenAuth, "No ElevenLabs API key is set")
	}
	sp, err := r.TTS.Speak(ctx, eleven.SpeechRequest{
		VoiceID:      j.res.VoiceID,
		ModelID:      j.model.ID,
		Text:         j.s.Text,
		LanguageCode: j.s.Language,
		OutputFormat: r.Config.ElevenOutputFormat,
		MaxChars:     j.model.MaxChars,
		Progress: func(n, total int) {
			r.step(j, events.StepTTS, events.StateRunning, fmt.Sprintf("Request %d of %d", n, total), events.Float(float64(n-1)/float64(total)))
		},
	})
	if err != nil {
		return nil, fail(eleven.ErrorCode(err), err.Error())
	}
	for _, w := range sp.Warnings {
		r.warn(j, w)
	}
	j.res.Requests = sp.Requests
	if sp.CostReported {
		cost := sp.CharacterCost
		j.res.CharacterCost = &cost
		if cost != sp.Characters {
			r.log(j, fmt.Sprintf("ElevenLabs charged %s credits for %s characters", thousands(cost), thousands(sp.Characters)))
		}
	}
	audio := sp.Audio.Data
	if j.res.MP3Path != "" {
		write := r.WriteFile
		if write == nil {
			write = writeFileAtomic
		}
		if same, _ := samePath(j.res.MP3Path, j.file); same {
			r.warn(j, "Not saving the MP3 over the script itself: "+j.res.MP3Path)
			j.res.MP3Path = ""
		} else if err := write(j.res.MP3Path, audio); err != nil {
			// The voiceover is paid for; keep going and upload it anyway.
			r.warn(j, "Could not save the local MP3 ("+err.Error()+"); it is still uploaded to Drive")
			j.res.MP3Path = ""
		}
	}
	return audio, nil
}

// Step 3: Drive.

func (r *Runner) upload(ctx context.Context, j *job, mp3 []byte) error {
	d, err := r.connectDrive(ctx)
	if err != nil {
		return fail(google.ErrorCode(err), err.Error())
	}
	total := int64(len(mp3) + len(j.data))
	var before int64
	progress := func(name string) func(sent, size int64) {
		return func(sent, size int64) {
			r.step(j, events.StepDrive, events.StateRunning, "Uploading "+name, events.Float(float64(before+sent)/float64(max(total, 1))))
		}
	}
	mp3Name, txtName := j.s.Title+".mp3", j.s.Title+".txt"
	req := google.PublishRequest{
		Title:        j.s.Title,
		Client:       r.Options.Client,
		ClientFolder: r.client,
		Parent:       r.Config.DriveParentFolder,
		ShareMode:    r.Config.ShareMode,
		Emails:       deliver.DriveStepEmails(r.Config.EmailMode, j.rcpt.Email),
		HasWhatsApp:  len(j.rcpt.WhatsApp) > 0,
		Files: []google.Upload{
			{Name: mp3Name, MimeType: "audio/mpeg", Content: bytes.NewReader(mp3), Size: int64(len(mp3)), Progress: progress(mp3Name)},
			{Name: txtName, MimeType: "text/plain", Content: bytes.NewReader(j.data), Size: int64(len(j.data)), Progress: func(sent, size int64) {
				before = int64(len(mp3))
				progress(txtName)(sent, size)
			}},
		},
	}
	res, err := d.Publish(ctx, req)
	if res == nil {
		code := google.ErrorCode(err)
		if code == "" {
			code = events.CodeDriveError
		}
		return fail(code, err.Error())
	}
	j.res.FolderID, j.res.FolderURL, j.res.FolderCreated, j.res.Sharing = res.FolderID, res.FolderURL, res.FolderCreated, res.Sharing
	if res.ClientFolderID != "" {
		j.res.Client, j.res.ClientFolderID = res.ClientName, res.ClientFolderID
	}
	for _, w := range res.Warnings {
		r.warn(j, w)
	}
	if err != nil {
		// Only sharing failed: the files are in Drive. Recipients may not
		// be able to open the link; the deliveries still go out.
		r.warn(j, err.Error())
	}
	return nil
}

// Step 4: deliver.

func (r *Runner) deliver(ctx context.Context, j *job) bool {
	if j.rcpt.Empty() {
		r.step(j, events.StepDeliver, events.StateSkipped, "no recipients", nil)
		return true
	}
	r.step(j, events.StepDeliver, events.StateRunning, "", events.Float(0))
	d := &deliver.Deliverer{
		Settings:        deliver.SettingsFrom(r.Config),
		CloudAPI:        r.Senders.CloudAPI,
		Open:            r.Senders.Open,
		NativeWhatsApp:  r.Senders.NativeWhatsApp,
		NoOpen:          r.Options.NoOpen,
		Mailer:          r.Senders.Mailer,
		InviteErrorCode: google.ErrorCode,
		Log:             func(s string) { r.log(j, s) },
	}
	if r.drive != nil {
		d.Inviter = r.drive
	}
	j.res.Deliveries = d.Deliver(ctx, deliver.Job{
		Title: j.s.Title, FolderID: j.res.FolderID, FolderURL: j.res.FolderURL,
		WhatsApp: j.rcpt.WhatsApp, Email: j.rcpt.Email,
	})
	var failed []deliver.Delivery
	for _, dl := range j.res.Deliveries {
		switch {
		case dl.Status == deliver.StatusFailed:
			failed = append(failed, dl)
		case dl.Channel == deliver.ChannelEmail && r.Config.EmailMode == config.EmailDriveInvite:
			// The invite shared the folder: report it with the sharing.
			j.res.Sharing = append(j.res.Sharing, google.Grant{Permission: google.Permission{Type: "user", Role: "reader", EmailAddress: dl.To}})
		}
	}
	if len(failed) == 0 {
		r.step(j, events.StepDeliver, events.StateDone, deliverySummary(j.res.Deliveries), events.Float(1))
		return true
	}
	r.step(j, events.StepDeliver, events.StateFailed, deliverySummary(j.res.Deliveries), nil)
	for _, dl := range failed {
		msg := dl.Detail
		if ctx.Err() != nil {
			msg = "Cancelled"
		}
		r.errorEvent(j, events.StepDeliver, dl.Code, fmt.Sprintf("%s to %s: %s", channelName(dl.Channel), dl.To, msg))
	}
	return false
}

func channelName(c string) string {
	if c == deliver.ChannelWhatsApp {
		return "WhatsApp"
	}
	return "Email"
}

func deliverySummary(ds []deliver.Delivery) string {
	count := map[string]int{}
	for _, d := range ds {
		count[d.Status]++
	}
	var parts []string
	for _, s := range []string{deliver.StatusSent, deliver.StatusOpened, deliver.StatusSkipped, deliver.StatusFailed} {
		if count[s] > 0 {
			label := s
			if s == deliver.StatusOpened {
				label = "opened, press Send"
			}
			parts = append(parts, fmt.Sprintf("%d %s", count[s], label))
		}
	}
	return strings.Join(parts, " · ")
}

// Helpers shared with the parse command.

// ReadScript reads a script file, refusing one over script.MaxBytes.
func ReadScript(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fail("", "Cannot open "+filepath.Base(path)+": "+plainPathError(err))
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil && fi.IsDir() {
		return nil, fail("", filepath.Base(path)+" is a folder, not a script file")
	}
	data, err := io.ReadAll(io.LimitReader(f, script.MaxBytes+1))
	if err != nil {
		return nil, fail("", "Cannot read "+filepath.Base(path)+": "+plainPathError(err))
	}
	return data, nil
}

func plainPathError(err error) string {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}

// Estimate is the line shown before spending credits, for example
// "4,213 characters · 1 request · 82,000 credits left".
func Estimate(characters, requests int, creditsLeft *int) string {
	s := thousands(characters) + " characters · " + thousands(requests) + " request"
	if requests != 1 {
		s += "s"
	}
	if creditsLeft != nil {
		s += " · " + thousands(*creditsLeft) + " credits left"
	}
	return s
}

func thousands(n int) string {
	s := fmt.Sprint(n)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	if neg {
		return "-" + b.String()
	}
	return b.String()
}

// SafeFileName turns a title into a local file name: "/" and NUL (and
// other control characters, and ":" which Finder shows as "/") become
// spaces or dashes, it is trimmed, and it is kept under 200 bytes. Drive
// names keep the raw title.
func SafeFileName(title string) string {
	var b strings.Builder
	for _, r := range title {
		switch {
		case r == '/' || r == '\\' || r == ':':
			b.WriteRune('-')
		case r == 0 || unicode.IsControl(r):
			b.WriteRune(' ')
		default:
			b.WriteRune(r)
		}
	}
	name := strings.Join(strings.Fields(b.String()), " ")
	name = strings.TrimLeft(name, ".")
	name = strings.TrimSpace(name)
	for len(name) > 200 {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	if name == "" {
		name = "voiceover"
	}
	return name
}

// LocalMP3Path is where the local copy goes: next to the script.
func LocalMP3Path(scriptPath, title string) string {
	return filepath.Join(filepath.Dir(scriptPath), SafeFileName(title)+".mp3")
}

func samePath(a, b string) (bool, error) {
	ai, err := os.Stat(a)
	if err != nil {
		return false, err
	}
	bi, err := os.Stat(b)
	if err != nil {
		return false, err
	}
	return os.SameFile(ai, bi), nil
}

// writeFileAtomic writes data to a temporary file next to path and renames
// it into place, so a cancelled run never leaves half an MP3.
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Chmod(0o644); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s = strings.TrimSpace(s); s != "" {
			return s
		}
	}
	return ""
}
