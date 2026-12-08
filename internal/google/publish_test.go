package google

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shtmthw/scriptcast/internal/google/googletest"
)

func publishFiles(title string, mp3, txt []byte) []Upload {
	return []Upload{
		{Name: title + ".mp3", MimeType: "audio/mpeg", Content: bytes.NewReader(mp3), Size: int64(len(mp3))},
		{Name: title + ".txt", MimeType: "text/plain", Content: bytes.NewReader(txt), Size: int64(len(txt))},
	}
}

func TestPublishTwoRunsSameTitle(t *testing.T) {
	d, srv, _ := newDrive(t, ScopeDriveFile)
	d.ChunkSize = 256 << 10
	const title = `Agentic AI Ep 3 - "Tool Calling" & Rachel's notes`
	ctx := context.Background()
	mp3a, txta := payload(600_000, 1), []byte("First take.\n")
	mp3b, txtb := payload(700_000, 2), []byte("Second take, edited.\n")

	req := PublishRequest{Title: title, Client: "Acme Media", ShareMode: "auto", Emails: []string{"editor@example.com"}, HasWhatsApp: true}
	req.Files = publishFiles(title, mp3a, txta)
	r1, err := d.Publish(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	req.Files = publishFiles(title, mp3b, txtb)
	r2, err := d.Publish(ctx, req)
	if err != nil {
		t.Fatal(err)
	}

	if !r1.FolderCreated || r2.FolderCreated || r1.FolderID != r2.FolderID {
		t.Errorf("folders: %+v / %+v", r1, r2)
	}
	if r2.FolderURL != "https://drive.google.com/drive/folders/"+r2.FolderID {
		t.Errorf("folder URL %q", r2.FolderURL)
	}
	if r1.ClientFolderID == "" || r2.ClientFolderID != r1.ClientFolderID || r2.ClientName != "Acme Media" {
		t.Errorf("client folders: %+v / %+v", r1, r2)
	}
	if root := srv.Children(googletest.RootID); len(root) != 1 || root[0].ID != r1.ClientFolderID {
		t.Fatalf("root holds %+v, want only the client folder", root)
	}
	var folders int
	for _, it := range srv.Children(r1.ClientFolderID) {
		if it.IsFolder() && it.Name == title {
			folders++
		}
	}
	if folders != 1 {
		t.Fatalf("%d folders named %q, want 1", folders, title)
	}
	files := srv.Children(r1.FolderID)
	if len(files) != 2 {
		t.Fatalf("%d files in the folder, want 2", len(files))
	}
	want := map[string][2][]byte{title + ".mp3": {mp3a, mp3b}, title + ".txt": {txta, txtb}}
	for _, f := range files {
		w, ok := want[f.Name]
		if !ok {
			t.Errorf("unexpected file %q", f.Name)
			continue
		}
		if len(f.Revisions) != 2 || !bytes.Equal(f.Revisions[0].Data, w[0]) || !bytes.Equal(f.Revisions[1].Data, w[1]) {
			t.Errorf("%s: %d revisions or wrong content", f.Name, len(f.Revisions))
		}
	}
	for i, up := range r2.Files {
		if !up.NewRevision || up.ID != r1.Files[i].ID {
			t.Errorf("second run file %d = %+v", i, up)
		}
	}
	// Sharing ran both times and stayed at one viewer plus the link.
	it, _ := srv.Item(r1.FolderID)
	if len(it.Permissions) != 2 || len(r2.Sharing) != 2 {
		t.Errorf("permissions %+v, sharing %+v", it.Permissions, r2.Sharing)
	}
}

func TestPublishPrivateAndErrors(t *testing.T) {
	d, srv, _ := newDrive(t, ScopeDriveFile)
	ctx := context.Background()
	r, err := d.Publish(ctx, PublishRequest{Title: "Quiet", Client: "Acme", ShareMode: "private", Emails: []string{"a@example.com"}, HasWhatsApp: true, Files: publishFiles("Quiet", []byte("mp3"), []byte("txt"))})
	if err != nil || len(r.Sharing) != 0 || srv.Count("permissions.create") != 0 {
		t.Errorf("private: %+v %v", r, err)
	}
	if _, err := d.Publish(ctx, PublishRequest{Title: "  ", Client: "Acme"}); err == nil {
		t.Error("empty title accepted")
	}
	if _, err := d.Publish(ctx, PublishRequest{Title: "x", Client: "Acme", ShareMode: "public"}); err == nil || !strings.Contains(err.Error(), "share_mode") {
		t.Errorf("bad mode: %v", err)
	}
	before := len(srv.Requests())
	if _, err := d.Publish(ctx, PublishRequest{Title: "x", Client: " \t"}); err == nil || !strings.Contains(err.Error(), "client name") {
		t.Errorf("no client: %v", err)
	}
	if len(srv.Requests()) != before {
		t.Error("a request was made without a client")
	}
	// Sharing failure still returns the folder.
	srv.NonGoogleEmails = []string{"nogoogle@example.org"}
	r, err = d.Publish(ctx, PublishRequest{Title: "Shared", Client: "Acme", ShareMode: "auto", Emails: []string{"nogoogle@example.org"}, Files: publishFiles("Shared", []byte("a"), []byte("b"))})
	if err == nil || r == nil || r.FolderID == "" || len(r.Files) != 2 {
		t.Errorf("sharing failure: %+v %v", r, err)
	}
}

// Publish puts the files in <parent>/<client>/<title> and shares the title folder
// only (the fake records a violation if the client folder is ever shared).
func TestPublishIntoClientFolder(t *testing.T) {
	d, srv, _ := newDrive(t, ScopeDriveFile)
	ctx := context.Background()
	parent, _, err := d.EnsureFolder(ctx, "Scriptcast", "")
	if err != nil {
		t.Fatal(err)
	}
	req := PublishRequest{Title: "Ep 1", Client: "Acme Media", Parent: parent.ID, ShareMode: "anyone_with_link", Emails: []string{"editor@example.com"}}
	req.Files = publishFiles("Ep 1", []byte("mp3"), []byte("txt"))
	r1, err := d.Publish(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	cf, ok := srv.Item(r1.ClientFolderID)
	if !ok || !cf.IsClientFolder() || cf.Name != "Acme Media" || !slices.Equal(cf.Parents, []string{parent.ID}) {
		t.Fatalf("client folder %+v", cf)
	}
	title, _ := srv.Item(r1.FolderID)
	if title.Name != "Ep 1" || !slices.Equal(title.Parents, []string{cf.ID}) || title.IsClientFolder() || len(title.Permissions) != 2 {
		t.Fatalf("title folder %+v", title)
	}
	if len(cf.Permissions) != 0 {
		t.Errorf("the client folder has permissions %+v", cf.Permissions)
	}
	if r1.FolderURL != FolderURL(title.ID) || len(r1.Warnings) != 0 {
		t.Errorf("result %+v", r1)
	}

	// A client folder found beforehand is not looked up again.
	lists := srv.Count("files.list")
	req.Title, req.Client = "Ep 2", ""
	req.ClientFolder = &ClientFolder{ID: cf.ID, Name: cf.Name}
	req.Files = publishFiles("Ep 2", []byte("mp3"), []byte("txt"))
	r2, err := d.Publish(ctx, req)
	if err != nil || r2.ClientFolderID != cf.ID || r2.ClientName != "Acme Media" {
		t.Fatalf("%+v %v", r2, err)
	}
	for _, r := range srv.Requests()[lists:] {
		if r.Op == "files.list" && strings.Contains(r.Query.Get("q"), "properties has") {
			t.Error("the client folder was looked up again")
		}
	}
	if n := len(srv.Children(cf.ID)); n != 2 {
		t.Errorf("%d title folders in the client folder", n)
	}
	if v := srv.Violations(); len(v) > 0 {
		t.Errorf("violations %q", v)
	}
}

// Rule 8: a top-level <title> folder from before client folders stays, and a
// run that creates <client>/<title> warns that the link is new.
func TestPublishWarnsAboutAnOlderTitleFolder(t *testing.T) {
	d, srv, _ := newDrive(t, ScopeDriveFile)
	ctx := context.Background()
	old, _, err := d.EnsureFolder(ctx, "Ep 5", "")
	if err != nil {
		t.Fatal(err)
	}
	req := PublishRequest{Title: "Ep 5", Client: "Acme Media", ShareMode: "private", Files: publishFiles("Ep 5", []byte("a"), []byte("b"))}
	r, err := d.Publish(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	want := `An older folder "Ep 5" exists outside any client; this run uses Acme Media/Ep 5, so the link is new.`
	if !slices.Equal(r.Warnings, []string{want}) || r.FolderID == old.ID {
		t.Errorf("warnings %q, folder %s (old %s)", r.Warnings, r.FolderID, old.ID)
	}
	if it, ok := srv.Item(old.ID); !ok || it.Trashed || !slices.Equal(it.Parents, []string{googletest.RootID}) || len(srv.Children(old.ID)) != 0 {
		t.Errorf("the old folder changed: %+v", it)
	}
	// Only a run that creates the title folder warns.
	req.Files = publishFiles("Ep 5", []byte("c"), []byte("d"))
	if r, err := d.Publish(ctx, req); err != nil || len(r.Warnings) != 0 {
		t.Errorf("second run: %+v %v", r, err)
	}
	// A client folder that happens to share the title's name is not an old folder.
	clientFolder(srv, "Ep 6", "", time.Now().Add(-time.Hour))
	req.Title, req.Files = "Ep 6", publishFiles("Ep 6", []byte("e"), []byte("f"))
	if r, err := d.Publish(ctx, req); err != nil || len(r.Warnings) != 0 || !r.FolderCreated {
		t.Errorf("client named like the title: %+v %v", r, err)
	}
	// The old-folder lookup failing is only logged.
	l := capture(d)
	srv.Fail("files.list", googletest.Failure{Status: 400})
	if w := d.olderTitleFolder(ctx, "Ep 5", "", "Acme Media"); w != "" || len(l.logs) != 1 || !strings.Contains(l.logs[0], "Could not check for an older folder") {
		t.Errorf("warning %q, logs %q", w, l.logs)
	}
}
