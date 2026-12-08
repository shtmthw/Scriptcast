package google

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"

	"github.com/shtmthw/scriptcast/internal/events"
)

// Upload is one file to put in a Drive folder.
type Upload struct {
	FolderID string
	Name     string
	MimeType string
	Content  io.ReaderAt
	Size     int64
	// Progress, when set, receives the bytes Drive has confirmed.
	Progress func(sent, total int64)
}

// Uploaded is a finished upload.
type Uploaded struct {
	File
	// NewRevision is true when a file of that name was already in the
	// folder and this upload added a revision to it.
	NewRevision bool
}

// errSessionGone means Drive forgot the upload session (404 or 410): the
// upload starts again from byte 0 in a new session.
var errSessionGone = errors.New("upload session expired")

// maxRestarts bounds new sessions after errSessionGone.
const maxRestarts = 2

// Upload sends u with a resumable upload. If a file named u.Name is already
// in the folder, its content gets a new revision (files.update) instead of
// a second file. An interrupted chunk is resumed from the byte Drive
// confirms, and Drive's MD5 of the result is checked.
func (d *Drive) Upload(ctx context.Context, u Upload) (*Uploaded, error) {
	if u.Size < 0 || u.Content == nil {
		return nil, errors.New("nothing to upload")
	}
	sum, err := md5Of(u.Content, u.Size)
	if err != nil {
		return nil, fmt.Errorf("cannot read %s: %w", u.Name, err)
	}
	existing, err := d.FindFile(ctx, u.FolderID, u.Name)
	if err != nil {
		return nil, err
	}
	for restarts := 0; ; restarts++ {
		session, err := d.startUpload(ctx, u, existing)
		if err != nil {
			return nil, err
		}
		f, err := d.sendData(ctx, session, u)
		if errors.Is(err, errSessionGone) && restarts < maxRestarts {
			d.logf("Google Drive forgot the upload of %s; starting it again", u.Name)
			continue
		}
		if errors.Is(err, errSessionGone) {
			return nil, &Error{Code: events.CodeDriveError, Message: fmt.Sprintf("Google Drive kept losing the upload of %s; try again later", u.Name)}
		}
		if err != nil {
			return nil, err
		}
		if f.MD5 != "" && f.MD5 != sum {
			return nil, &Error{Code: events.CodeDriveError, Message: fmt.Sprintf("Google Drive stored a different copy of %s (checksum mismatch); run it again", u.Name)}
		}
		return &Uploaded{File: *f, NewRevision: existing != nil}, nil
	}
}

func md5Of(r io.ReaderAt, size int64) (string, error) {
	h := md5.New()
	if _, err := io.Copy(h, io.NewSectionReader(r, 0, size)); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// startUpload opens a resumable session: POST for a new file, PATCH for a
// new revision of existing. Opening a session creates nothing in Drive, so
// it is retried like a read.
func (d *Drive) startUpload(ctx context.Context, u Upload, existing *File) (string, error) {
	v := url.Values{"uploadType": {"resumable"}, "supportsAllDrives": {"true"}, "fields": {fileFields}}
	c := call{
		header:     http.Header{"X-Upload-Content-Length": {strconv.FormatInt(u.Size, 10)}},
		op:         "starting the upload of " + u.Name,
		idempotent: true,
	}
	if u.MimeType != "" {
		c.header.Set("X-Upload-Content-Type", u.MimeType)
	}
	if existing != nil {
		c.method = http.MethodPatch
		c.url = d.Endpoints.Upload + "/files/" + url.PathEscape(existing.ID) + "?" + v.Encode()
	} else {
		meta := map[string]any{"name": u.Name, "parents": []string{u.FolderID}}
		if u.MimeType != "" {
			meta["mimeType"] = u.MimeType
		}
		c.body, _ = json.Marshal(meta)
		c.contentType = "application/json; charset=UTF-8"
		c.method = http.MethodPost
		c.url = d.Endpoints.Upload + "/files?" + v.Encode()
	}
	rep, err := d.do(ctx, c)
	if err != nil {
		return "", err
	}
	loc := rep.header.Get("Location")
	if loc == "" {
		return "", &Error{Code: events.CodeDriveError, Message: "Google Drive started the upload of " + u.Name + " without an upload address"}
	}
	// The access token goes to this address, so it must be Google's upload host.
	if !sameOrigin(loc, d.Endpoints.Upload) {
		return "", &Error{Code: events.CodeDriveError, Message: "Google Drive gave an upload address on another host; Scriptcast did not use it"}
	}
	return loc, nil
}

var rangeRE = regexp.MustCompile(`^bytes=0-(\d+)$`)

// nextByte reads a 308 answer's Range header: "bytes=0-42" means bytes 0
// to 42 arrived, so 43 is next. No header means nothing arrived.
func nextByte(h string, size int64) (int64, error) {
	if h == "" {
		return 0, nil
	}
	m := rangeRE.FindStringSubmatch(h)
	if m == nil {
		return 0, fmt.Errorf("unreadable Range %q", h)
	}
	end, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil || end+1 > size {
		return 0, fmt.Errorf("Range %q is beyond the %d-byte file", h, size)
	}
	return end + 1, nil
}

// sendData PUTs the content in chunks to the session. 308 means "Resume
// Incomplete": it carries no Location and is never a redirect; its Range
// header says where to go on. After a network failure, 5xx or rate limit,
// it asks Drive for the status (Content-Range: bytes */size) and resumes
// from there.
func (d *Drive) sendData(ctx context.Context, session string, u Upload) (*File, error) {
	op := "uploading " + u.Name
	size := u.Size
	chunk := d.chunkSize()
	buf := make([]byte, min(chunk, size))
	retries := max(d.MaxRetries, 0)
	var offset int64
	failures := 0
	refreshed := false
	query := false // the next request asks for the status instead of sending data
	var lastErr error
	for {
		tok, err := d.Auth.AccessToken(ctx)
		if err != nil {
			return nil, err
		}
		d.red.add(tok)
		var rep *reply
		if query {
			rep, err = d.uploadPut(ctx, session, tok, nil, fmt.Sprintf("bytes */%d", size))
		} else {
			n := min(chunk, size-offset)
			b := buf[:n]
			if _, rerr := u.Content.ReadAt(b, offset); rerr != nil && !(errors.Is(rerr, io.EOF) && n == 0) {
				return nil, fmt.Errorf("cannot read %s: %w", u.Name, rerr)
			}
			cr := fmt.Sprintf("bytes %d-%d/%d", offset, offset+n-1, size)
			if size == 0 {
				cr = "bytes */0"
			}
			rep, err = d.uploadPut(ctx, session, tok, b, cr)
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		wasQuery := query
		query = false
		switch {
		case err != nil:
			lastErr = &Error{Code: events.CodeDriveError, Message: fmt.Sprintf("The upload of %s kept failing (%s); check the internet connection", u.Name, err.Error()), Err: err}
		case rep.status == http.StatusOK || rep.status == http.StatusCreated:
			var f File
			if err := decode(rep, op, &f); err != nil {
				return nil, err
			}
			if u.Progress != nil {
				u.Progress(size, size)
			}
			return &f, nil
		case rep.status == http.StatusPermanentRedirect:
			next, perr := nextByte(rep.header.Get("Range"), size)
			if perr != nil {
				return nil, &Error{Code: events.CodeDriveError, Message: fmt.Sprintf("Google Drive sent an unreadable upload status for %s (%v)", u.Name, perr)}
			}
			if next > offset {
				failures = 0
				if u.Progress != nil {
					u.Progress(next, size)
				}
			} else if !wasQuery {
				// Data went out and nothing was confirmed.
				failures++
				if failures > retries {
					return nil, &Error{Code: events.CodeDriveError, Message: fmt.Sprintf("Google Drive did not accept the data for %s; try again later", u.Name)}
				}
			}
			offset = next
			if offset >= size && size > 0 {
				query = true // all bytes arrived; ask for the finished file
			}
			continue
		case rep.status == http.StatusNotFound || rep.status == http.StatusGone:
			return nil, errSessionGone
		case rep.status == http.StatusUnauthorized && !refreshed:
			refreshed = true
			if _, err := d.Auth.Refresh(ctx); err != nil {
				return nil, err
			}
			query = true
			continue
		default:
			apiErr := d.apiError(rep, op, failures+1)
			if !(apiErr.rateLimited() || rep.status >= 500) {
				return nil, apiErr
			}
			lastErr = apiErr
		}
		failures++
		if failures > retries {
			return nil, lastErr
		}
		retryAfter := ""
		if rep != nil {
			retryAfter = rep.header.Get("Retry-After")
		}
		wait := backoff(retryAfter, failures, d.now())
		d.logf("The upload of %s was interrupted (%s); resuming in %s (attempt %d of %d)", u.Name, lastErr.Error(), wait, failures+1, retries+1)
		if err := d.sleepCtx(ctx, wait); err != nil {
			return nil, err
		}
		query = true
	}
}

// uploadPut makes one PUT to the session URI, with no retry of its own.
func (d *Drive) uploadPut(ctx context.Context, session, tok string, data []byte, contentRange string) (*reply, error) {
	if data == nil {
		data = []byte{}
	}
	return d.once(ctx, call{method: http.MethodPut, url: session, body: data, header: http.Header{"Content-Range": {contentRange}}, timeout: chunkTimeout}, tok)
}
