package google

import (
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/shtmthw/scriptcast/internal/config"
	"github.com/shtmthw/scriptcast/internal/events"
	"github.com/shtmthw/scriptcast/internal/secrets"
)

// Live tests call the real Google APIs with the stored google_token, so
// connect first with `scriptcast auth google`. They are skipped unless
// SCRIPTCAST_LIVE_GOOGLE=1. Run them with -v to see what they created:
//
//	SCRIPTCAST_LIVE_GOOGLE=1 go test ./internal/google -run Live -v
//
// TestLiveTwoRunsSameTitle makes one test-only folder in My Drive (or in
// SCRIPTCAST_LIVE_DRIVE_PARENT), shares nothing, and prints its name and
// link so you can delete it.
//
// TestLiveRevokedTokenGivesReauth also needs SCRIPTCAST_LIVE_GOOGLE_REVOKE=1.
// It revokes the stored token at Google, which disconnects Scriptcast for
// this Google account; run `scriptcast auth google` again afterwards.

type live struct {
	oauth *OAuth
	store *secrets.Store
	ts    *TokenSource
	drive *Drive
	e     Endpoints
}

func liveSetup(t *testing.T) *live {
	t.Helper()
	if os.Getenv("SCRIPTCAST_LIVE_GOOGLE") != "1" {
		t.Skip("set SCRIPTCAST_LIVE_GOOGLE=1 to call the real Google APIs")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	path, err := config.Path()
	if err != nil {
		t.Fatal(err)
	}
	cfg, _, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := config.Dir()
	if err != nil {
		t.Fatal(err)
	}
	store, err := secrets.Open(ctx, secrets.Options{FallbackDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	client, _, err := ResolveClient(ctx, cfg.GoogleClientID, store.Get)
	if err != nil {
		t.Fatal(err)
	}
	e, err := EndpointsFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	l := &live{oauth: NewOAuth(client, e), store: store, e: e}
	l.ts = NewTokenSource(l.oauth, store)
	l.ts.Log = func(s string) { t.Log(s) }
	if _, err := l.ts.Token(ctx); err != nil {
		t.Fatalf("no usable Google token (%v); run: scriptcast auth google", err)
	}
	l.drive = NewDrive(e, l.ts)
	l.drive.Log = func(s string) { t.Log(s) }
	return l
}

func md5Hex(b []byte) string {
	s := md5.Sum(b)
	return hex.EncodeToString(s[:])
}

func randomBytes(t *testing.T, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestLiveTwoRunsSameTitle(t *testing.T) {
	l := liveSetup(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	d := l.drive
	d.ChunkSize = 256 << 10 // several chunks per MP3, to exercise resumable upload

	user, err := d.About(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("Connected as %s", user.EmailAddress)

	// Quotes and an apostrophe exercise the q escaping on the real Drive.
	title := fmt.Sprintf(`Scriptcast live test %s - "quotes" & Rachel's (safe to delete)`, time.Now().Format("20060102-150405"))
	parent := os.Getenv("SCRIPTCAST_LIVE_DRIVE_PARENT")
	runs := [2][2][]byte{
		{randomBytes(t, 600_000), []byte("Live test, first run.\n")},
		{randomBytes(t, 700_000), []byte("Live test, second run.\n")},
	}
	// The client folder is reused by later live runs; the second run types
	// the name in another case, which must find the same folder (and checks
	// the properties query on the real Drive).
	clients := [2]string{"Scriptcast live test client", "SCRIPTCAST LIVE TEST CLIENT"}
	var folderID, clientID string
	for i, run := range runs {
		res, err := d.Publish(ctx, PublishRequest{Title: title, Client: clients[i], Parent: parent, ShareMode: config.SharePrivate, Files: publishFiles(title, run[0], run[1])})
		if res != nil && folderID == "" {
			folderID, clientID = res.FolderID, res.ClientFolderID
			t.Logf("CREATED Drive folder %q / %q: %s (delete it when done)", res.ClientName, title, res.FolderURL)
			fmt.Fprintf(os.Stderr, "scriptcast live test created Drive folder %q / %q: %s\n", res.ClientName, title, res.FolderURL)
		}
		if err != nil {
			t.Fatalf("run %d: %v", i+1, err)
		}
		if res.ClientFolderID != clientID || res.ClientName != clients[0] {
			t.Errorf("run %d: client folder %s %q, want %s %q", i+1, res.ClientFolderID, res.ClientName, clientID, clients[0])
		}
		if res.FolderCreated != (i == 0) {
			t.Errorf("run %d: FolderCreated = %v", i+1, res.FolderCreated)
		}
		for _, f := range res.Files {
			if f.NewRevision != (i == 1) {
				t.Errorf("run %d: %s NewRevision = %v", i+1, f.Name, f.NewRevision)
			}
		}
	}

	cs, err := d.ListClientFolders(ctx, parent)
	if err != nil {
		t.Fatal(err)
	}
	var tagged int
	for _, c := range cs {
		if c.ID == clientID && c.Properties[ClientPropertyKey] == ClientPropertyValue {
			tagged++
		}
	}
	if tagged != 1 {
		t.Errorf("the client folder %s is not in the tagged listing (%d client folders)", clientID, len(cs))
	}
	folders, err := d.search(ctx, "name = "+QueryString(title)+" and mimeType = "+QueryString(FolderMimeType)+
		" and "+QueryString(clientID)+" in parents and trashed = false", "checking")
	if err != nil {
		t.Fatal(err)
	}
	if len(folders) != 1 || folders[0].ID != folderID {
		t.Fatalf("%d folders named %q, want 1", len(folders), title)
	}
	files, err := d.search(ctx, QueryString(folderID)+" in parents and trashed = false", "checking")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Fatalf("%d files in the folder, want 2", len(files))
	}
	want := map[string]string{title + ".mp3": md5Hex(runs[1][0]), title + ".txt": md5Hex(runs[1][1])}
	for _, f := range files {
		revs, err := d.Revisions(ctx, f.ID)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%s: %d revisions, head MD5 %s", f.Name, len(revs), f.MD5)
		if len(revs) != 2 {
			t.Errorf("%s has %d revisions, want 2", f.Name, len(revs))
		}
		if w, ok := want[f.Name]; !ok || f.MD5 != w {
			t.Errorf("%s: MD5 %s, want the second run's %s", f.Name, f.MD5, w)
		}
	}
}

func TestLiveRevokedTokenGivesReauth(t *testing.T) {
	l := liveSetup(t)
	if os.Getenv("SCRIPTCAST_LIVE_GOOGLE_REVOKE") != "1" {
		t.Skip("set SCRIPTCAST_LIVE_GOOGLE_REVOKE=1 to revoke the stored token (you must reconnect afterwards)")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	tok, err := l.ts.Token(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.oauth.Revoke(ctx, tok.RefreshToken); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	fmt.Fprintln(os.Stderr, "scriptcast live test revoked the stored Google token; run `scriptcast auth google` to reconnect")
	t.Log("Revoked the stored token at Google; reconnect with `scriptcast auth google` afterwards")

	// Work on a copy so the test sees the refresh fail, not a cached token.
	copyStore, _ := memStore()
	_ = copyStore.Set(ctx, secrets.GoogleToken, tok.JSON())
	var lastErr error
	for range 12 { // revocation can take a few seconds to reach every server
		ts := NewTokenSource(l.oauth, copyStore)
		_, lastErr = NewDrive(l.e, ts).About(ctx)
		if ErrorCode(lastErr) == events.CodeGoogleReauth {
			break
		}
		time.Sleep(5 * time.Second)
	}
	if ErrorCode(lastErr) != events.CodeGoogleReauth || lastErr.Error() != ReauthMessage {
		t.Fatalf("after revoke: %v (code %q), want google_reauth", lastErr, ErrorCode(lastErr))
	}
	if strings.Contains(lastErr.Error(), tok.RefreshToken) {
		t.Error("the error shows the refresh token")
	}
	_, err = NewTokenSource(l.oauth, copyStore).Refresh(ctx)
	if ErrorCode(err) != events.CodeGoogleReauth {
		t.Errorf("refresh after revoke: %v", err)
	}
}
