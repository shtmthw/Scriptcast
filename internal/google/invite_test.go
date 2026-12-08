package google

import (
	"context"
	"testing"

	"github.com/shtmthw/scriptcast/internal/events"
	"github.com/shtmthw/scriptcast/internal/google/googletest"
)

// The default email delivery: a viewer permission with a notification,
// which makes Google send the invite. It reaches addresses without a
// Google account, which plain sharing refuses.
func TestInviteSendsOneNotificationEach(t *testing.T) {
	d, srv, _ := newDrive(t, ScopeDriveFile)
	srv.NonGoogleEmails = []string{"nogoogle@example.org"}
	folder, _, err := d.EnsureFolder(context.Background(), "Ep 3", "")
	if err != nil {
		t.Fatal(err)
	}
	msg := `The voiceover for "Ep 3" is ready: ` + FolderURL(folder.ID)
	for _, to := range []string{"editor@example.com", "nogoogle@example.org"} {
		id, err := d.Invite(context.Background(), folder.ID, to, msg)
		if err != nil || id == "" {
			t.Fatalf("invite %s: %q %v", to, id, err)
		}
	}
	inv := srv.Invites()
	if len(inv) != 2 || inv[0].To != "editor@example.com" || inv[1].To != "nogoogle@example.org" {
		t.Fatalf("invites %+v", inv)
	}
	for _, i := range inv {
		if i.FileID != folder.ID || i.Message != msg {
			t.Errorf("invite %+v", i)
		}
	}
	it, _ := srv.Item(folder.ID)
	for _, p := range it.Permissions {
		if p.Type != "user" || p.Role != "reader" || p.SendNotificationEmail != "true" {
			t.Errorf("permission %+v", p)
		}
	}
	for _, r := range srv.Requests() {
		if r.Op == "permissions.create" && r.Query.Get("supportsAllDrives") != "true" {
			t.Errorf("request without supportsAllDrives: %v", r.Query)
		}
	}
}

// A lost answer may mean the email already went out; trying again would
// send a second one. Rate limits are safe to retry.
func TestInviteRetriesOnlyRateLimits(t *testing.T) {
	d, srv, _ := newDrive(t, ScopeDriveFile)
	folder, _, _ := d.EnsureFolder(context.Background(), "Ep 4", "")

	srv.Fail("permissions.create", googletest.Failure{Status: 429}, googletest.Failure{Status: 403, Reason: "rateLimitExceeded"})
	if _, err := d.Invite(context.Background(), folder.ID, "a@example.com", "m"); err != nil {
		t.Fatal(err)
	}
	if n := len(srv.Invites()); n != 1 {
		t.Errorf("%d invites after rate limits, want 1", n)
	}

	srv.Fail("permissions.create", googletest.Failure{Status: 503, After: true})
	_, err := d.Invite(context.Background(), folder.ID, "b@example.com", "m")
	if err == nil || ErrorCode(err) != events.CodeDriveError {
		t.Fatalf("err = %v", err)
	}
	if n := len(srv.Invites()); n != 2 {
		t.Errorf("%d invites, want 2: the 503 must not be retried", n)
	}
}

func TestInviteWithAnExpiredGrantGivesReauth(t *testing.T) {
	d, srv, _ := newDrive(t, ScopeDriveFile)
	folder, _, _ := d.EnsureFolder(context.Background(), "Ep 5", "")
	srv.Fail("permissions.create", googletest.Failure{Status: 401}, googletest.Failure{Status: 401})
	_, err := d.Invite(context.Background(), folder.ID, "a@example.com", "m")
	if ErrorCode(err) != events.CodeGoogleReauth {
		t.Errorf("err = %v (%s)", err, ErrorCode(err))
	}
}
