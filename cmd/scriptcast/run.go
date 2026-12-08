package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/shtmthw/scriptcast/internal/config"
	"github.com/shtmthw/scriptcast/internal/deliver"
	"github.com/shtmthw/scriptcast/internal/eleven"
	"github.com/shtmthw/scriptcast/internal/events"
	"github.com/shtmthw/scriptcast/internal/google"
	"github.com/shtmthw/scriptcast/internal/pipeline"
	"github.com/shtmthw/scriptcast/internal/script"
	"github.com/shtmthw/scriptcast/internal/secrets"
)

const (
	runUsage   = "scriptcast run --client NAME [--voice V] [--model M] [--whatsapp N,...] [--email A,...] [--dry-run] [--no-open] [--json] FILE..."
	parseUsage = "scriptcast parse FILE... [--json]"
)

// listFlag is a comma-separated list flag; repeating it adds to the list.
// set records that it was given, so an empty value can clear the header's.
type listFlag struct {
	items []string
	set   bool
}

func (l *listFlag) String() string { return strings.Join(l.items, ",") }

func (l *listFlag) Set(v string) error {
	l.set = true
	for _, it := range script.SplitList(v) {
		if !slices.Contains(l.items, it) {
			l.items = append(l.items, it)
		}
	}
	return nil
}

func cmdRun(ctx context.Context, a *app, args []string) int {
	fs := newFlagSet("run")
	jsonOut := jsonFlag(fs)
	voice := fs.String("voice", "", "voice name or ID; wins over the script's voice")
	model := fs.String("model", "", "model ID; wins over the script's model")
	var wa, em listFlag
	fs.Var(&wa, "whatsapp", "WhatsApp numbers, comma-separated; replaces the scripts' lists")
	fs.Var(&em, "email", "email addresses, comma-separated; replaces the scripts' lists")
	dry := fs.Bool("dry-run", false, "parse, check and estimate only; spend nothing, upload and send nothing")
	noOpen := fs.Bool("no-open", false, "do not open WhatsApp click-to-chat links; report them instead")
	clientFlag := fs.String("client", "", "the client's name (required): files go in the Drive folder <client>/<title>")
	files, err := parseArgs(fs, args)
	ev := events.New(a.stdout, a.stderr, *jsonOut || (err != nil && hasJSONFlag(args)))
	if err != nil {
		if strings.Contains(err.Error(), "-client") { // --client with no value
			return codedError(ev, events.CodeClientInvalid, noClientMessage, exitUsage)
		}
		return flagError(a, ev, runUsage, err)
	}
	if len(files) == 0 {
		return usageError(ev, "run needs at least one script file\nUsage: "+runUsage)
	}
	// The client is checked before anything else, so a bad name costs no
	// network call and no credits, in a dry run too.
	clientGiven := false
	fs.Visit(func(f *flag.Flag) { clientGiven = clientGiven || f.Name == "client" })
	if !clientGiven {
		return codedError(ev, events.CodeClientInvalid, noClientMessage, exitUsage)
	}
	client, err := google.NormalizeClientName(*clientFlag)
	if err != nil {
		return codedError(ev, events.CodeClientInvalid, err.Error(), exitUsage)
	}
	cfg, _, err := loadConfig(a, ev)
	if err != nil {
		return usageError(ev, err.Error())
	}
	store, err := a.openSecrets(ctx)
	if err != nil {
		return failure(ev, "cannot open the secrets store: "+err.Error())
	}
	if store.Warning != "" {
		ev.Warn(store.Warning + ". " + store.Detail)
	}

	r := &pipeline.Runner{
		Config: cfg,
		Options: pipeline.Options{
			Voice: *voice, Model: *model,
			WhatsApp: wa.items, WhatsAppSet: wa.set,
			Email: em.items, EmailSet: em.set,
			DryRun: *dry, NoOpen: *noOpen,
			Client: client,
		},
		Events: ev,
	}

	// ElevenLabs.
	key, err := store.Get(ctx, secrets.ElevenLabsAPIKey)
	switch {
	case errors.Is(err, secrets.ErrNotFound) && *dry:
		ev.Warn("No ElevenLabs API key is set, so voices and credits are not checked")
	case errors.Is(err, secrets.ErrNotFound):
		return codedError(ev, events.CodeElevenAuth, "No ElevenLabs API key is set. Add it in Settings, Accounts, or pipe it into \"scriptcast secret set elevenlabs_api_key\"", exitUsage)
	case err != nil:
		return failure(ev, "cannot read elevenlabs_api_key: "+err.Error())
	default:
		ev.AddSecret(key)
		client, err := eleven.New(eleven.BaseURLFromEnv(), key)
		if err != nil {
			if errors.Is(err, eleven.ErrBadAPIKey) {
				return codedError(ev, events.CodeElevenAuth, err.Error(), exitUsage)
			}
			return usageError(ev, eleven.BaseURLEnv+": "+err.Error())
		}
		client.Log = ev.Log
		r.TTS = client
	}

	if !*dry {
		connect, code := googleConnector(ctx, ev, store, cfg)
		if connect == nil {
			return code
		}
		r.ConnectDrive = func(ctx context.Context) (pipeline.Drive, error) {
			d, err := connect(ctx)
			if err != nil {
				return nil, err
			}
			return d, nil
		}
		if code := buildSenders(ctx, a, ev, store, cfg, &r.Senders); code != exitOK {
			return code
		}
	}

	ok := r.Run(ctx, files)
	ev.Done(ok)
	if ok {
		return exitOK
	}
	return exitFailed
}

// noClientMessage is the client_invalid message when --client is missing.
const noClientMessage = `No client is set: pass --client NAME, for example --client "Acme Media". Each script goes in the Drive folder <client>/<title>`

// googleConnector checks, without network, that Drive can be used, and
// returns the function that refreshes the token and builds the client (the
// pipeline calls it once, before the first voiceover).
func googleConnector(ctx context.Context, ev *events.Emitter, store *secrets.Store, cfg config.Config) (func(context.Context) (*google.Drive, error), int) {
	endpoints, err := google.EndpointsFromEnv()
	if err != nil {
		return nil, usageError(ev, err.Error())
	}
	client, _, err := google.ResolveClient(ctx, cfg.GoogleClientID, store.Get)
	if err != nil {
		var ge *google.Error
		if errors.As(err, &ge) {
			return nil, codedError(ev, events.CodeGoogleNotConnected, err.Error(), exitUsage)
		}
		return nil, failure(ev, err.Error())
	}
	ev.AddSecret(client.Secret)
	switch _, err := store.Get(ctx, secrets.GoogleToken); {
	case errors.Is(err, secrets.ErrNotFound):
		return nil, codedError(ev, events.CodeGoogleNotConnected, google.ErrNotConnected.Message, exitUsage)
	case err != nil:
		return nil, failure(ev, "cannot read google_token: "+err.Error())
	}
	return func(ctx context.Context) (*google.Drive, error) {
		o := google.NewOAuth(client, endpoints)
		o.Secret = ev.AddSecret
		ts := google.NewTokenSource(o, store)
		ts.Log = ev.Log
		tok, err := ts.Token(ctx)
		if err != nil {
			return nil, err
		}
		if cfg.DriveFullAccess && !tok.HasScope(google.ScopeDrive) {
			ev.Warn("Full Drive access is on, but Google Drive was connected with access to Scriptcast's own files only; reconnect in Settings to use it")
		}
		d := google.NewDrive(endpoints, ts)
		d.Log, d.Warn = ev.Log, ev.Warn
		return d, nil
	}, exitOK
}

// buildSenders sets up the delivery channels the settings call for. A
// missing token or SMTP setting is kept as an error, so only the scripts
// that need that channel fail.
func buildSenders(ctx context.Context, a *app, ev *events.Emitter, store *secrets.Store, cfg config.Config, s *pipeline.Senders) int {
	s.Open = a.openURL
	s.NativeWhatsApp = a.hasNativeWhatsApp()
	if cfg.WhatsAppMode == config.WhatsAppCloudAPI {
		token, err := store.Get(ctx, secrets.WhatsAppToken)
		if err != nil && !errors.Is(err, secrets.ErrNotFound) {
			return failure(ev, "cannot read whatsapp_token: "+err.Error())
		}
		ev.AddSecret(token)
		c, err := deliver.NewCloudAPI(deliver.WhatsAppBaseURLFromEnv(), token, deliver.CloudAPISettings{
			PhoneNumberID: cfg.WAPhoneNumberID, Template: cfg.WATemplate, Language: cfg.WATemplateLang, APIVersion: cfg.WAAPIVersion,
		})
		var se *deliver.SetupError
		switch {
		case err == nil:
			c.Log = ev.Log
			s.CloudAPI = c
		case errors.As(err, &se):
			s.CloudAPIErr = err
		default:
			return usageError(ev, err.Error())
		}
	}
	if cfg.EmailMode == config.EmailSMTP {
		var password string
		if cfg.SMTPUser != "" {
			p, err := store.Get(ctx, secrets.SMTPPassword)
			if err != nil && !errors.Is(err, secrets.ErrNotFound) {
				return failure(ev, "cannot read smtp_password: "+err.Error())
			}
			password = p
			ev.AddSecret(password)
		}
		m, err := deliver.NewSMTP(deliver.SMTPSettingsFor(cfg.SMTPHost, cfg.SMTPPort, cfg.SMTPUser, cfg.SMTPFrom), password)
		if err != nil {
			s.MailerErr = err
		} else {
			s.Mailer = m
		}
	}
	return exitOK
}

// parse

func cmdParse(_ context.Context, a *app, args []string) int {
	fs := newFlagSet("parse")
	jsonOut := jsonFlag(fs)
	files, err := parseArgs(fs, args)
	ev := events.New(a.stdout, a.stderr, *jsonOut || (err != nil && hasJSONFlag(args)))
	if err != nil {
		return flagError(a, ev, parseUsage, err)
	}
	if len(files) == 0 {
		return usageError(ev, "parse needs at least one script file\nUsage: "+parseUsage)
	}
	cfg, _, err := loadConfig(a, ev)
	if err != nil {
		return usageError(ev, err.Error())
	}
	ok := true
	for i, f := range files {
		p, err := pipeline.PreviewFile(f, cfg)
		if err != nil {
			ok = false
			ev.Emit(events.Event{Type: events.TypeError, Job: events.Int(i), Step: events.StepParse, Message: err.Error()})
			continue
		}
		if ev.JSON() {
			ev.Emit(events.Event{Type: events.TypeResult, Job: events.Int(i), Data: p})
			continue
		}
		ev.Result(p, func(w io.Writer) { printPreview(w, p) })
	}
	ev.Done(ok)
	if ok {
		return exitOK
	}
	return exitFailed
}

func printPreview(w io.Writer, p *pipeline.Preview) {
	fmt.Fprintf(w, "%s\n", p.Title)
	fmt.Fprintf(w, "  File:       %s\n", p.File)
	fmt.Fprintf(w, "  Estimate:   %s\n", pipeline.Estimate(p.Characters, p.Requests, nil))
	voice := p.EffectiveVoice
	if voice == "" {
		voice = "(none set)"
	}
	fmt.Fprintf(w, "  Voice:      %s\n  Model:      %s\n", voice, p.EffectiveModel)
	if p.Language != "" {
		fmt.Fprintf(w, "  Language:   %s\n", p.Language)
	}
	if len(p.WhatsApp) > 0 {
		fmt.Fprintf(w, "  WhatsApp:   %s\n", strings.Join(p.WhatsApp, ", "))
	}
	if len(p.Email) > 0 {
		fmt.Fprintf(w, "  Email:      %s\n", strings.Join(p.Email, ", "))
	}
	if p.MP3Path != "" {
		fmt.Fprintf(w, "  Local MP3:  %s\n", p.MP3Path)
	}
	for _, warn := range p.Warnings {
		fmt.Fprintf(w, "  Warning:    %s\n", warn)
	}
}
