package google

import (
	"bytes"
	"context"
	"strings"
	"testing"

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

	req := PublishRequest{Title: title, ShareMode: "auto", Emails: []string{"editor@example.com"}, HasWhatsApp: true}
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
	var folders int
	for _, it := range srv.Children(googletest.RootID) {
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
	r, err := d.Publish(ctx, PublishRequest{Title: "Quiet", ShareMode: "private", Emails: []string{"a@example.com"}, HasWhatsApp: true, Files: publishFiles("Quiet", []byte("mp3"), []byte("txt"))})
	if err != nil || len(r.Sharing) != 0 || srv.Count("permissions.create") != 0 {
		t.Errorf("private: %+v %v", r, err)
	}
	if _, err := d.Publish(ctx, PublishRequest{Title: "  "}); err == nil {
		t.Error("empty title accepted")
	}
	if _, err := d.Publish(ctx, PublishRequest{Title: "x", ShareMode: "public"}); err == nil || !strings.Contains(err.Error(), "share_mode") {
		t.Errorf("bad mode: %v", err)
	}
	// Sharing failure still returns the folder.
	srv.NonGoogleEmails = []string{"nogoogle@example.org"}
	r, err = d.Publish(ctx, PublishRequest{Title: "Shared", ShareMode: "auto", Emails: []string{"nogoogle@example.org"}, Files: publishFiles("Shared", []byte("a"), []byte("b"))})
	if err == nil || r == nil || r.FolderID == "" || len(r.Files) != 2 {
		t.Errorf("sharing failure: %+v %v", r, err)
	}
}
