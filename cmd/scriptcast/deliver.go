package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"

	"github.com/shtmthw/scriptcast/internal/config"
	"github.com/shtmthw/scriptcast/internal/deliver"
	"github.com/shtmthw/scriptcast/internal/events"
	"github.com/shtmthw/scriptcast/internal/secrets"
)

const testUsage = "scriptcast test whatsapp NUMBER [--json]\n  scriptcast test email ADDRESS [--json]"

// The test message stands in for a real script's title and folder link.
const (
	testTitle = "Scriptcast test"
	testLink  = "https://drive.google.com/drive/my-drive"
)

// cmdTest sends a test message through the configured WhatsApp or email
// mode (the Settings "Send test" buttons). With --json the result is one
// delivery, the same shape as an item of run's "deliveries".
func cmdTest(ctx context.Context, a *app, args []string) int {
	if len(args) > 0 {
		switch args[0] {
		case "whatsapp":
			return cmdTestWhatsApp(ctx, a, args[1:])
		case "email":
			return cmdTestEmail(ctx, a, args[1:])
		}
	}
	ev := events.New(a.stdout, a.stderr, hasJSONFlag(args))
	return usageError(ev, "test needs whatsapp or email\nUsage:\n  "+testUsage)
}

// testCommand parses --json and the one positional argument.
func testCommand(a *app, name, what string, args []string) (*events.Emitter, string, int) {
	usage := "scriptcast test " + name + " " + what + " [--json]"
	fs := newFlagSet("test " + name)
	jsonOut := jsonFlag(fs)
	pos, err := parseArgs(fs, args)
	ev := events.New(a.stdout, a.stderr, *jsonOut || (err != nil && hasJSONFlag(args)))
	if err != nil {
		return ev, "", flagError(a, ev, usage, err)
	}
	if len(pos) != 1 {
		return ev, "", usageError(ev, fmt.Sprintf("test %s needs one %s\nUsage: %s", name, what, usage))
	}
	return ev, pos[0], exitOK
}

// codedError reports an error with its GUI code and returns exit.
func codedError(ev *events.Emitter, code, msg string, exit int) int {
	ev.Error(code, msg)
	ev.Done(false)
	return exit
}

// setupFailure reports a deliver setup error: exit 2 with its GUI code
// (missing settings or secrets), or 2 without one (a bad base URL).
func setupFailure(ev *events.Emitter, err error) int {
	var se *deliver.SetupError
	if errors.As(err, &se) {
		return codedError(ev, se.Code, se.Message, exitUsage)
	}
	return usageError(ev, err.Error())
}

func cmdTestWhatsApp(ctx context.Context, a *app, args []string) int {
	ev, number, code := testCommand(a, "whatsapp", "NUMBER", args)
	if number == "" {
		return code
	}
	cfg, _, err := loadConfig(a, ev)
	if err != nil {
		return usageError(ev, err.Error())
	}
	p, err := deliver.NormalizePhone(number, cfg.DefaultCountryCode)
	if err != nil {
		return codedError(ev, events.CodePhoneInvalid, err.Error(), exitUsage)
	}
	d := &deliver.Deliverer{Settings: deliver.SettingsFrom(cfg), Log: ev.Log}
	if cfg.WhatsAppMode == config.WhatsAppCloudAPI {
		store, err := a.openSecrets(ctx)
		if err != nil {
			return failure(ev, "cannot open the secrets store: "+err.Error())
		}
		token, err := store.Get(ctx, secrets.WhatsAppToken)
		if err != nil && !errors.Is(err, secrets.ErrNotFound) {
			return failure(ev, "cannot read whatsapp_token: "+err.Error())
		}
		ev.AddSecret(token)
		cloud, err := deliver.NewCloudAPI(deliver.WhatsAppBaseURLFromEnv(), token, deliver.CloudAPISettings{
			PhoneNumberID: cfg.WAPhoneNumberID, Template: cfg.WATemplate, Language: cfg.WATemplateLang, APIVersion: cfg.WAAPIVersion,
		})
		if err != nil {
			return setupFailure(ev, err)
		}
		cloud.Log = ev.Log
		d.CloudAPI = cloud
	} else {
		d.Open = a.openURL
		d.NativeWhatsApp = a.hasNativeWhatsApp()
	}
	got := d.Deliver(ctx, deliver.Job{Title: testTitle, FolderURL: testLink, WhatsApp: []deliver.Phone{p}})
	return reportDelivery(ctx, ev, got[0], func(w io.Writer, dl deliver.Delivery) {
		if dl.Status == deliver.StatusOpened {
			fmt.Fprintf(w, "Opened WhatsApp with a test message to %s: press Send.\n", dl.To)
			return
		}
		fmt.Fprintf(w, "WhatsApp accepted the %q template for %s (message ID %s).\n", cfg.WATemplate, dl.To, dl.Detail)
		fmt.Fprintln(w, "Acceptance is not delivery: check the phone. Meta reports delivery problems only through webhooks.")
	})
}

func cmdTestEmail(ctx context.Context, a *app, args []string) int {
	ev, address, code := testCommand(a, "email", "ADDRESS", args)
	if address == "" {
		return code
	}
	cfg, _, err := loadConfig(a, ev)
	if err != nil {
		return usageError(ev, err.Error())
	}
	to, err := deliver.ParseEmail(address)
	if err != nil {
		return usageError(ev, err.Error())
	}
	if cfg.EmailMode != config.EmailSMTP {
		return usageError(ev, "email_mode is drive_invite: Google sends these emails as Drive share invites, so there is no mail server to test. Set email_mode=smtp to send through your own mail server.")
	}
	var password string
	if cfg.SMTPUser != "" {
		store, err := a.openSecrets(ctx)
		if err != nil {
			return failure(ev, "cannot open the secrets store: "+err.Error())
		}
		password, err = store.Get(ctx, secrets.SMTPPassword)
		if err != nil && !errors.Is(err, secrets.ErrNotFound) {
			return failure(ev, "cannot read smtp_password: "+err.Error())
		}
		ev.AddSecret(password)
	}
	m, err := deliver.NewSMTP(deliver.SMTPSettingsFor(cfg.SMTPHost, cfg.SMTPPort, cfg.SMTPUser, cfg.SMTPFrom), password)
	if err != nil {
		return setupFailure(ev, err)
	}
	body := "This is a test email from Scriptcast.\n\nYour SMTP settings work: voiceover links will be sent from this address through " + m.Server() + ".\n"
	dl := deliver.Delivery{Channel: deliver.ChannelEmail, To: to, Status: deliver.StatusSent, Detail: "SMTP"}
	if err := m.SendAll(ctx, []deliver.Mail{{To: to, Subject: "Scriptcast test email", Body: body}})[0]; err != nil {
		dl.Status, dl.Detail, dl.Code = deliver.StatusFailed, err.Error(), deliver.ErrorCode(err)
	}
	return reportDelivery(ctx, ev, dl, func(w io.Writer, dl deliver.Delivery) {
		fmt.Fprintf(w, "Sent a test email to %s through %s.\n", dl.To, m.Server())
	})
}

// reportDelivery writes a test's outcome: a result and exit 0 when sent
// or opened, an error with its GUI code and exit 1 when it failed.
func reportDelivery(ctx context.Context, ev *events.Emitter, dl deliver.Delivery, human func(io.Writer, deliver.Delivery)) int {
	if dl.Status == deliver.StatusFailed {
		msg := dl.Detail
		if ctx.Err() != nil {
			msg = "Cancelled"
		}
		return codedError(ev, dl.Code, msg, exitFailed)
	}
	ev.Result(dl, func(w io.Writer) { human(w, dl) })
	ev.Done(true)
	return exitOK
}

// hasNativeWhatsApp reports whether the macOS WhatsApp app is installed,
// so click-to-chat can open it directly with a whatsapp:// link.
func (a *app) hasNativeWhatsApp() bool {
	if a.nativeWhatsApp != nil {
		return a.nativeWhatsApp()
	}
	return false
}

func macWhatsAppInstalled() bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	dirs := []string{"/Applications"}
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, "Applications"))
	}
	for _, d := range dirs {
		if fi, err := os.Stat(filepath.Join(d, "WhatsApp.app")); err == nil && fi.IsDir() {
			return true
		}
	}
	return false
}
