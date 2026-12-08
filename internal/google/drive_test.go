package google

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shtmthw/scriptcast/internal/events"
	"github.com/shtmthw/scriptcast/internal/google/googletest"
)

// newDrive returns a Drive connected to the fake with a stored token.
func newDrive(t *testing.T, scope string) (*Drive, *googletest.Server, *sleeps) {
	t.Helper()
	srv, e := newFake(t)
	o, _ := newTestOAuth(e)
	store, _ := memStore()
	connected(t, srv, store, scope, time.Now().Add(time.Hour))
	d := NewDrive(e, NewTokenSource(o, store))
	sl := &sleeps{}
	d.Sleep = sl.sleep
	return d, srv, sl
}

func TestQueryString(t *testing.T) {
	for in, want := range map[string]string{
		`plain`:            `'plain'`,
		`Rachel's take`:    `'Rachel\'s take'`,
		`back\slash`:       `'back\\slash'`,
		`it\'s`:            `'it\\\'s'`,
		`Ep 3 - "Tool" ''`: `'Ep 3 - "Tool" \'\''`,
	} {
		if got := QueryString(in); got != want {
			t.Errorf("QueryString(%q) = %s, want %s", in, got, want)
		}
		// The fake's parser reads it back exactly.
		cs, err := googletest.ParseQuery("name = " + QueryString(in))
		if err != nil || len(cs) != 1 || cs[0].Value != in {
			t.Errorf("fake reads %q back as %+v, %v", in, cs, err)
		}
	}
	// Unescaped, a quote breaks the query.
	if _, err := googletest.ParseQuery(`name = 'Rachel's take' and trashed = false`); err == nil {
		t.Error("the fake accepted an unescaped quote")
	}
}

func TestFolderFindOrCreate(t *testing.T) {
	titles := []string{
		"Agentic AI Ep 3 - Tool Calling",
		`Ep 4 - "Quotes" and 'apostrophes'`,
		`Rachel's \ backslash \' trap`,
		"এজেন্টিক এআই পর্ব ৩ - টুল কলিং",
	}
	d, srv, _ := newDrive(t, ScopeDriveFile)
	ctx := context.Background()
	for _, title := range titles {
		f1, created, err := d.EnsureFolder(ctx, title, "")
		if err != nil || !created || f1.Name != title {
			t.Fatalf("%q first: %+v created=%v err=%v", title, f1, created, err)
		}
		f2, created, err := d.EnsureFolder(ctx, title, "")
		if err != nil || created || f2.ID != f1.ID {
			t.Fatalf("%q second: %+v created=%v err=%v", title, f2, created, err)
		}
	}
	root := srv.Children(googletest.RootID)
	if len(root) != len(titles) {
		t.Fatalf("root has %d items, want %d", len(root), len(titles))
	}
	for _, it := range root {
		if !it.IsFolder() || !slices.Contains(titles, it.Name) {
			t.Errorf("unexpected item %+v", it)
		}
	}
	if n := srv.Count("files.create"); n != len(titles) {
		t.Errorf("files.create calls = %d", n)
	}
}

func TestFolderMadeByHandIsInvisibleWithDriveFile(t *testing.T) {
	d, srv, _ := newDrive(t, ScopeDriveFile)
	handMade := srv.AddItem(googletest.Item{Name: "Episode 9", MimeType: googletest.FolderMimeType})
	f, created, err := d.EnsureFolder(context.Background(), "Episode 9", "")
	if err != nil || !created || f.ID == handMade {
		t.Errorf("drive.file: %+v created=%v err=%v; the app must make its own folder", f, created, err)
	}

	d, srv, _ = newDrive(t, ScopeDrive)
	handMade = srv.AddItem(googletest.Item{Name: "Episode 9", MimeType: googletest.FolderMimeType})
	f, created, err = d.EnsureFolder(context.Background(), "Episode 9", "")
	if err != nil || created || f.ID != handMade {
		t.Errorf("full access: %+v created=%v err=%v; want the existing folder", f, created, err)
	}
}

func TestFolderUnderParent(t *testing.T) {
	d, srv, _ := newDrive(t, ScopeDriveFile)
	ctx := context.Background()
	parent, _, err := d.EnsureFolder(ctx, "Scriptcast", "")
	if err != nil {
		t.Fatal(err)
	}
	f, created, err := d.EnsureFolder(ctx, "Ep 1", parent.ID)
	if err != nil || !created || !slices.Equal(f.Parents, []string{parent.ID}) {
		t.Fatalf("%+v %v %v", f, created, err)
	}
	if again, created, _ := d.EnsureFolder(ctx, "Ep 1", parent.ID); created || again.ID != f.ID {
		t.Error("the folder under the parent was not found again")
	}
	if _, created, _ := d.EnsureFolder(ctx, "Ep 1", ""); !created {
		t.Error("a same-named folder at the root must be a different folder")
	}

	hidden := srv.AddItem(googletest.Item{Name: "Team", MimeType: googletest.FolderMimeType})
	_, _, err = d.EnsureFolder(ctx, "Ep 2", hidden)
	if ErrorCode(err) != events.CodeDriveError || !strings.Contains(err.Error(), "drive_parent_folder") {
		t.Errorf("hidden parent: %v", err)
	}
}

func TestEnsureFolderNeverDuplicatesAfterAFailedCreate(t *testing.T) {
	for name, f := range map[string]googletest.Failure{
		"answer lost after create": {Status: 503, After: true},
		"failed before create":     {Status: 500},
	} {
		t.Run(name, func(t *testing.T) {
			d, srv, sl := newDrive(t, ScopeDriveFile)
			srv.Fail("files.create", f)
			got, created, err := d.EnsureFolder(context.Background(), "Ep 5", "")
			if err != nil || !created {
				t.Fatalf("%+v %v %v", got, created, err)
			}
			if n := len(srv.Children(googletest.RootID)); n != 1 {
				t.Errorf("%d folders, want 1", n)
			}
			if len(sl.all()) != 1 {
				t.Errorf("sleeps = %v", sl.all())
			}
		})
	}
}

func TestDriveRetriesOnlyWhereSafe(t *testing.T) {
	d, srv, sl := newDrive(t, ScopeDriveFile)
	ctx := context.Background()
	// Reads retry 429 (honouring Retry-After) and 5xx.
	srv.Fail("files.list", googletest.Failure{Status: 429, RetryAfter: "3"}, googletest.Failure{Status: 502})
	if _, err := d.FindFolder(ctx, "x", ""); err != nil {
		t.Fatal(err)
	}
	if got := sl.all(); !slices.Equal(got, []time.Duration{3 * time.Second, 2 * time.Second}) {
		t.Errorf("sleeps = %v", got)
	}
	// 403 rate limits are retried too.
	srv.Fail("about.get", googletest.Failure{Status: 403, Reason: "userRateLimitExceeded"})
	if _, err := d.About(ctx); err != nil {
		t.Errorf("403 rate limit: %v", err)
	}
	// A 400 is not retried.
	srv.Fail("about.get", googletest.Failure{Status: 400})
	before := srv.Count("about.get")
	_, err := d.About(ctx)
	if err == nil || srv.Count("about.get") != before+1 || ErrorCode(err) != events.CodeDriveError {
		t.Errorf("400: %v after %d calls", err, srv.Count("about.get")-before)
	}
	// Folder create: a 429 is retried as is (Google did nothing).
	srv.Fail("files.create", googletest.Failure{Status: 429})
	if _, err := d.CreateFolder(ctx, "y", ""); err != nil || srv.Count("files.create") != 2 {
		t.Errorf("create after 429: %v, %d calls", err, srv.Count("files.create"))
	}
	// ...but not a 5xx on its own (EnsureFolder looks first).
	srv.Fail("files.create", googletest.Failure{Status: 503})
	if _, err := d.CreateFolder(ctx, "z", ""); err == nil || !isTransient(err) {
		t.Errorf("create after 503: %v", err)
	}
	// Retries give up.
	srv.Fail("files.list", googletest.Failure{Status: 500}, googletest.Failure{Status: 500}, googletest.Failure{Status: 500}, googletest.Failure{Status: 500}, googletest.Failure{Status: 500})
	_, err = d.FindFolder(ctx, "x", "")
	if err == nil || !strings.Contains(err.Error(), "after 5 attempts") {
		t.Errorf("gave up with %v", err)
	}
}

func TestDriveErrorTextHasNoToken(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, `{"error":{"code":400,"message":"bad token `+tok+` and ya29.other-token","errors":[{"reason":"badRequest"}]}}`)
	}))
	defer ts.Close()
	d := NewDrive(Endpoints{Drive: ts.URL, Upload: ts.URL}, StaticToken("my-access-token-abc"))
	_, err := d.About(context.Background())
	if err == nil || strings.Contains(err.Error(), "my-access-token-abc") || strings.Contains(err.Error(), "ya29.other") || !strings.Contains(err.Error(), "[redacted]") {
		t.Errorf("err = %v", err)
	}
}

func TestDriveInsufficientScopeGivesReauth(t *testing.T) {
	d, srv, _ := newDrive(t, ScopeDriveFile)
	srv.Fail("about.get", googletest.Failure{Status: 403, Reason: "insufficientPermissions"})
	_, err := d.About(context.Background())
	if ErrorCode(err) != events.CodeGoogleReauth || !strings.Contains(err.Error(), "reconnect") {
		t.Errorf("err = %v", err)
	}
}

func TestAbout(t *testing.T) {
	d, srv, _ := newDrive(t, ScopeDriveFile)
	srv.UserEmail, srv.UserName = "name@gmail.com", "Name Surname"
	u, err := d.About(context.Background())
	if err != nil || u.EmailAddress != "name@gmail.com" || u.DisplayName != "Name Surname" {
		t.Errorf("about = %+v, %v", u, err)
	}
	r := srv.Requests()[len(srv.Requests())-1]
	if r.Query.Get("fields") != "user(displayName,emailAddress)" || !r.HasToken {
		t.Errorf("request = %+v", r)
	}
}

func TestSharePlan(t *testing.T) {
	emails := []string{"a@example.com", "B@example.com", " b@example.com ", ""}
	users := []Permission{{Type: "user", Role: "reader", EmailAddress: "a@example.com"}, {Type: "user", Role: "reader", EmailAddress: "B@example.com"}}
	anyone := Permission{Type: "anyone", Role: "reader"}
	for _, c := range []struct {
		mode string
		wa   bool
		want []Permission
	}{
		{"auto", false, users},
		{"auto", true, append(slices.Clone(users), anyone)},
		{"", true, append(slices.Clone(users), anyone)},
		{"anyone_with_link", false, append(slices.Clone(users), anyone)},
		{"private", true, nil},
	} {
		got, err := SharePlan(c.mode, emails, c.wa)
		if err != nil || !slices.Equal(got, c.want) {
			t.Errorf("%s wa=%v = %+v, %v; want %+v", c.mode, c.wa, got, err, c.want)
		}
	}
	if _, err := SharePlan("public", nil, false); err == nil {
		t.Error("unknown mode accepted")
	}
}

func TestShareModesMakeTheRightPermissionCalls(t *testing.T) {
	emails := []string{"editor@example.com", "owner@example.com"}
	for _, c := range []struct {
		mode       string
		wa         bool
		wantUsers  int
		wantAnyone bool
	}{
		{"auto", false, 2, false},
		{"auto", true, 2, true},
		{"anyone_with_link", false, 2, true},
		{"private", true, 0, false},
	} {
		t.Run(c.mode+map[bool]string{true: "+whatsapp", false: ""}[c.wa], func(t *testing.T) {
			d, srv, _ := newDrive(t, ScopeDriveFile)
			folder, _, err := d.EnsureFolder(context.Background(), "Shared", "")
			if err != nil {
				t.Fatal(err)
			}
			perms, _ := SharePlan(c.mode, emails, c.wa)
			grants, err := d.Share(context.Background(), folder.ID, perms)
			if err != nil {
				t.Fatal(err)
			}
			it, _ := srv.Item(folder.ID)
			var users, anyone int
			for _, p := range it.Permissions {
				switch p.Type {
				case "user":
					users++
					if p.Role != "reader" || p.SendNotificationEmail != "false" || !slices.Contains(emails, p.EmailAddress) {
						t.Errorf("user permission %+v", p)
					}
				case "anyone":
					anyone++
					if p.Role != "reader" || p.SendNotificationEmail != "" || p.AllowFileDiscovery == nil || *p.AllowFileDiscovery {
						t.Errorf("anyone permission %+v", p)
					}
				}
			}
			if users != c.wantUsers || (anyone == 1) != c.wantAnyone || anyone > 1 {
				t.Errorf("users %d anyone %d; want %d %v", users, anyone, c.wantUsers, c.wantAnyone)
			}
			if srv.Count("permissions.create") != len(perms) || len(grants) != len(perms) {
				t.Errorf("%d calls, %d grants, %d planned", srv.Count("permissions.create"), len(grants), len(perms))
			}
			for _, g := range grants {
				if g.ID == "" || g.Error != "" {
					t.Errorf("grant %+v", g)
				}
			}
		})
	}
}

func TestShareReportsEachFailure(t *testing.T) {
	d, srv, _ := newDrive(t, ScopeDriveFile)
	srv.NonGoogleEmails = []string{"nogoogle@example.org"}
	folder, _, _ := d.EnsureFolder(context.Background(), "Shared", "")
	perms, _ := SharePlan("auto", []string{"a@example.com", "nogoogle@example.org"}, true)
	grants, err := d.Share(context.Background(), folder.ID, perms)
	if ErrorCode(err) != events.CodeDriveError || !strings.Contains(err.Error(), "nogoogle@example.org") || strings.Contains(err.Error(), "a@example.com") {
		t.Fatalf("err = %v", err)
	}
	if len(grants) != 3 || grants[0].Error != "" || grants[1].Error == "" || grants[2].Error != "" || !strings.Contains(grants[1].Error, "Notify people") {
		t.Errorf("grants = %+v", grants)
	}
}

func TestUploadRefusesSessionOnAnotherHost(t *testing.T) {
	d, srv, _ := newDrive(t, ScopeDriveFile)
	folder, _, _ := d.EnsureFolder(context.Background(), "F", "")
	// Same server, different host name: the session URI (127.0.0.1) is then
	// on another origin than the configured upload address (localhost).
	d.Endpoints.Upload = strings.Replace(srv.UploadURL(), "127.0.0.1", "localhost", 1)
	_, err := d.Upload(context.Background(), Upload{FolderID: folder.ID, Name: "a.txt", MimeType: "text/plain", Content: bytes.NewReader([]byte("hi")), Size: 2})
	if err == nil || !strings.Contains(err.Error(), "another host") {
		t.Fatalf("err = %v", err)
	}
	if srv.Count("upload.put") != 0 {
		t.Error("data was sent to the foreign session address")
	}
}
