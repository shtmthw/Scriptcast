package google

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/shtmthw/scriptcast/internal/events"
)

// Client folders sit directly under the parent (drive_parent_folder, or My
// Drive) and hold one title folder per script:
//
//	<parent>/<client>/<title>/{<title>.mp3, <title>.txt}
//
// A client folder is never shared; the title folder is the link editors get.
// What makes a folder a client folder is the public Drive property
// scriptcast_kind=client (properties, not appProperties, so the tag survives
// a switch to another OAuth client). A folder without it is never a client
// folder, even when its name matches: that covers the top-level title folders
// made before client folders existed, and folders made by hand.

// The Drive property that tags a client folder.
const (
	ClientPropertyKey   = "scriptcast_kind"
	ClientPropertyValue = "client"
)

// MaxClientNameLength is the longest client name, in characters (code points).
const MaxClientNameLength = 100

// ClientNameError is a client name the rules refuse.
type ClientNameError struct{ Message string }

func (e *ClientNameError) Error() string { return e.Message }

// NormalizeClientName returns the client name in the form used everywhere:
// trimmed, with each run of white space (spaces, tabs, no-break and other
// Unicode spaces) turned into one space. It refuses a name that is empty, is
// not UTF-8, holds a control character (line breaks included: U+0085 NEL,
// U+2028 and U+2029 too), or is longer than 100 characters after normalising.
// A tab is the one control character allowed: it counts as white space.
func NormalizeClientName(s string) (string, error) {
	if !utf8.ValidString(s) {
		return "", &ClientNameError{"The client name is not valid UTF-8 text; type it again"}
	}
	for _, r := range s {
		if r != '\t' && (unicode.IsControl(r) || r == '\u2028' || r == '\u2029') {
			return "", &ClientNameError{fmt.Sprintf("The client name contains a line break or another control character (U+%04X); type the name on one line", r)}
		}
	}
	name := strings.Join(strings.FieldsFunc(s, unicode.IsSpace), " ")
	if name == "" {
		return "", &ClientNameError{"The client name is empty; type the client's name, for example Acme Media"}
	}
	if n := utf8.RuneCountInString(name); n > MaxClientNameLength {
		return "", &ClientNameError{fmt.Sprintf("The client name is %d characters long; the limit is %d", n, MaxClientNameLength)}
	}
	return name, nil
}

// clientKey is the form two client names are compared in. It normalises
// white space without refusing anything, so a folder renamed in Drive (to
// "Acme  Media", say) still matches.
func clientKey(name string) string {
	return strings.Join(strings.FieldsFunc(name, unicode.IsSpace), " ")
}

// SameClient reports whether two client names name the same client: equal
// after normalising white space, ignoring case (strings.EqualFold, Unicode
// simple case folding).
//
// The standard library has no Unicode normalisation (NFC), so names that
// differ only in how an accented letter is encoded (é as one code point, or
// e plus a combining accent) do not match.
func SameClient(a, b string) bool {
	return strings.EqualFold(clientKey(a), clientKey(b))
}

// ClientFolder is a client's folder directly under the parent.
type ClientFolder struct {
	ID string
	// Name is the folder's actual name in Drive. When the name typed matched
	// it in a different case, this is the existing name.
	Name    string
	Created bool
}

// URL is the folder's browser link.
func (c *ClientFolder) URL() string { return FolderURL(c.ID) }

// isClientFolder reports whether f carries the client tag.
func isClientFolder(f File) bool {
	return f.Properties[ClientPropertyKey] == ClientPropertyValue
}

func clientQuery(parent string) string {
	if parent == "" {
		parent = rootParent
	}
	return "mimeType = " + QueryString(FolderMimeType) + " and " + QueryString(parent) + " in parents and trashed = false" +
		" and properties has { key=" + QueryString(ClientPropertyKey) + " and value=" + QueryString(ClientPropertyValue) + " }"
}

// ListClientFolders returns every client folder directly in parent ("" is
// the My Drive root), not in the trash, oldest first, reading every page.
func (d *Drive) ListClientFolders(ctx context.Context, parent string) ([]File, error) {
	fs, err := d.searchAll(ctx, clientQuery(parent), "listing the client folders")
	if err != nil {
		return nil, err
	}
	// The query asks Drive for the tag; checking it again costs nothing.
	out := fs[:0]
	for _, f := range fs {
		if isClientFolder(f) && f.MimeType == FolderMimeType {
			out = append(out, f)
		}
	}
	return out, nil
}

// EnsureClientFolder finds the client folder for name (already normalised
// with NormalizeClientName) directly in parent, or creates it with the
// client tag. Names match ignoring case and white space (SameClient). With
// several matches the oldest is used, with a warning.
func (d *Drive) EnsureClientFolder(ctx context.Context, name, parent string) (*ClientFolder, error) {
	norm, err := NormalizeClientName(name)
	if err != nil {
		return nil, err
	}
	fs, err := d.ListClientFolders(ctx, parent)
	if err != nil {
		return nil, err
	}
	var matches []File
	for _, f := range fs {
		if SameClient(f.Name, norm) {
			matches = append(matches, f)
		}
	}
	if len(matches) > 0 {
		f := matches[0] // the listing is oldest first
		if len(matches) > 1 {
			d.warnf("Drive has %d client folders named %q (ignoring case); using the oldest, created %s. Merge or rename the others in Drive", len(matches), norm, f.CreatedTime)
		}
		if f.Name != norm {
			d.logf("Using the existing client folder %q for %q", f.Name, norm)
		} else {
			d.logf("Using the client folder %q", f.Name)
		}
		return &ClientFolder{ID: f.ID, Name: f.Name}, nil
	}

	props := map[string]string{ClientPropertyKey: ClientPropertyValue}
	retries := max(d.MaxRetries, 0)
	for attempt := 1; ; attempt++ {
		f, err := d.createFolder(ctx, norm, parent, props)
		if err == nil {
			d.logf("Created the client folder %q", norm)
			return &ClientFolder{ID: f.ID, Name: f.Name, Created: true}, nil
		}
		if !isTransient(err) || attempt > retries || ctx.Err() != nil {
			return nil, err
		}
		wait := backoff("", attempt, d.now())
		d.logf("Creating the client folder failed (%s); checking whether it exists, then trying again in %s", err.Error(), wait)
		if err := d.sleepCtx(ctx, wait); err != nil {
			return nil, err
		}
		if fs, ferr := d.ListClientFolders(ctx, parent); ferr == nil {
			for _, f := range fs {
				if SameClient(f.Name, norm) {
					d.logf("Created the client folder %q", f.Name)
					return &ClientFolder{ID: f.ID, Name: f.Name, Created: true}, nil
				}
			}
		}
	}
}

// listPageSize is the files.list page size for listings read to the end.
const listPageSize = 100

// searchAll runs a files.list query and reads every page (nextPageToken),
// oldest first. It stops after 100 pages or a repeated token.
func (d *Drive) searchAll(ctx context.Context, q, op string) ([]File, error) {
	var out []File
	token := ""
	for range 100 {
		v := url.Values{
			"q":                         {q},
			"fields":                    {"nextPageToken,files(" + fileFields + ")"},
			"orderBy":                   {"createdTime"},
			"pageSize":                  {fmt.Sprint(listPageSize)},
			"supportsAllDrives":         {"true"},
			"includeItemsFromAllDrives": {"true"},
		}
		if token != "" {
			v.Set("pageToken", token)
		}
		rep, err := d.do(ctx, call{method: http.MethodGet, url: d.apiURL("/files", v), op: op, idempotent: true})
		if err != nil {
			return nil, err
		}
		var l struct {
			Files         []File `json:"files"`
			NextPageToken string `json:"nextPageToken"`
		}
		if err := decode(rep, op, &l); err != nil {
			return nil, err
		}
		out = append(out, l.Files...)
		if l.NextPageToken == "" {
			return out, nil
		}
		if l.NextPageToken == token {
			d.logf("Google Drive repeated a page token while %s; stopping after %d items", op, len(out))
			return out, nil
		}
		token = l.NextPageToken
	}
	d.logf("Stopped %s after 100 pages (%d items)", op, len(out))
	return out, nil
}

// createFolder makes a folder in parent with the given public properties.
func (d *Drive) createFolder(ctx context.Context, name, parent string, props map[string]string) (*File, error) {
	const op = "creating the folder"
	meta := map[string]any{"name": name, "mimeType": FolderMimeType}
	if parent != "" {
		meta["parents"] = []string{parent}
	}
	if len(props) > 0 {
		meta["properties"] = props
	}
	body, _ := json.Marshal(meta)
	v := url.Values{"fields": {fileFields}, "supportsAllDrives": {"true"}}
	rep, err := d.do(ctx, call{method: http.MethodPost, url: d.apiURL("/files", v), body: body, contentType: "application/json; charset=UTF-8", op: op})
	if err != nil {
		var a *APIError
		if parent != "" && errors.As(err, &a) && a.HTTPStatus == http.StatusNotFound {
			return nil, &Error{Code: events.CodeDriveError, Err: err, Message: "The Drive parent folder (setting drive_parent_folder) was not found, or Scriptcast cannot see it: " +
				"with drive.file access Scriptcast sees only folders it created. Clear drive_parent_folder or turn on full Drive access"}
		}
		return nil, err
	}
	var f File
	if err := decode(rep, op, &f); err != nil {
		return nil, err
	}
	if f.ID == "" {
		return nil, &Error{Code: events.CodeDriveError, Message: "Google Drive created the folder but sent no ID"}
	}
	return &f, nil
}
