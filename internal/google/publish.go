package google

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// PublishRequest is the Drive step for one script.
type PublishRequest struct {
	// Title is the title folder's name, kept raw (Drive allows any characters).
	Title string
	// Client is the client's name, normalised (NormalizeClientName). The
	// title folder goes in the client's folder under Parent.
	Client string
	// ClientFolder, when set, is the client folder EnsureClientFolder already
	// found for Client, so it is not looked up again.
	ClientFolder *ClientFolder
	// Parent is the drive_parent_folder setting; "" is the My Drive root.
	Parent string
	// Files are uploaded into the folder; their FolderID is filled in.
	Files []Upload
	// ShareMode is the share_mode setting. It applies to the title folder
	// only; the client folder is never shared.
	ShareMode   string
	Emails      []string
	HasWhatsApp bool
}

// PublishResult is what the Drive step produced.
type PublishResult struct {
	// ClientFolderID and ClientName are the client folder's ID and actual
	// name (an existing folder keeps its own case).
	ClientFolderID string
	ClientName     string
	FolderID       string // the title folder: the link editors get
	FolderURL      string
	FolderCreated  bool
	Files          []Uploaded
	Sharing        []Grant
	// Warnings are for the user (an older top-level folder for this title).
	Warnings []string
}

// Publish finds or creates the client folder, then the title folder inside
// it, uploads every file (a same-named file gets a new revision) and applies
// the share mode to the title folder. When only sharing fails, the result is
// returned along with the error.
func (d *Drive) Publish(ctx context.Context, req PublishRequest) (*PublishResult, error) {
	if strings.TrimSpace(req.Title) == "" {
		return nil, errors.New("the script has no title, so there is no Drive folder name")
	}
	perms, err := SharePlan(req.ShareMode, req.Emails, req.HasWhatsApp)
	if err != nil {
		return nil, err
	}
	client := req.ClientFolder
	if client == nil {
		if client, err = d.EnsureClientFolder(ctx, req.Client, req.Parent); err != nil {
			return nil, err
		}
	}
	if client.ID == "" {
		return nil, errors.New("the client folder has no ID")
	}
	folder, created, err := d.EnsureFolder(ctx, req.Title, client.ID)
	if err != nil {
		return nil, err
	}
	res := &PublishResult{ClientFolderID: client.ID, ClientName: client.Name, FolderID: folder.ID, FolderURL: FolderURL(folder.ID), FolderCreated: created}
	if created {
		d.logf("Created the Drive folder %s / %s", client.Name, req.Title)
		if w := d.olderTitleFolder(ctx, req.Title, req.Parent, client.Name); w != "" {
			res.Warnings = append(res.Warnings, w)
		}
	} else {
		d.logf("Using the existing Drive folder %s / %s", client.Name, req.Title)
	}
	for _, u := range req.Files {
		u.FolderID = folder.ID
		up, err := d.Upload(ctx, u)
		if err != nil {
			return nil, err
		}
		if up.NewRevision {
			d.logf("Uploaded %s as a new revision", u.Name)
		} else {
			d.logf("Uploaded %s", u.Name)
		}
		res.Files = append(res.Files, *up)
	}
	res.Sharing, err = d.Share(ctx, folder.ID, perms)
	if err != nil {
		return res, err
	}
	return res, nil
}

// olderTitleFolder looks for a folder named title directly under the parent
// that is not a client folder: one made before client folders existed. It
// returns the warning to show, or "". A failed lookup is only logged.
func (d *Drive) olderTitleFolder(ctx context.Context, title, parent, client string) string {
	if parent == "" {
		parent = rootParent
	}
	q := "name = " + QueryString(title) + " and mimeType = " + QueryString(FolderMimeType) +
		" and " + QueryString(parent) + " in parents and trashed = false"
	fs, err := d.search(ctx, q, "looking for an older folder")
	if err != nil {
		if ctx.Err() == nil {
			d.logf("Could not check for an older folder %q: %s", title, err.Error())
		}
		return ""
	}
	for _, f := range fs {
		if !isClientFolder(f) {
			return fmt.Sprintf("An older folder %q exists outside any client; this run uses %s/%s, so the link is new.", title, client, title)
		}
	}
	return ""
}
