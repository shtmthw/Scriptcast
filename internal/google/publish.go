package google

import (
	"context"
	"errors"
	"strings"
)

// PublishRequest is the Drive step for one script.
type PublishRequest struct {
	// Title is the folder name, kept raw (Drive allows any characters).
	Title string
	// Parent is the drive_parent_folder setting; "" is the My Drive root.
	Parent string
	// Files are uploaded into the folder; their FolderID is filled in.
	Files []Upload
	// ShareMode is the share_mode setting.
	ShareMode   string
	Emails      []string
	HasWhatsApp bool
}

// PublishResult is what the Drive step produced.
type PublishResult struct {
	FolderID      string
	FolderURL     string
	FolderCreated bool
	Files         []Uploaded
	Sharing       []Grant
}

// Publish finds or creates the title's folder, uploads every file (a
// same-named file gets a new revision) and applies the share mode. When
// only sharing fails, the result is returned along with the error.
func (d *Drive) Publish(ctx context.Context, req PublishRequest) (*PublishResult, error) {
	if strings.TrimSpace(req.Title) == "" {
		return nil, errors.New("the script has no title, so there is no Drive folder name")
	}
	perms, err := SharePlan(req.ShareMode, req.Emails, req.HasWhatsApp)
	if err != nil {
		return nil, err
	}
	folder, created, err := d.EnsureFolder(ctx, req.Title, req.Parent)
	if err != nil {
		return nil, err
	}
	if created {
		d.logf("Created the Drive folder %q", req.Title)
	} else {
		d.logf("Using the existing Drive folder %q", req.Title)
	}
	res := &PublishResult{FolderID: folder.ID, FolderURL: FolderURL(folder.ID), FolderCreated: created}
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
