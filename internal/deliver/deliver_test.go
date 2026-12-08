package deliver

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shtmthw/scriptcast/internal/config"
	"github.com/shtmthw/scriptcast/internal/deliver/smtptest"
	"github.com/shtmthw/scriptcast/internal/deliver/watest"
	"github.com/shtmthw/scriptcast/internal/events"
	"github.com/shtmthw/scriptcast/internal/google"
	"github.com/shtmthw/scriptcast/internal/google/googletest"
)

const folderURL = "https://drive.google.com/drive/folders/folder123"

func testJob(t *testing.T) Job {
	t.Helper()
	r, err := ParseRecipients([]string{"01712345678", "+447700900123"}, []string{"editor@example.com", "owner@example.com"}, "880")
	if err != nil {
		t.Fatal(err)
	}
	return Job{Title: "Agentic AI Ep 3", FolderID: "folder123", FolderURL: folderURL, WhatsApp: r.WhatsApp, Email: r.Email}
}

func defaultSettings() Settings { return SettingsFrom(config.Defaults()) }

type opener struct {
	mu    sync.Mutex
	links []string
	err   error
}

func (o *opener) open(_ context.Context, link string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.links = append(o.links, link)
	return o.err
}

type inviter struct {
	calls [][3]string
	err   map[string]error
}

func (i *inviter) Invite(_ context.Context, fileID, email, message string) (string, error) {
	i.calls = append(i.calls, [3]string{fileID, email, message})
	if err := i.err[email]; err != nil {
		return "", err
	}
	return "perm-" + email, nil
}

func statuses(ds []Delivery) []string {
	var out []string
	for _, d := range ds {
		out = append(out, d.Channel+" "+d.To+" "+d.Status)
	}
	return out
}

// Defaults: click-to-chat for WhatsApp and a Drive invite for email.
func TestDeliverDefaults(t *testing.T) {
	op, inv := &opener{}, &inviter{}
	var logs []string
	d := &Deliverer{Settings: defaultSettings(), Open: op.open, Inviter: inv, Log: func(s string) { logs = append(logs, s) }}
	job := testJob(t)
	got := d.Deliver(context.Background(), job)
	want := []string{
		"whatsapp +8801712345678 opened",
		"whatsapp +447700900123 opened",
		"email editor@example.com sent",
		"email owner@example.com sent",
	}
	if !slices.Equal(statuses(got), want) {
		t.Fatalf("deliveries %q", statuses(got))
	}
	message := `The voiceover for "Agentic AI Ep 3" is ready: ` + folderURL
	for i, link := range op.links {
		u, err := url.Parse(link)
		if err != nil || u.Host != "wa.me" || u.Path != "/"+job.WhatsApp[i].Digits() || u.Query().Get("text") != message {
			t.Errorf("link %q", link)
		}
	}
	if len(inv.calls) != 2 || inv.calls[0] != [3]string{"folder123", "editor@example.com", message} {
		t.Errorf("invites %q", inv.calls)
	}
	if got[0].Detail == "" || got[2].Detail != "Drive share invite" || len(logs) != 4 {
		t.Errorf("details %+v, logs %q", got, logs)
	}
}

func TestDeliverNativeWhatsAppOnMac(t *testing.T) {
	op := &opener{}
	d := &Deliverer{Settings: defaultSettings(), Open: op.open, NativeWhatsApp: true}
	job := testJob(t)
	job.Email = nil
	d.Deliver(context.Background(), job)
	if len(op.links) != 2 || !strings.HasPrefix(op.links[0], "whatsapp://send?phone=8801712345678&text=") {
		t.Errorf("links %q", op.links)
	}
}

func TestDeliverNoOpen(t *testing.T) {
	op := &opener{}
	d := &Deliverer{Settings: defaultSettings(), Open: op.open, NoOpen: true, NativeWhatsApp: true}
	job := testJob(t)
	job.Email = nil
	got := d.Deliver(context.Background(), job)
	if len(op.links) != 0 || got[0].Status != StatusSkipped || !strings.Contains(got[0].Detail, "https://wa.me/8801712345678?text=") {
		t.Errorf("opened %q, deliveries %+v", op.links, got)
	}
}

func TestDeliverClickToChatOpenFailureGivesTheLink(t *testing.T) {
	op := &opener{err: errors.New("xdg-open is not installed")}
	d := &Deliverer{Settings: defaultSettings(), Open: op.open}
	job := testJob(t)
	job.Email = nil
	got := d.Deliver(context.Background(), job)
	if got[0].Status != StatusFailed || !strings.Contains(got[0].Detail, "xdg-open is not installed") || !strings.Contains(got[0].Detail, "https://wa.me/8801712345678?text=") {
		t.Errorf("delivery %+v", got[0])
	}
}

func TestDeliverCloudAPIAndSMTP(t *testing.T) {
	wa := waFake(t)
	mailSrv := smtpFake(t, smtptest.Options{User: smtpUser, Password: smtpPassword, STARTTLS: true})
	cloud, _, _ := cloudClient(t, wa, defaultCloudSettings())
	s := defaultSettings()
	s.WhatsAppMode, s.EmailMode = config.WhatsAppCloudAPI, config.EmailSMTP
	d := &Deliverer{Settings: s, CloudAPI: cloud, Mailer: smtpClient(t, mailSrv, false, ""), Open: func(context.Context, string) error {
		t.Error("click-to-chat opened in cloud_api mode")
		return nil
	}}
	got := d.Deliver(context.Background(), testJob(t))
	want := []string{"whatsapp +8801712345678 sent", "whatsapp +447700900123 sent", "email editor@example.com sent", "email owner@example.com sent"}
	if !slices.Equal(statuses(got), want) {
		t.Fatalf("deliveries %q", statuses(got))
	}
	msgs := wa.Messages()
	if len(msgs) != 2 || got[0].Detail != msgs[0].ID || !slices.Equal(msgs[1].Params, []string{"Agentic AI Ep 3", folderURL}) {
		t.Errorf("whatsapp %+v / %+v", msgs, got[0])
	}
	mails := mailSrv.Messages()
	if len(mails) != 2 {
		t.Fatalf("mails %d", len(mails))
	}
	_, subject, body := readMail(t, mails[0].Data)
	if subject != "Voiceover ready: Agentic AI Ep 3" || !strings.Contains(body, folderURL) {
		t.Errorf("mail %q %q", subject, body)
	}
}

func TestDeliverFailuresCarryCodesAndDoNotStopOthers(t *testing.T) {
	wa := waFake(t)
	wa.Templates = map[string]watest.Template{} // template not approved yet
	cloud, _, _ := cloudClient(t, wa, defaultCloudSettings())
	mailSrv := smtpFake(t, smtptest.Options{User: smtpUser, Password: "something-else", STARTTLS: true})
	s := defaultSettings()
	s.WhatsAppMode, s.EmailMode = config.WhatsAppCloudAPI, config.EmailSMTP
	d := &Deliverer{Settings: s, CloudAPI: cloud, Mailer: smtpClient(t, mailSrv, false, "")}
	got := d.Deliver(context.Background(), testJob(t))
	for i, wantCode := range []string{events.CodeWhatsAppTemplate, events.CodeWhatsAppTemplate, events.CodeSMTPAuth, events.CodeSMTPAuth} {
		if got[i].Status != StatusFailed || got[i].Code != wantCode || got[i].Detail == "" {
			t.Errorf("delivery %d: %+v, want code %s", i, got[i], wantCode)
		}
	}
	if wa.Requests() != 2 {
		t.Errorf("%d WhatsApp requests: a failure for one number must not stop the next", wa.Requests())
	}
}

func TestDeliverInviteFailureUsesItsCode(t *testing.T) {
	inv := &inviter{err: map[string]error{"editor@example.com": &google.Error{Code: events.CodeGoogleReauth, Message: google.ReauthMessage}}}
	d := &Deliverer{Settings: defaultSettings(), Inviter: inv, InviteErrorCode: google.ErrorCode}
	job := testJob(t)
	job.WhatsApp = nil
	got := d.Deliver(context.Background(), job)
	if got[0].Status != StatusFailed || got[0].Code != events.CodeGoogleReauth || got[0].Detail != google.ReauthMessage || got[1].Status != StatusSent {
		t.Errorf("deliveries %+v", got)
	}
}

// Decided with the owner: private sharing sends no invites, because an
// invite would share the folder.
func TestDeliverPrivateSharingSendsNoInvites(t *testing.T) {
	inv := &inviter{}
	s := defaultSettings()
	s.ShareMode = config.SharePrivate
	d := &Deliverer{Settings: s, Inviter: inv}
	job := testJob(t)
	job.WhatsApp = nil
	got := d.Deliver(context.Background(), job)
	if len(inv.calls) != 0 {
		t.Errorf("invites sent: %q", inv.calls)
	}
	for _, dl := range got {
		if dl.Status != StatusFailed || !strings.Contains(dl.Detail, "Sharing is set to private, so no Drive invite was sent") {
			t.Errorf("delivery %+v", dl)
		}
	}
}

func TestDeliverMissingSenders(t *testing.T) {
	s := defaultSettings()
	s.WhatsAppMode, s.EmailMode = config.WhatsAppCloudAPI, config.EmailSMTP
	got := (&Deliverer{Settings: s}).Deliver(context.Background(), testJob(t))
	for i, want := range []string{events.CodeWhatsAppAuth, events.CodeWhatsAppAuth, events.CodeSMTPAuth, events.CodeSMTPAuth} {
		if got[i].Status != StatusFailed || got[i].Code != want {
			t.Errorf("delivery %d: %+v", i, got[i])
		}
	}
	got = (&Deliverer{Settings: defaultSettings()}).Deliver(context.Background(), testJob(t))
	for _, dl := range got {
		if dl.Status != StatusFailed {
			t.Errorf("delivery %+v", dl)
		}
	}
}

func TestDeliverCancel(t *testing.T) {
	wa := waFake(t)
	cloud, err := NewCloudAPI(wa.URL, waToken, defaultCloudSettings())
	if err != nil {
		t.Fatal(err)
	}
	wa.Fail(watest.Failure{Code: 130429, RetryAfter: "60"})
	s := defaultSettings()
	s.WhatsAppMode = config.WhatsAppCloudAPI
	inv := &inviter{}
	d := &Deliverer{Settings: s, CloudAPI: cloud, Inviter: inv}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	start := time.Now()
	got := d.Deliver(ctx, testJob(t))
	if time.Since(start) > 2*time.Second {
		t.Errorf("took %s", time.Since(start))
	}
	for _, dl := range got {
		if dl.Status != StatusFailed || !strings.Contains(dl.Detail, "Cancelled") {
			t.Errorf("delivery %+v", dl)
		}
	}
	if len(inv.calls) != 0 || len(wa.Messages()) != 0 {
		t.Error("sent after cancel")
	}
}

// The real Drive client against the fake Google, as the pipeline will use it.
func TestDeliverDriveInviteThroughGoogle(t *testing.T) {
	const clientID, clientSecret = "000000000000-deliver.apps.googleusercontent.com", "fake-deliver-secret-0001"
	srv := googletest.New(clientID, clientSecret)
	t.Cleanup(func() {
		srv.Close()
		if v := srv.Violations(); len(v) > 0 {
			t.Errorf("the fake saw broken rules:\n%s", strings.Join(v, "\n"))
		}
	})
	e := google.Endpoints{}
	for k, v := range srv.Env() {
		switch k {
		case google.DriveURLEnv:
			e.Drive = v
		case google.UploadURLEnv:
			e.Upload = v
		}
	}
	access, _ := srv.IssueToken(googletest.ScopeDriveFile)
	drive := google.NewDrive(e, google.StaticToken(access))
	folder, _, err := drive.EnsureFolder(context.Background(), "Agentic AI Ep 3", "")
	if err != nil {
		t.Fatal(err)
	}
	job := testJob(t)
	job.WhatsApp, job.FolderID, job.FolderURL = nil, folder.ID, google.FolderURL(folder.ID)
	d := &Deliverer{Settings: defaultSettings(), Inviter: drive, InviteErrorCode: google.ErrorCode}
	got := d.Deliver(context.Background(), job)
	if !slices.Equal(statuses(got), []string{"email editor@example.com sent", "email owner@example.com sent"}) {
		t.Fatalf("deliveries %+v", got)
	}
	inv := srv.Invites()
	if len(inv) != 2 || !strings.Contains(inv[0].Message, job.FolderURL) {
		t.Errorf("invites %+v", inv)
	}
}

func TestDriveStepEmails(t *testing.T) {
	emails := []string{"a@example.com"}
	if DriveStepEmails(config.EmailDriveInvite, emails) != nil {
		t.Error("drive_invite: the invite shares, so the Drive step must not")
	}
	if !slices.Equal(DriveStepEmails(config.EmailSMTP, emails), emails) {
		t.Error("smtp: the Drive step shares with each address")
	}
}
