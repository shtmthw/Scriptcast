package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shtmthw/scriptcast/internal/config"
	"github.com/shtmthw/scriptcast/internal/google"
	"github.com/shtmthw/scriptcast/internal/google/googletest"
)

// updateConfig changes the saved settings, keeping the rest.
func (h *harness) updateConfig(mod func(*config.Config)) {
	h.t.Helper()
	cfg, _, err := config.Load(h.configPath())
	if err != nil {
		h.t.Fatal(err)
	}
	mod(&cfg)
	if err := config.Save(h.configPath(), cfg); err != nil {
		h.t.Fatal(err)
	}
}

func clientProps() map[string]string {
	return map[string]string{googletest.ClientPropertyKey: googletest.ClientPropertyValue}
}

// "Done when": an end-to-end test against all the fakes runs --client
// "Acme Media" with two scripts that have different titles.
func TestRunClientFoldersEndToEnd(t *testing.T) {
	w := newWorld(t, nil)
	one := w.script("one.txt", "title: T1\nvoice: Rachel\nwhatsapp: +8801712345678\nemail: editor@example.com\n---\nFirst.\n")
	two := w.script("two.txt", "title: T2\nvoice: Aria\nemail: owner@example.com\n---\nSecond.\n")
	w.h.open = func(string) error { return nil } // click-to-chat
	code, out, errOut := w.h.run("", "run", "--json", "--client", "Acme Media", one, two)
	if code != 0 {
		t.Fatalf("exit %d\n%s\n%s", code, out, errOut)
	}
	evs := runEvents(t, out)
	res := results(evs)

	// Parent/Acme Media/{T1,T2}/{.mp3,.txt}
	client := w.clientFolder(t, googletest.RootID)
	if client.Name != "Acme Media" || len(w.google.Children(googletest.RootID)) != 1 {
		t.Fatalf("root: %+v", w.google.Children(googletest.RootID))
	}
	titleIDs := map[string]bool{}
	for i, title := range []string{"T1", "T2"} {
		r := res[i]
		fs := w.titleFolders(client.ID, title)
		if r == nil || len(fs) != 1 {
			t.Fatalf("%s: result %+v, %d folders", title, r, len(fs))
		}
		f := fs[0]
		titleIDs[f.ID] = true
		if r.FolderID != f.ID || r.FolderURL != google.FolderURL(f.ID) || r.Client != "Acme Media" || r.ClientFolderID != client.ID {
			t.Errorf("%s: result %+v, folder %s", title, r, f.ID)
		}
		var names []string
		for _, it := range w.google.Children(f.ID) {
			names = append(names, it.Name)
		}
		slices.Sort(names)
		if !slices.Equal(names, []string{title + ".mp3", title + ".txt"}) {
			t.Errorf("%s holds %q", title, names)
		}
		if len(f.Permissions) == 0 {
			t.Errorf("%s has no permissions", title)
		}
	}
	// Permissions and invites land only on title folders.
	for _, it := range w.google.Items() {
		if len(it.Permissions) > 0 && !titleIDs[it.ID] {
			t.Errorf("%q (%s) has permissions %+v", it.Name, it.ID, it.Permissions)
		}
	}
	invites := w.google.Invites()
	if len(invites) != 2 {
		t.Errorf("invites %+v", invites)
	}
	for _, inv := range invites {
		if !titleIDs[inv.FileID] {
			t.Errorf("invite to %s on %s, not a title folder", inv.To, inv.FileID)
		}
	}

	// A second run, typed differently, reuses the same client folder.
	code, out, errOut = w.h.run("", "run", "--json", "--client", "  acme   media ", one)
	if code != 0 {
		t.Fatalf("second run: exit %d\n%s\n%s", code, out, errOut)
	}
	r := results(runEvents(t, out))[0]
	if again := w.clientFolder(t, googletest.RootID); again.ID != client.ID || r.ClientFolderID != client.ID || r.Client != "Acme Media" || r.FolderID != res[0].FolderID || r.FolderCreated {
		t.Errorf("second run: client %+v, result %+v", again, r)
	}
	if !strings.Contains(out, `Using the existing client folder \"Acme Media\" for \"acme media\"`) {
		t.Errorf("no log line about the case:\n%s", out)
	}
	if n := w.google.Count("files.create"); n != 3 {
		t.Errorf("%d folders created in all, want 3 (client, T1, T2)", n)
	}
	noSecrets(t, out+errOut, cliKey, cliWAToken, cliSMTPPass, cliGoogleClientSecret)
}

func TestRunClientFolderUnderTheParentFolder(t *testing.T) {
	w := newWorld(t, nil)
	parent := w.google.AddItem(googletest.Item{Name: "Scriptcast", MimeType: googletest.FolderMimeType, AppCreated: true})
	w.h.updateConfig(func(c *config.Config) { c.DriveParentFolder = parent })
	// A same-named client folder at the root is a different place.
	w.google.AddItem(googletest.Item{Name: "Acme Media", MimeType: googletest.FolderMimeType, AppCreated: true, Properties: clientProps()})
	file := w.script("ep.txt", "title: Ep 1\nvoice: Rachel\n---\nText.\n")
	code, out, errOut := w.h.run("", "run", "--json", "--client", "Acme Media", file)
	if code != 0 {
		t.Fatalf("exit %d\n%s\n%s", code, out, errOut)
	}
	client := w.clientFolder(t, parent)
	r := results(runEvents(t, out))[0]
	if r.ClientFolderID != client.ID || !slices.Equal(client.Parents, []string{parent}) || len(w.titleFolders(client.ID, "Ep 1")) != 1 {
		t.Errorf("client %+v, result %+v", client, r)
	}
}

// "Done when": no --client, --client= or a control character give exit 2
// and client_invalid with zero calls to the ElevenLabs and Google fakes, in
// a dry run too.
func TestRunClientInvalid(t *testing.T) {
	cases := map[string][]string{
		"no --client":       nil,
		"--client=":         {"--client="},
		"only spaces":       {"--client", "   "},
		"only a tab":        {"--client=\t"},
		"bell":              {"--client", "Acme\x07Media"},
		"newline":           {"--client", "Acme\nMedia"},
		"U+0085":            {"--client", "Acme\u0085Media"},
		"U+2028":            {"--client", "Acme\u2028Media"},
		"101 characters":    {"--client", strings.Repeat("x", 101)},
		"--client no value": {"--client"},
	}
	for name, flags := range cases {
		for _, dry := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s dry=%v", name, dry), func(t *testing.T) {
				w := newWorld(t, nil)
				file := w.script("ep.txt", sampleScript)
				args := []string{"run", "--json"}
				if dry {
					args = append(args, "--dry-run")
				}
				args = append(args, file)
				args = append(args, flags...) // flags may follow the files
				code, out, _ := w.h.run("", args...)
				evs := runEvents(t, out)
				errs := errorsOf(evs)
				if code != 2 || len(errs) != 1 || errs[0].Code != "client_invalid" || errs[0].Job != nil || errs[0].Step != "" {
					t.Fatalf("exit %d, errors %+v", code, errs)
				}
				if last := evs[len(evs)-1]; last.Type != "done" || *last.OK {
					t.Errorf("last %+v", last)
				}
				if n := w.eleven.Requests(); n != 0 {
					t.Errorf("%d ElevenLabs requests", n)
				}
				if ops := w.google.Ops(); len(ops) != 0 {
					t.Errorf("Google requests %q", ops)
				}
			})
		}
	}
	// The messages say what to do.
	w := newWorld(t, nil)
	file := w.script("ep.txt", sampleScript)
	_, out, _ := w.h.run("", "run", "--json", file)
	if e := errorsOf(runEvents(t, out)); !strings.Contains(e[0].Message, "--client") {
		t.Errorf("message %q", e[0].Message)
	}
	_, out, _ = w.h.run("", "run", "--json", "--client", "a\nb", file)
	if e := errorsOf(runEvents(t, out)); !strings.Contains(e[0].Message, "one line") {
		t.Errorf("message %q", e[0].Message)
	}
	// Human output too.
	if code, _, errOut := w.h.run("", "run", file); code != 2 || !strings.Contains(errOut, "No client is set") {
		t.Errorf("human: exit %d %q", code, errOut)
	}
}

// "Done when": two scripts titled "Ep 5" in one run. The second fails at
// parse, ElevenLabs sees exactly one job, and the exit code is 1.
func TestRunDuplicateTitles(t *testing.T) {
	w := newWorld(t, nil)
	a := w.script("a.txt", "title: Ep 5\nvoice: Rachel\n---\nFirst take.\n")
	b := w.script("b.txt", "title: Ep 5\nvoice: Rachel\n---\nSecond take.\n")
	code, out, errOut := w.h.run("", "run", "--json", "--client", "Acme Media", a, b)
	if code != 1 {
		t.Fatalf("exit %d\n%s\n%s", code, out, errOut)
	}
	evs := runEvents(t, out)
	errs := errorsOf(evs)
	want := `Another script in this run is also titled "Ep 5": both would use the folder Acme Media/Ep 5 and the later one would replace the earlier one's files. Change one title: line, or run them separately.`
	if len(errs) != 1 || *errs[0].Job != 1 || errs[0].Step != "parse" || errs[0].Message != want {
		t.Fatalf("errors %+v", errs)
	}
	if got := stepStates(evs, 1); !slices.Equal(got, []string{"parse:running", "parse:failed", "tts:skipped", "drive:skipped", "deliver:skipped"}) {
		t.Errorf("job 1 steps %q", got)
	}
	if calls := w.eleven.Calls(); len(calls) != 1 || !strings.Contains(calls[0].Text, "First take") {
		t.Errorf("TTS calls %+v", calls)
	}
	res := results(evs)
	if res[0] == nil || !res[0].OK || res[1] != nil {
		t.Errorf("results %+v", res)
	}
	client := w.clientFolder(t, googletest.RootID)
	if fs := w.titleFolders(client.ID, "Ep 5"); len(fs) != 1 {
		t.Errorf("%d Ep 5 folders", len(fs))
	}

	// Case and surrounding spaces do not make titles different; a dry run
	// catches it too, and every later duplicate fails.
	c := w.script("c.txt", "title:  EP 5 \nvoice: Rachel\n---\nThird take.\n")
	d := w.script("d.txt", "title: Ep 6\nvoice: Rachel\n---\nOther.\n")
	code, out, _ = w.h.run("", "run", "--json", "--dry-run", "--client", "acme media", a, c, d, b)
	errs = errorsOf(runEvents(t, out))
	if code != 1 || len(errs) != 2 || *errs[0].Job != 1 || *errs[1].Job != 3 || !strings.Contains(errs[0].Message, `titled "EP 5": both would use the folder acme media/EP 5`) {
		t.Errorf("dry run: exit %d, errors %+v", code, errs)
	}
	// A later run with the same title still updates its folder.
	if code, out, errOut := w.h.run("", "run", "--json", "--client", "Acme Media", b); code != 0 {
		t.Fatalf("later run: exit %d\n%s\n%s", code, out, errOut)
	}
	if fs := w.titleFolders(client.ID, "Ep 5"); len(fs) != 1 {
		t.Errorf("%d Ep 5 folders after a later run", len(fs))
	}
}

// Rule 6: the client folder is looked up once per run, after the Google
// check and before any voiceover; a failure fails every script at parse.
func TestRunClientLookupFailureFailsEveryScriptAtParse(t *testing.T) {
	w := newWorld(t, nil)
	a := w.script("a.txt", "title: A\nvoice: Rachel\n---\nA.\n")
	b := w.script("b.txt", "title: B\nvoice: Rachel\n---\nB.\n")
	w.google.Fail("files.list", googletest.Failure{Status: 400})
	code, out, _ := w.h.run("", "run", "--json", "--client", "Acme Media", a, b)
	errs := errorsOf(runEvents(t, out))
	if code != 1 || len(errs) != 2 {
		t.Fatalf("exit %d, errors %+v", code, errs)
	}
	for i, e := range errs {
		if *e.Job != i || e.Step != "parse" || e.Code != "drive_error" || !strings.Contains(e.Message, "listing the client folders") {
			t.Errorf("error %d: %+v", i, e)
		}
	}
	if n := w.eleven.Calls(); len(n) != 0 {
		t.Errorf("%d TTS calls", len(n))
	}
	if n := w.google.Count("files.list"); n != 1 {
		t.Errorf("%d listings, want 1 (cached)", n)
	}

	// An expired connection: google_reauth at parse, no credits spent.
	w.google.RevokeAll()
	w.google.ExpireAccessTokens()
	code, out, _ = w.h.run("", "run", "--json", "--client", "Acme Media", a)
	if errs := errorsOf(runEvents(t, out)); code != 1 || len(errs) != 1 || errs[0].Code != "google_reauth" || errs[0].Step != "parse" {
		t.Errorf("exit %d, errors %+v", code, errs)
	}
	if n := w.eleven.Calls(); len(n) != 0 {
		t.Errorf("%d TTS calls", len(n))
	}
}

// The client folder is found once per run, even for many scripts.
func TestRunLooksUpTheClientFolderOnce(t *testing.T) {
	w := newWorld(t, nil)
	var files []string
	for i := range 3 {
		files = append(files, w.script(fmt.Sprintf("%d.txt", i), fmt.Sprintf("title: T%d\nvoice: Rachel\n---\nText %d.\n", i, i)))
	}
	if code, out, errOut := w.h.run("", "run", "--json", "--client", "Acme Media", files[0], files[1], files[2]); code != 0 {
		t.Fatalf("exit %d\n%s\n%s", code, out, errOut)
	}
	var lookups int
	for _, r := range w.google.Requests() {
		if r.Op == "files.list" && strings.Contains(r.Query.Get("q"), "properties has") {
			lookups++
		}
	}
	if lookups != 1 {
		t.Errorf("%d client folder lookups, want 1", lookups)
	}
}

// Rule 8: an older top-level <title> folder stays where it is; the run
// that creates <client>/<title> warns that the link is new.
func TestRunWarnsAboutAnOlderTitleFolder(t *testing.T) {
	w := newWorld(t, nil)
	old := w.google.AddItem(googletest.Item{Name: "Ep 5", MimeType: googletest.FolderMimeType, AppCreated: true, Created: time.Now().Add(-24 * time.Hour)})
	file := w.script("ep.txt", "title: Ep 5\nvoice: Rachel\n---\nText.\n")
	code, out, errOut := w.h.run("", "run", "--json", "--client", "Acme Media", file)
	if code != 0 {
		t.Fatalf("exit %d\n%s\n%s", code, out, errOut)
	}
	var warnings []runEvent
	for _, e := range runEvents(t, out) {
		if e.Type == "warning" {
			warnings = append(warnings, e)
		}
	}
	want := `An older folder "Ep 5" exists outside any client; this run uses Acme Media/Ep 5, so the link is new.`
	if len(warnings) != 1 || warnings[0].Message != want || warnings[0].Job == nil || *warnings[0].Job != 0 {
		t.Errorf("warnings %+v", warnings)
	}
	if it, _ := w.google.Item(old); len(w.google.Children(old)) != 0 || !slices.Equal(it.Parents, []string{googletest.RootID}) {
		t.Errorf("the old folder changed: %+v", it)
	}
	// The next run updates <client>/<title> and does not warn again.
	_, out, _ = w.h.run("", "run", "--json", "--client", "Acme Media", file)
	if strings.Contains(out, "An older folder") {
		t.Error("warned again")
	}
}

type clientsResult struct {
	Clients []struct {
		Name string `json:"name"`
		ID   string `json:"id"`
		URL  string `json:"url"`
	} `json:"clients"`
}

func clientsOf(t *testing.T, out string) clientsResult {
	t.Helper()
	var res clientsResult
	evs := rawEvents(t, out)
	i := indexOf(evs, "result")
	if i < 0 {
		t.Fatalf("no result:\n%s", out)
	}
	if err := json.Unmarshal(evs[i].Data, &res); err != nil {
		t.Fatal(err)
	}
	return res
}

// "Done when": clients --json lists only tagged folders under the parent,
// sorted; without Google it gives google_not_connected.
func TestClientsCommand(t *testing.T) {
	h, srv := googleHarness(t)
	h.importedClient(false)
	h.storeToken(srv)
	srv.MaxPageSize = 2 // several pages
	start := time.Now().Add(-time.Hour)
	add := func(name string, parents []string, props map[string]string, trashed bool) string {
		start = start.Add(time.Minute)
		return srv.AddItem(googletest.Item{Name: name, MimeType: googletest.FolderMimeType, AppCreated: true, Parents: parents, Properties: props, Trashed: trashed, Created: start})
	}
	ids := map[string]string{}
	for _, n := range []string{"zeta Corp", "Acme Media", "beta", "Alpha", "Ünïcode Films", "acme media"} {
		ids[n] = add(n, nil, clientProps(), false)
	}
	oldTitle := add("Ep 5", nil, nil, false)                                       // an old title folder
	add("Tagged otherwise", nil, map[string]string{"scriptcast_kind": "x"}, false) // another value
	add("In the trash", nil, clientProps(), true)
	add("Nested", []string{oldTitle}, clientProps(), false)
	srv.AddItem(googletest.Item{Name: "Made by hand", MimeType: googletest.FolderMimeType, Properties: clientProps()}) // invisible to drive.file

	code, out, errOut := h.run("", "clients", "--json")
	if code != 0 {
		t.Fatalf("exit %d\n%s\n%s", code, out, errOut)
	}
	lastDone(t, decodeEvents(t, out), true)
	res := clientsOf(t, out)
	var names []string
	for _, c := range res.Clients {
		names = append(names, c.Name)
		if c.ID != ids[c.Name] || c.URL != "https://drive.google.com/drive/folders/"+c.ID {
			t.Errorf("%+v", c)
		}
	}
	// Sorted ignoring case; of two same-named folders the older comes first.
	if want := []string{"Acme Media", "acme media", "Alpha", "beta", "zeta Corp", "Ünïcode Films"}; !slices.Equal(names, want) {
		t.Errorf("clients %q\nwant    %q", names, want)
	}
	if srv.Count("files.list") < 3 {
		t.Errorf("%d pages read", srv.Count("files.list"))
	}

	// Human output.
	if code, out, _ := h.run("", "clients"); code != 0 || !strings.Contains(out, "Acme Media") || !strings.Contains(out, "6 client folders") {
		t.Errorf("human: exit %d\n%s", code, out)
	}

	// With drive_parent_folder set, only the clients under it.
	parent := add("Scriptcast", nil, nil, false)
	under := add("Under Parent", []string{parent}, clientProps(), false)
	h.updateConfig(func(c *config.Config) { c.DriveParentFolder = parent })
	code, out, _ = h.run("", "clients", "--json")
	if res := clientsOf(t, out); code != 0 || len(res.Clients) != 1 || res.Clients[0].ID != under {
		t.Errorf("under the parent: exit %d %+v", code, res)
	}
	// None: an empty list, not null.
	empty := add("Empty", nil, nil, false)
	h.updateConfig(func(c *config.Config) { c.DriveParentFolder = empty })
	if code, out, _ := h.run("", "clients", "--json"); code != 0 || !strings.Contains(out, `"clients":[]`) {
		t.Errorf("empty: exit %d %s", code, out)
	}

	// Usage.
	if code, _, _ := h.run("", "clients", "extra"); code != 2 {
		t.Errorf("extra argument: exit %d", code)
	}
}

func TestClientsCommandGoogleErrors(t *testing.T) {
	// No OAuth client: exit 2, google_not_connected.
	h, srv := googleHarness(t)
	code, out, _ := h.run("", "clients", "--json")
	if evs := rawEvents(t, out); code != 2 || indexOf(evs, "error") < 0 || evs[indexOf(evs, "error")].Code != "google_not_connected" {
		t.Errorf("no client: exit %d\n%s", code, out)
	}
	// A client but no token: the same, and no request is made.
	h.importedClient(false)
	code, out, _ = h.run("", "clients", "--json")
	evs := rawEvents(t, out)
	if i := indexOf(evs, "error"); code != 2 || i < 0 || evs[i].Code != "google_not_connected" {
		t.Errorf("not connected: exit %d\n%s", code, out)
	}
	if ops := srv.Ops(); len(ops) != 0 {
		t.Errorf("requests %q", ops)
	}

	// Expired connection (refresh token revoked): exit 1, google_reauth.
	tok := h.storeToken(srv)
	srv.RevokeAll()
	srv.ExpireAccessTokens()
	code, out, _ = h.run("", "clients", "--json")
	evs = rawEvents(t, out)
	if i := indexOf(evs, "error"); code != 1 || i < 0 || evs[i].Code != "google_reauth" {
		t.Errorf("expired: exit %d\n%s", code, out)
	}
	noSecrets(t, out, tok.AccessToken, tok.RefreshToken, cliGoogleClientSecret)
}

func TestHelpListsClients(t *testing.T) {
	h := newHarness(t)
	_, out, _ := h.run("", "help")
	if !strings.Contains(out, "scriptcast clients [--json]") || !strings.Contains(out, "scriptcast run --client NAME") {
		t.Errorf("help:\n%s", out)
	}
}

// bugs.txt item 1, the local half: different titles can still save to one
// local MP3 (SafeFileName turns "/" and ":" into "-"), and a Mac's default
// disk ignores case. The later script fails at parse, before any credits.
func TestRunDuplicateLocalMP3(t *testing.T) {
	w := newWorld(t, nil)
	a := w.script("a.txt", "title: Ep 5/1\nvoice: Rachel\n---\nFirst take.\n")
	b := w.script("b.txt", "title: Ep 5:1\nvoice: Rachel\n---\nSecond take.\n")
	code, out, errOut := w.h.run("", "run", "--json", "--client", "Acme Media", a, b)
	if code != 1 {
		t.Fatalf("exit %d\n%s\n%s", code, out, errOut)
	}
	evs := runEvents(t, out)
	errs := errorsOf(evs)
	want := `Another script in this run saves its voiceover to the same local file, "Ep 5-1.mp3", so the later one would replace the earlier one's MP3. Change one title: line, or run them separately.`
	if len(errs) != 1 || *errs[0].Job != 1 || errs[0].Step != "parse" || errs[0].Message != want {
		t.Fatalf("errors %+v", errs)
	}
	if calls := w.eleven.Calls(); len(calls) != 1 || !strings.Contains(calls[0].Text, "First take") {
		t.Errorf("TTS calls %+v", calls)
	}
	if res := results(evs); res[0] == nil || !res[0].OK || res[1] != nil {
		t.Errorf("results %+v", res)
	}

	// Case differs only in the file name: one file on a Mac. A dry run
	// (the apps' Check) catches it, with one path relative and one not.
	w.script("c.txt", "title: Ep/6\nvoice: Rachel\n---\nC.\n")
	d := w.script("d.txt", "title: ep-6\nvoice: Rachel\n---\nD.\n")
	t.Chdir(w.dir)
	code, out, _ = w.h.run("", "run", "--json", "--dry-run", "--client", "Acme Media", "c.txt", d)
	if errs := errorsOf(runEvents(t, out)); code != 1 || len(errs) != 1 || *errs[0].Job != 1 || !strings.Contains(errs[0].Message, `"ep-6.mp3"`) {
		t.Errorf("case: exit %d, errors %+v", code, errs)
	}

	// Scripts in different folders save next to themselves: no clash.
	other := filepath.Join(w.dir, "other")
	if err := os.Mkdir(other, 0o755); err != nil {
		t.Fatal(err)
	}
	e := filepath.Join(other, "e.txt")
	if err := os.WriteFile(e, []byte("title: Ep 5:1\nvoice: Rachel\n---\nE.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := w.h.run("", "run", "--json", "--dry-run", "--client", "Acme Media", a, e); code != 0 {
		t.Errorf("different folders: exit %d\n%s", code, out)
	}
	// Without a local copy there is nothing to clash.
	w.h.updateConfig(func(c *config.Config) { c.SaveLocalCopy = false })
	if code, out, _ := w.h.run("", "run", "--json", "--dry-run", "--client", "Acme Media", a, b); code != 0 {
		t.Errorf("no local copy: exit %d\n%s", code, out)
	}
}

// bugs.txt item 2: a title or file name holding U+0085 (NEXT LINE, from a
// badly converted Windows document) must not split an event in two for a
// reader that splits lines the way Swift's bytes.lines or Python's
// str.splitlines do. Before the fix the script vanished from the apps.
func TestRunNextLineCharacterStaysInOneEvent(t *testing.T) {
	w := newWorld(t, nil)
	file := w.script("Ep\u00855.txt", "title: Ep\u00855 Hindi\nvoice: Rachel\n---\nText.\n")
	missing := filepath.Join(w.dir, "Gone\u0085.txt")
	code, out, errOut := w.h.run("", "run", "--json", "--client", "Acme Media", file, missing)
	if code != 1 {
		t.Fatalf("exit %d\n%s\n%s", code, out, errOut)
	}
	if strings.Contains(out, "\u0085") || strings.Contains(out, " ") || strings.Contains(out, " ") {
		t.Errorf("a raw line separator in the output:\n%q", out)
	}
	var evs []runEvent
	for _, line := range strings.FieldsFunc(out, func(r rune) bool {
		return r == '\n' || r == '\r' || r == '\v' || r == '\f' || r == 0x1c || r == 0x1d || r == 0x1e || r == 0x85 || r == 0x2028 || r == 0x2029
	}) {
		var e runEvent
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("a broken line %q: %v", line, err)
		}
		evs = append(evs, e)
	}
	res := results(evs)
	if res[0] == nil || !res[0].OK || res[0].Title != "Ep\u00855 Hindi" || res[0].File != file {
		t.Errorf("result %+v", res[0])
	}
	if got := stepStates(evs, 0); !slices.Contains(got, "drive:done") {
		t.Errorf("job 0 steps %q", got)
	}
	errs := errorsOf(evs)
	if len(errs) != 1 || *errs[0].Job != 1 || errs[0].Step != "parse" || !strings.Contains(errs[0].Message, "Gone\u0085.txt") {
		t.Errorf("errors %+v", errs)
	}
	if last := evs[len(evs)-1]; last.Type != "done" {
		t.Errorf("last event %+v", last)
	}
}
