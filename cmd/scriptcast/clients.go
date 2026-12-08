package main

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/shtmthw/scriptcast/internal/events"
	"github.com/shtmthw/scriptcast/internal/google"
)

const clientsUsage = "scriptcast clients [--json]"

// clientData is one client folder in `clients --json`.
type clientData struct {
	Name string `json:"name"`
	ID   string `json:"id"`
	URL  string `json:"url"`
}

type clientsData struct {
	Clients []clientData `json:"clients"`
}

// cmdClients lists the client folders under the Drive parent (the apps'
// suggestions for the Client field), sorted by name ignoring case.
func cmdClients(ctx context.Context, a *app, args []string) int {
	fs := newFlagSet("clients")
	jsonOut := jsonFlag(fs)
	pos, err := parseArgs(fs, args)
	ev := events.New(a.stdout, a.stderr, *jsonOut || (err != nil && hasJSONFlag(args)))
	if err != nil {
		return flagError(a, ev, clientsUsage, err)
	}
	if len(pos) > 0 {
		return usageError(ev, "clients takes no arguments\nUsage: "+clientsUsage)
	}
	cfg, _, err := loadConfig(a, ev)
	if err != nil {
		return usageError(ev, err.Error())
	}
	store, err := a.openSecrets(ctx)
	if err != nil {
		return failure(ev, "cannot open the secrets store: "+err.Error())
	}
	if store.Warning != "" {
		ev.Warn(store.Warning + ". " + store.Detail)
	}
	connect, code := googleConnector(ctx, ev, store, cfg)
	if connect == nil {
		return code
	}
	d, err := connect(ctx)
	if err != nil {
		return googleFailure(ctx, ev, err)
	}
	folders, err := d.ListClientFolders(ctx, cfg.DriveParentFolder)
	if err != nil {
		return googleFailure(ctx, ev, err)
	}
	// Oldest first from Drive; a stable sort keeps the oldest of two
	// same-named folders (the one a run uses) first.
	sort.SliceStable(folders, func(i, j int) bool {
		return strings.ToLower(folders[i].Name) < strings.ToLower(folders[j].Name)
	})
	data := clientsData{Clients: []clientData{}}
	for _, f := range folders {
		data.Clients = append(data.Clients, clientData{Name: f.Name, ID: f.ID, URL: google.FolderURL(f.ID)})
	}
	ev.Result(data, func(w io.Writer) {
		for _, c := range data.Clients {
			fmt.Fprintf(w, "%-40s %s\n", c.Name, c.URL)
		}
		n := len(data.Clients)
		fmt.Fprintf(w, "%d client folder%s\n", n, map[bool]string{true: "", false: "s"}[n == 1])
	})
	ev.Done(true)
	return exitOK
}
