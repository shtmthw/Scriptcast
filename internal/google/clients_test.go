package google

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shtmthw/scriptcast/internal/google/googletest"
)

// "Done when": table tests cover the name rules.
func TestNormalizeClientName(t *testing.T) {
	hundred := strings.Repeat("ক", 99) + "x" // 100 code points, 298 bytes
	for _, c := range []struct {
		name, in, want string
		bad            string // part of the error message; "" means valid
	}{
		{"plain", "Acme Media", "Acme Media", ""},
		{"spaces trimmed and collapsed", "   Acme    Media  ", "Acme Media", ""},
		{"tabs collapse like spaces", "\tAcme\t\tMedia\t", "Acme Media", ""},
		{"mixed spaces and tabs", "Acme \t Media", "Acme Media", ""},
		{"no-break and ideographic spaces", "Acme\u00a0\u3000Media", "Acme Media", ""},
		{"case is kept", "aCME mEDIA", "aCME mEDIA", ""},
		{"Bengali", " একমি  মিডিয়া ", "একমি মিডিয়া", ""},
		{"punctuation and slash allowed", "Acme / Media's \"Shorts\"", "Acme / Media's \"Shorts\"", ""},
		{"empty", "", "", "empty"},
		{"only spaces", "   ", "", "empty"},
		{"only tabs", "\t\t", "", "empty"},
		{"newline", "Acme\nMedia", "", "control character"},
		{"carriage return", "Acme Media\r", "", "control character"},
		{"NUL", "Acme\x00Media", "", "control character"},
		{"bell", "Acme\x07", "", "control character"},
		{"escape", "\x1b[31mAcme", "", "control character"},
		{"DEL", "Acme\x7f", "", "control character"},
		{"U+0085 next line", "Acme\u0085Media", "", "control character"},
		{"U+0085 at the edge", "Acme Media\u0085", "", "control character"},
		{"U+2028 line separator", "Acme\u2028Media", "", "control character"},
		{"U+2029 paragraph separator", "Acme\u2029Media", "", "control character"},
		{"C1 control", "Acme\u009bMedia", "", "control character"},
		{"invalid UTF-8", "Acme\xffMedia", "", "UTF-8"},
		{"100 characters", hundred, hundred, ""},
		{"100 characters after collapsing", "  " + strings.Repeat("a", 50) + "    " + strings.Repeat("b", 49) + "  ", strings.Repeat("a", 50) + " " + strings.Repeat("b", 49), ""},
		{"101 characters", hundred + "y", "", "101 characters"},
		{"101 ASCII characters", strings.Repeat("a", 101), "", "101 characters"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := NormalizeClientName(c.in)
			if c.bad == "" {
				if err != nil || got != c.want {
					t.Errorf("NormalizeClientName(%q) = %q, %v; want %q", c.in, got, err, c.want)
				}
				return
			}
			var ce *ClientNameError
			if err == nil || !errors.As(err, &ce) || !strings.Contains(err.Error(), c.bad) || got != "" {
				t.Errorf("NormalizeClientName(%q) = %q, %v; want an error about %q", c.in, got, err, c.bad)
			}
		})
	}
}

func TestSameClient(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"Acme Media", "Acme Media", true},
		{"Acme Media", "acme media", true},
		{"Acme Media", "  ACME   media ", true},
		{"Acme Media", "Acme\tMedia", true},
		{"Acme Media", "AcmeMedia", false},
		{"Acme Media", "Acme Medias", false},
		{"Straße", "STRASSE", false}, // simple case folding only, as strings.EqualFold
		{"Ωmega", "ωMEGA", true},
	} {
		if got := SameClient(c.a, c.b); got != c.want {
			t.Errorf("SameClient(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

// clientFolder seeds a client folder made by Scriptcast earlier.
func clientFolder(srv *googletest.Server, name, parent string, created time.Time) string {
	it := googletest.Item{Name: name, MimeType: googletest.FolderMimeType, AppCreated: true, Created: created,
		Properties: map[string]string{ClientPropertyKey: ClientPropertyValue}}
	if parent != "" {
		it.Parents = []string{parent}
	}
	return srv.AddItem(it)
}

type logged struct{ logs, warnings []string }

func capture(d *Drive) *logged {
	l := &logged{}
	d.Log = func(s string) { l.logs = append(l.logs, s) }
	d.Warn = func(s string) { l.warnings = append(l.warnings, s) }
	return l
}

func TestEnsureClientFolderExactMatch(t *testing.T) {
	d, srv, _ := newDrive(t, ScopeDriveFile)
	l := capture(d)
	id := clientFolder(srv, "Acme Media", "", time.Now().Add(-time.Hour))
	cf, err := d.EnsureClientFolder(context.Background(), "Acme Media", "")
	if err != nil || cf.ID != id || cf.Name != "Acme Media" || cf.Created {
		t.Fatalf("%+v %v", cf, err)
	}
	if srv.Count("files.create") != 0 || len(l.warnings) != 0 {
		t.Errorf("creates %d, warnings %q", srv.Count("files.create"), l.warnings)
	}
	// The listing asks only for tagged folders directly under the root.
	r := lastRequest(srv, "files.list")
	q := r.Query.Get("q")
	for _, want := range []string{"'root' in parents", "trashed = false", "mimeType = '" + FolderMimeType + "'", "properties has { key='scriptcast_kind' and value='client' }"} {
		if !strings.Contains(q, want) {
			t.Errorf("q %q lacks %q", q, want)
		}
	}
	if r.Query.Get("pageSize") != "100" || !strings.Contains(r.Query.Get("fields"), "nextPageToken") {
		t.Errorf("query %v", r.Query)
	}
}

func TestEnsureClientFolderCaseDiffers(t *testing.T) {
	d, srv, _ := newDrive(t, ScopeDriveFile)
	l := capture(d)
	id := clientFolder(srv, "Acme Media", "", time.Now().Add(-time.Hour))
	for _, typed := range []string{"acme media", "ACME MEDIA", "Acme  media"} {
		name, err := NormalizeClientName(typed)
		if err != nil {
			t.Fatal(err)
		}
		cf, err := d.EnsureClientFolder(context.Background(), name, "")
		if err != nil || cf.ID != id || cf.Name != "Acme Media" || cf.Created {
			t.Fatalf("%q: %+v %v", typed, cf, err)
		}
	}
	if srv.Count("files.create") != 0 {
		t.Errorf("%d folders created", srv.Count("files.create"))
	}
	if len(l.logs) != 3 || !strings.Contains(l.logs[0], `existing client folder "Acme Media"`) || !strings.Contains(l.logs[0], `"acme media"`) {
		t.Errorf("logs %q", l.logs)
	}
	if len(l.warnings) != 0 {
		t.Errorf("warnings %q", l.warnings)
	}
}

func TestEnsureClientFolderCreatesWithTheProperty(t *testing.T) {
	d, srv, _ := newDrive(t, ScopeDriveFile)
	l := capture(d)
	cf, err := d.EnsureClientFolder(context.Background(), "Acme Media", "")
	if err != nil || !cf.Created || cf.Name != "Acme Media" || cf.ID == "" {
		t.Fatalf("%+v %v", cf, err)
	}
	it, ok := srv.Item(cf.ID)
	if !ok || !it.IsFolder() || it.Name != "Acme Media" || !slices.Equal(it.Parents, []string{googletest.RootID}) ||
		it.Properties[ClientPropertyKey] != ClientPropertyValue || len(it.Properties) != 1 {
		t.Fatalf("item %+v", it)
	}
	if len(l.logs) != 1 || !strings.Contains(l.logs[0], `Created the client folder "Acme Media"`) {
		t.Errorf("logs %q", l.logs)
	}
	// The listing returns the property, and a second call finds the folder.
	again, err := d.EnsureClientFolder(context.Background(), "acme media", "")
	if err != nil || again.ID != cf.ID || again.Created || srv.Count("files.create") != 1 {
		t.Errorf("second call %+v %v, %d creates", again, err, srv.Count("files.create"))
	}
	fs, err := d.ListClientFolders(context.Background(), "")
	if err != nil || len(fs) != 1 || fs[0].Properties[ClientPropertyKey] != ClientPropertyValue {
		t.Errorf("listing %+v %v", fs, err)
	}
}

func TestEnsureClientFolderIgnoresUntaggedFolders(t *testing.T) {
	for _, scope := range []string{ScopeDriveFile, ScopeDrive} {
		t.Run(ShortScope(scope), func(t *testing.T) {
			d, srv, _ := newDrive(t, scope)
			// An old top-level title folder Scriptcast made, and one made by hand.
			old := srv.AddItem(googletest.Item{Name: "Acme Media", MimeType: googletest.FolderMimeType, AppCreated: true, Created: time.Now().Add(-2 * time.Hour)})
			hand := srv.AddItem(googletest.Item{Name: "acme media", MimeType: googletest.FolderMimeType, Created: time.Now().Add(-time.Hour)})
			// A tagged folder with another value, one in the trash, one nested.
			srv.AddItem(googletest.Item{Name: "Acme Media", MimeType: googletest.FolderMimeType, AppCreated: true, Properties: map[string]string{ClientPropertyKey: "title"}})
			srv.AddItem(googletest.Item{Name: "Acme Media", MimeType: googletest.FolderMimeType, AppCreated: true, Trashed: true, Properties: map[string]string{ClientPropertyKey: ClientPropertyValue}})
			clientFolder(srv, "Acme Media", old, time.Now())
			cf, err := d.EnsureClientFolder(context.Background(), "Acme Media", "")
			if err != nil || !cf.Created || cf.ID == old || cf.ID == hand {
				t.Fatalf("%+v %v", cf, err)
			}
			if it, _ := srv.Item(old); len(it.Properties) != 0 {
				t.Errorf("the old folder was tagged: %+v", it)
			}
		})
	}
}

func TestEnsureClientFolderTwoMatchesUsesTheOldest(t *testing.T) {
	d, srv, _ := newDrive(t, ScopeDriveFile)
	l := capture(d)
	now := time.Now()
	newer := clientFolder(srv, "acme media", "", now.Add(-time.Hour))
	oldest := clientFolder(srv, "Acme Media", "", now.Add(-48*time.Hour))
	clientFolder(srv, "Other Client", "", now.Add(-72*time.Hour))
	cf, err := d.EnsureClientFolder(context.Background(), "Acme Media", "")
	if err != nil || cf.ID != oldest || cf.ID == newer || cf.Created {
		t.Fatalf("%+v %v", cf, err)
	}
	if len(l.warnings) != 1 || !strings.Contains(l.warnings[0], "2 client folders") || !strings.Contains(l.warnings[0], "oldest") {
		t.Errorf("warnings %q", l.warnings)
	}
	if srv.Count("files.create") != 0 {
		t.Error("a folder was created")
	}
}

// "Done when": more than 10 clients; the listing paginates.
func TestListClientFoldersPaginates(t *testing.T) {
	d, srv, _ := newDrive(t, ScopeDriveFile)
	srv.MaxPageSize = 10 // Drive may return fewer items than pageSize
	start := time.Now().Add(-100 * time.Hour)
	for i := range 25 {
		clientFolder(srv, fmt.Sprintf("Client %02d", i), "", start.Add(time.Duration(i)*time.Hour))
	}
	fs, err := d.ListClientFolders(context.Background(), "")
	if err != nil || len(fs) != 25 {
		t.Fatalf("%d folders, %v", len(fs), err)
	}
	for i, f := range fs {
		if f.Name != fmt.Sprintf("Client %02d", i) {
			t.Errorf("folder %d is %q (want oldest first)", i, f.Name)
		}
	}
	var tokens []string
	for _, r := range srv.Requests() {
		if r.Op == "files.list" {
			if r.Query.Get("pageSize") != "100" {
				t.Errorf("pageSize %q", r.Query.Get("pageSize"))
			}
			tokens = append(tokens, r.Query.Get("pageToken"))
		}
	}
	if len(tokens) != 3 || tokens[0] != "" || tokens[1] == "" || tokens[2] == "" || tokens[1] == tokens[2] {
		t.Errorf("page tokens %q", tokens)
	}
	// The newest client is on the last page; EnsureClientFolder finds it.
	cf, err := d.EnsureClientFolder(context.Background(), "client 24", "")
	if err != nil || cf.Created || cf.Name != "Client 24" {
		t.Errorf("%+v %v", cf, err)
	}

	// Without a cap, 150 clients come in two pages of up to 100.
	d, srv, _ = newDrive(t, ScopeDriveFile)
	for i := range 150 {
		clientFolder(srv, fmt.Sprintf("C%03d", i), "", start.Add(time.Duration(i)*time.Minute))
	}
	fs, err = d.ListClientFolders(context.Background(), "")
	if err != nil || len(fs) != 150 || srv.Count("files.list") != 2 {
		t.Errorf("%d folders in %d pages, %v", len(fs), srv.Count("files.list"), err)
	}
}

func TestListClientFoldersStopsOnARepeatedToken(t *testing.T) {
	d, srv, _ := newDrive(t, ScopeDriveFile)
	srv.MaxPageSize = 1
	srv.RepeatPageToken = true // a broken server that hands back the same token
	for i := range 3 {
		clientFolder(srv, fmt.Sprintf("C%d", i), "", time.Now().Add(time.Duration(i)*time.Second))
	}
	fs, err := d.ListClientFolders(context.Background(), "")
	if err != nil || srv.Count("files.list") > 3 || len(fs) == 0 {
		t.Errorf("%d folders, %d calls, %v", len(fs), srv.Count("files.list"), err)
	}
}

func TestEnsureClientFolderUnderParent(t *testing.T) {
	d, srv, _ := newDrive(t, ScopeDriveFile)
	parent, _, err := d.EnsureFolder(context.Background(), "Scriptcast", "")
	if err != nil {
		t.Fatal(err)
	}
	atRoot := clientFolder(srv, "Acme Media", "", time.Now().Add(-time.Hour))
	cf, err := d.EnsureClientFolder(context.Background(), "Acme Media", parent.ID)
	if err != nil || !cf.Created || cf.ID == atRoot {
		t.Fatalf("%+v %v", cf, err)
	}
	if it, _ := srv.Item(cf.ID); !slices.Equal(it.Parents, []string{parent.ID}) {
		t.Errorf("parents %v", it.Parents)
	}
	if q := lastRequest(srv, "files.list").Query.Get("q"); !strings.Contains(q, QueryString(parent.ID)+" in parents") {
		t.Errorf("q %q", q)
	}
}

func TestEnsureClientFolderNeverDuplicatesAfterAFailedCreate(t *testing.T) {
	d, srv, _ := newDrive(t, ScopeDriveFile)
	srv.Fail("files.create", googletest.Failure{Status: 503, After: true})
	cf, err := d.EnsureClientFolder(context.Background(), "Acme Media", "")
	if err != nil || !cf.Created {
		t.Fatalf("%+v %v", cf, err)
	}
	if n := len(srv.Children(googletest.RootID)); n != 1 {
		t.Errorf("%d folders, want 1", n)
	}
}

func TestEnsureClientFolderRefusesABadName(t *testing.T) {
	d, srv, _ := newDrive(t, ScopeDriveFile)
	for _, name := range []string{"", "  ", "a\nb"} {
		if _, err := d.EnsureClientFolder(context.Background(), name, ""); err == nil {
			t.Errorf("%q accepted", name)
		}
	}
	if len(srv.Requests()) != 0 {
		t.Errorf("requests %v", srv.Ops())
	}
}

func TestFakeRecordsSharingOnAClientFolder(t *testing.T) {
	d, srv, _ := newDrive(t, ScopeDriveFile)
	cf, err := d.EnsureClientFolder(context.Background(), "Acme Media", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Share(context.Background(), cf.ID, []Permission{{Type: "anyone", Role: "reader"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Invite(context.Background(), cf.ID, "editor@example.com", "hi"); err != nil {
		t.Fatal(err)
	}
	v := srv.TakeViolations()
	if len(v) != 2 || !strings.Contains(v[0], "client folder") {
		t.Errorf("violations %q", v)
	}
}

func TestFakeQueryParsesProperties(t *testing.T) {
	q := "mimeType = " + QueryString(FolderMimeType) + " and properties has { key=" + QueryString("scriptcast_kind") + " and value=" + QueryString("it's") + " } and trashed = false"
	cs, err := googletest.ParseQuery(q)
	if err != nil || len(cs) != 3 || cs[1].Field != "properties" || cs[1].Op != "has" || cs[1].Key != "scriptcast_kind" || cs[1].Value != "it's" {
		t.Fatalf("%+v %v", cs, err)
	}
	for _, bad := range []string{
		"properties has { key='a' }",
		"properties has { value='a' and key='b' }",
		"properties has key='a' and value='b'",
		"properties has { key='a' and value='b'",
		"properties = 'a'",
	} {
		if _, err := googletest.ParseQuery(bad); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
}

func lastRequest(srv *googletest.Server, op string) googletest.Request {
	var last googletest.Request
	for _, r := range srv.Requests() {
		if r.Op == op {
			last = r
		}
	}
	if last.Query == nil {
		last.Query = url.Values{}
	}
	return last
}
