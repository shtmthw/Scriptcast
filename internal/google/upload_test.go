package google

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/shtmthw/scriptcast/internal/google/googletest"
)

// payload returns n bytes of a repeating pattern that shows misplaced data.
func payload(n int, seed byte) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i*7) + seed
	}
	return b
}

func uploadOne(t *testing.T, d *Drive, folderID, name string, data []byte) (*Uploaded, []int64) {
	t.Helper()
	var progress []int64
	up, err := d.Upload(context.Background(), Upload{
		FolderID: folderID, Name: name, MimeType: "audio/mpeg", Content: bytes.NewReader(data), Size: int64(len(data)),
		Progress: func(sent, total int64) {
			if total != int64(len(data)) {
				t.Errorf("progress total %d", total)
			}
			progress = append(progress, sent)
		},
	})
	if err != nil {
		t.Fatalf("upload %s: %v", name, err)
	}
	return up, progress
}

func headData(t *testing.T, srv *googletest.Server, id string) []byte {
	t.Helper()
	it, ok := srv.Item(id)
	if !ok || len(it.Revisions) == 0 {
		t.Fatalf("no file %s", id)
	}
	return it.Revisions[len(it.Revisions)-1].Data
}

func folderFor(t *testing.T, d *Drive) string {
	t.Helper()
	f, _, err := d.EnsureFolder(context.Background(), "Uploads", "")
	if err != nil {
		t.Fatal(err)
	}
	return f.ID
}

func TestUploadResumableInChunks(t *testing.T) {
	d, srv, _ := newDrive(t, ScopeDriveFile)
	d.ChunkSize = 256 << 10
	folder := folderFor(t, d)
	data := payload(4*(256<<10)+1000, 1) // four full chunks and a short last one
	up, progress := uploadOne(t, d, folder, "Ep.mp3", data)
	if up.NewRevision || up.Name != "Ep.mp3" || up.MD5 == "" {
		t.Errorf("uploaded = %+v", up)
	}
	if !bytes.Equal(headData(t, srv, up.ID), data) {
		t.Fatal("stored content differs")
	}
	if srv.Count("upload.init") != 1 || srv.Count("upload.put") != 5 || srv.Count("upload.status") != 0 {
		t.Errorf("ops = %v", srv.Ops())
	}
	for i := 1; i < len(progress); i++ {
		if progress[i] <= progress[i-1] {
			t.Errorf("progress not increasing: %v", progress)
		}
	}
	if progress[len(progress)-1] != int64(len(data)) {
		t.Errorf("progress = %v", progress)
	}
	it, _ := srv.Item(up.ID)
	if it.MimeType != "audio/mpeg" || it.Parents[0] != folder {
		t.Errorf("item = %+v", it)
	}
}

func TestUploadSmallFileInOneRequest(t *testing.T) {
	d, srv, _ := newDrive(t, ScopeDriveFile)
	folder := folderFor(t, d)
	data := []byte("title: x\n---\nThe script.\n")
	up, _ := uploadOne(t, d, folder, "Ep.txt", data)
	if !bytes.Equal(headData(t, srv, up.ID), data) || srv.Count("upload.put") != 1 {
		t.Errorf("ops = %v", srv.Ops())
	}
}

func TestUploadResumesAfterInterruption(t *testing.T) {
	for name, in := range map[string]googletest.Interrupt{
		"connection dropped mid-chunk":     {Keep: 100_000, Drop: true},
		"503 after part of a chunk":        {Keep: 70_000, Status: 503},
		"connection dropped, nothing kept": {Drop: true},
		"429 rate limit":                   {Status: 429},
	} {
		t.Run(name, func(t *testing.T) {
			d, srv, sl := newDrive(t, ScopeDriveFile)
			d.ChunkSize = 256 << 10
			folder := folderFor(t, d)
			data := payload(3*(256<<10)+5, 2)
			srv.InterruptPut(2, in)
			up, _ := uploadOne(t, d, folder, "Ep.mp3", data)
			if !bytes.Equal(headData(t, srv, up.ID), data) {
				t.Fatal("stored content differs after the resume")
			}
			if srv.Count("upload.init") != 1 {
				t.Errorf("the upload restarted instead of resuming: %v", srv.Ops())
			}
			if srv.Count("upload.status") != 1 || len(sl.all()) != 1 {
				t.Errorf("status queries %d, sleeps %v; ops %v", srv.Count("upload.status"), sl.all(), srv.Ops())
			}
			if n := len(srv.Children(folder)); n != 1 {
				t.Errorf("%d files in the folder", n)
			}
		})
	}
}

func TestUploadRestartsExpiredSession(t *testing.T) {
	d, srv, _ := newDrive(t, ScopeDriveFile)
	d.ChunkSize = 256 << 10
	folder := folderFor(t, d)
	data := payload(2*(256<<10)+9, 3)
	srv.InterruptPut(2, googletest.Interrupt{Keep: 1000, Expire: true})
	up, _ := uploadOne(t, d, folder, "Ep.mp3", data)
	if !bytes.Equal(headData(t, srv, up.ID), data) {
		t.Fatal("stored content differs after the restart")
	}
	if srv.Count("upload.init") != 2 || len(srv.Children(folder)) != 1 {
		t.Errorf("ops = %v", srv.Ops())
	}
}

func TestUpload308IsNotARedirect(t *testing.T) {
	var hits atomic.Int32
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer elsewhere.Close()
	d, srv, _ := newDrive(t, ScopeDriveFile)
	d.ChunkSize = 256 << 10
	// The real Drive sends no Location with 308; even if it did, it must not be followed.
	srv.Location308 = elsewhere.URL + "/somewhere"
	folder := folderFor(t, d)
	data := payload(2*(256<<10)+1, 4)
	srv.InterruptPut(1, googletest.Interrupt{Keep: 10, Status: 503})
	up, _ := uploadOne(t, d, folder, "Ep.mp3", data)
	if !bytes.Equal(headData(t, srv, up.ID), data) {
		t.Fatal("content differs")
	}
	if hits.Load() != 0 {
		t.Errorf("the client followed a 308 Location %d times", hits.Load())
	}
}

func TestSameNamedFileGetsNewRevision(t *testing.T) {
	d, srv, _ := newDrive(t, ScopeDriveFile)
	folder := folderFor(t, d)
	v1, v2 := payload(5000, 5), payload(6000, 6)
	first, _ := uploadOne(t, d, folder, "Ep.mp3", v1)
	second, _ := uploadOne(t, d, folder, "Ep.mp3", v2)
	if first.NewRevision || !second.NewRevision || second.ID != first.ID {
		t.Fatalf("first %+v second %+v", first, second)
	}
	kids := srv.Children(folder)
	if len(kids) != 1 || len(kids[0].Revisions) != 2 {
		t.Fatalf("folder holds %d files; revisions %d", len(kids), len(kids[0].Revisions))
	}
	if !bytes.Equal(kids[0].Revisions[0].Data, v1) || !bytes.Equal(kids[0].Revisions[1].Data, v2) {
		t.Error("revision contents are wrong")
	}
	var methods []string
	for _, r := range srv.Requests() {
		if r.Op == "upload.init" {
			methods = append(methods, r.Method)
		}
	}
	if len(methods) != 2 || methods[0] != http.MethodPost || methods[1] != http.MethodPatch {
		t.Errorf("initiation methods = %v, want POST then PATCH", methods)
	}
	revs, err := d.Revisions(context.Background(), first.ID)
	if err != nil || len(revs) != 2 || revs[1].ID != second.HeadRevisionID {
		t.Errorf("revisions = %+v, %v", revs, err)
	}
	// A file in another folder, or a folder of that name, is not reused.
	other, _, _ := d.EnsureFolder(context.Background(), "Other", "")
	elsewhere, _ := uploadOne(t, d, other.ID, "Ep.mp3", v1)
	if elsewhere.NewRevision || elsewhere.ID == first.ID {
		t.Error("a file in another folder was updated")
	}
}

func TestUploadChecksChecksum(t *testing.T) {
	d, _, _ := newDrive(t, ScopeDriveFile)
	folder := folderFor(t, d)
	// Content that changes between the checksum and the upload stands in
	// for Drive storing something else.
	r := &flipReader{data: payload(1000, 7)}
	_, err := d.Upload(context.Background(), Upload{FolderID: folder, Name: "x.mp3", Content: r, Size: 1000})
	if err == nil || ErrorCode(err) != "drive_error" {
		t.Errorf("err = %v", err)
	}
}

type flipReader struct {
	data  []byte
	reads atomic.Int32
}

func (f *flipReader) ReadAt(p []byte, off int64) (int, error) {
	n := copy(p, f.data[off:])
	if f.reads.Add(1) > 1 && n > 0 {
		p[0] ^= 0xff
	}
	return n, nil
}
