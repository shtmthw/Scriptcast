// Package deliver is step 4 of the pipeline: it sends the Drive folder link
// to each recipient.
//
//   - WhatsApp, click_to_chat (default): opens WhatsApp on a chat with the
//     message typed; the user presses Send.
//   - WhatsApp, cloud_api: sends the approved template through Meta's
//     WhatsApp Cloud API, fully automatic.
//   - Email, drive_invite (default): a Drive share invite. Google sends the
//     email, so no mail setup is needed.
//   - Email, smtp: a plain-text email through the user's mail server.
//
// It also normalises phone numbers and checks addresses, which the parse
// step does before any credits are spent.
package deliver

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/shtmthw/scriptcast/internal/config"
	"github.com/shtmthw/scriptcast/internal/events"
)

// Channels and statuses of a Delivery.
const (
	ChannelWhatsApp = "whatsapp"
	ChannelEmail    = "email"

	StatusSent   = "sent"
	StatusOpened = "opened" // click-to-chat: WhatsApp is open, waiting for Send
	StatusFailed = "failed"
	// StatusSkipped is a click-to-chat link not opened (run --no-open);
	// the detail carries the link.
	StatusSkipped = "skipped"
)

// Delivery is the outcome for one recipient: an item of the result
// event's "deliveries" list.
type Delivery struct {
	Channel string `json:"channel"`
	To      string `json:"to"`
	Status  string `json:"status"`
	Detail  string `json:"detail,omitempty"`
	// Code is the GUI error code of a failure. It is not part of the
	// result; the pipeline reports it in an error event.
	Code string `json:"-"`
}

// Job is one script's delivery.
type Job struct {
	Title     string
	FolderID  string
	FolderURL string
	WhatsApp  []Phone
	Email     []string
}

// TemplateSender sends the WhatsApp template (CloudAPI).
type TemplateSender interface {
	SendTemplate(ctx context.Context, p Phone, title, link string) (*Sent, error)
}

// Inviter gives an email address viewer access to a Drive item and has
// Google email the message along with the link (google.Drive.Invite).
type Inviter interface {
	Invite(ctx context.Context, fileID, email, message string) (string, error)
}

// Mailer sends emails (SMTP).
type Mailer interface {
	SendAll(ctx context.Context, mails []Mail) []error
}

// Settings are the delivery settings from the config file.
type Settings struct {
	WhatsAppMode    string // click_to_chat or cloud_api
	EmailMode       string // drive_invite or smtp
	ShareMode       string // auto, anyone_with_link or private
	MessageTemplate string // {title} and {link}
}

// SettingsFrom picks the delivery settings out of cfg.
func SettingsFrom(cfg config.Config) Settings {
	return Settings{WhatsAppMode: cfg.WhatsAppMode, EmailMode: cfg.EmailMode, ShareMode: cfg.ShareMode, MessageTemplate: cfg.MessageTemplate}
}

// DriveStepEmails returns the addresses the Drive step should share the
// folder with (viewer, no notification). With drive_invite, the delivery
// step's invite adds them instead, so Google sends one email each.
func DriveStepEmails(emailMode string, emails []string) []string {
	if emailMode == config.EmailSMTP {
		return emails
	}
	return nil
}

// Deliverer sends one job's link to every recipient. Only the parts the
// modes and recipients need must be set.
type Deliverer struct {
	Settings

	// CloudAPI sends WhatsApp templates in cloud_api mode.
	CloudAPI TemplateSender
	// Open opens a click-to-chat link (the desktop's URL opener).
	Open func(ctx context.Context, link string) error
	// NativeWhatsApp means the macOS WhatsApp app is installed, so links
	// use whatsapp://send instead of wa.me.
	NativeWhatsApp bool
	// NoOpen reports click-to-chat links as skipped instead of opening
	// them (headless runs).
	NoOpen bool

	// Inviter sends Drive share invites in drive_invite mode, and
	// InviteErrorCode maps its errors to GUI codes (google.ErrorCode).
	Inviter         Inviter
	InviteErrorCode func(error) string

	// Mailer sends emails in smtp mode.
	Mailer Mailer

	// Log receives one line per recipient.
	Log func(string)
}

// Errors for a mode whose sender was not set up.
var (
	errNoCloudAPI = &SetupError{Code: events.CodeWhatsAppAuth, Message: "The WhatsApp Cloud API is not set up; fill in Settings, WhatsApp"}
	errNoSMTP     = &SetupError{Code: events.CodeSMTPAuth, Message: "SMTP is not set up; fill in Settings, Email"}
)

// Deliver sends the folder link to every recipient in job, WhatsApp first,
// and reports each one. A failure for one recipient does not stop the
// others; cancelling marks the rest failed.
func (d *Deliverer) Deliver(ctx context.Context, job Job) []Delivery {
	var out []Delivery
	text := Render(d.MessageTemplate, job.Title, job.FolderURL)
	for _, p := range job.WhatsApp {
		out = append(out, d.whatsApp(ctx, job, p, text))
	}
	out = append(out, d.email(ctx, job, text)...)
	return out
}

func (d *Deliverer) logf(format string, args ...any) {
	if d.Log != nil {
		d.Log(fmt.Sprintf(format, args...))
	}
}

func failed(channel, to string, err error) Delivery {
	return Delivery{Channel: channel, To: to, Status: StatusFailed, Detail: err.Error(), Code: ErrorCode(err)}
}

// ErrorCode returns the GUI code of an error from this package ("" when
// none applies).
func ErrorCode(err error) string {
	var c interface{ Code() string }
	if errors.As(err, &c) {
		return c.Code()
	}
	var s *SetupError
	if errors.As(err, &s) {
		return s.Code
	}
	return ""
}

func cancelled(channel, to string) Delivery {
	return Delivery{Channel: channel, To: to, Status: StatusFailed, Detail: "Cancelled before sending"}
}

func (d *Deliverer) whatsApp(ctx context.Context, job Job, p Phone, text string) Delivery {
	if ctx.Err() != nil {
		return cancelled(ChannelWhatsApp, p.E164)
	}
	if d.WhatsAppMode == config.WhatsAppCloudAPI {
		if d.CloudAPI == nil {
			return failed(ChannelWhatsApp, p.E164, errNoCloudAPI)
		}
		sent, err := d.CloudAPI.SendTemplate(ctx, p, job.Title, job.FolderURL)
		if err != nil {
			if ctx.Err() != nil {
				return cancelled(ChannelWhatsApp, p.E164)
			}
			return failed(ChannelWhatsApp, p.E164, err)
		}
		if sent.Status != "" && sent.Status != "accepted" {
			d.logf("WhatsApp accepted the message to %s with status %q", p.E164, sent.Status)
		} else {
			d.logf("WhatsApp accepted the message to %s", p.E164)
		}
		return Delivery{Channel: ChannelWhatsApp, To: p.E164, Status: StatusSent, Detail: sent.MessageID}
	}

	if d.NoOpen {
		return Delivery{Channel: ChannelWhatsApp, To: p.E164, Status: StatusSkipped, Detail: "Not opened (--no-open); open this link to send it: " + ChatLink(p, text, false)}
	}
	link := ChatLink(p, text, d.NativeWhatsApp)
	if d.Open == nil {
		return Delivery{Channel: ChannelWhatsApp, To: p.E164, Status: StatusFailed, Detail: "Cannot open WhatsApp here; open this link yourself: " + link}
	}
	if err := d.Open(ctx, link); err != nil {
		if ctx.Err() != nil {
			return cancelled(ChannelWhatsApp, p.E164)
		}
		return Delivery{Channel: ChannelWhatsApp, To: p.E164, Status: StatusFailed, Detail: "Could not open WhatsApp (" + err.Error() + "); open this link yourself: " + link}
	}
	d.logf("Opened WhatsApp for %s: press Send", p.E164)
	return Delivery{Channel: ChannelWhatsApp, To: p.E164, Status: StatusOpened, Detail: "WhatsApp is open with the message typed; press Send"}
}

func (d *Deliverer) email(ctx context.Context, job Job, text string) []Delivery {
	if len(job.Email) == 0 {
		return nil
	}
	if d.EmailMode == config.EmailSMTP {
		return d.smtp(ctx, job, text)
	}
	out := make([]Delivery, 0, len(job.Email))
	for _, to := range job.Email {
		out = append(out, d.invite(ctx, job, to, text))
	}
	return out
}

func (d *Deliverer) invite(ctx context.Context, job Job, to, text string) Delivery {
	switch {
	case ctx.Err() != nil:
		return cancelled(ChannelEmail, to)
	case d.ShareMode == config.SharePrivate:
		return Delivery{Channel: ChannelEmail, To: to, Status: StatusFailed, Detail: "Sharing is set to private, so no Drive invite was sent. Change the sharing mode in Settings, General, or send email through SMTP"}
	case d.Inviter == nil || job.FolderID == "":
		return Delivery{Channel: ChannelEmail, To: to, Status: StatusFailed, Detail: "No Drive folder to share, so no invite was sent"}
	}
	if _, err := d.Inviter.Invite(ctx, job.FolderID, to, text); err != nil {
		if ctx.Err() != nil {
			return cancelled(ChannelEmail, to)
		}
		dl := Delivery{Channel: ChannelEmail, To: to, Status: StatusFailed, Detail: err.Error()}
		if d.InviteErrorCode != nil {
			dl.Code = d.InviteErrorCode(err)
		}
		return dl
	}
	d.logf("Google is emailing a Drive share invite to %s", to)
	return Delivery{Channel: ChannelEmail, To: to, Status: StatusSent, Detail: "Drive share invite"}
}

func (d *Deliverer) smtp(ctx context.Context, job Job, text string) []Delivery {
	out := make([]Delivery, len(job.Email))
	if d.Mailer == nil {
		for i, to := range job.Email {
			out[i] = failed(ChannelEmail, to, errNoSMTP)
		}
		return out
	}
	mails := make([]Mail, len(job.Email))
	for i, to := range job.Email {
		mails[i] = Mail{To: to, Subject: Subject(job.Title), Body: text + "\n"}
	}
	errs := d.Mailer.SendAll(ctx, mails)
	for i, to := range job.Email {
		var err error
		if i < len(errs) {
			err = errs[i]
		}
		switch {
		case err == nil:
			d.logf("Emailed %s", to)
			out[i] = Delivery{Channel: ChannelEmail, To: to, Status: StatusSent, Detail: "SMTP"}
		case errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded):
			out[i] = cancelled(ChannelEmail, to)
		default:
			out[i] = failed(ChannelEmail, to, err)
		}
	}
	return out
}

// Subject is the SMTP email's subject line.
func Subject(title string) string {
	return fmt.Sprintf("Voiceover ready: %s", strings.TrimSpace(title))
}
