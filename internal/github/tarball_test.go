package github

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

type tarEntry struct {
	name, body, link string
	typeflag         byte
}

// serveBytes writes a binary fixture through ServeContent, not ResponseWriter.Write.
func serveBytes(w http.ResponseWriter, r *http.Request, b []byte) {
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(b))
}

func buildTarball(t *testing.T, entries ...tarEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		flag := e.typeflag
		if flag == 0 {
			flag = tar.TypeReg
		}
		hdr := &tar.Header{Name: e.name, Typeflag: flag, Mode: 0o644, Linkname: e.link}
		if flag == tar.TypeReg {
			hdr.Size = int64(len(e.body))
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if flag == tar.TypeReg {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestGitBlobID(t *testing.T) {
	// `printf 'hello\n' | git hash-object --stdin`
	if got, want := gitBlobID([]byte("hello\n")), "ce013625030ba8dba906f756967f9e9ca394464a"; got != want {
		t.Errorf("gitBlobID = %s, want %s", got, want)
	}
}

func TestReadTarballBlobs(t *testing.T) {
	want := map[string]bool{
		gitBlobID([]byte("data")):   true,
		gitBlobID([]byte("target")): true,
		gitBlobID([]byte("other")):  true,
	}
	archive := buildTarball(t,
		tarEntry{name: "o-r-abc", typeflag: tar.TypeDir},
		tarEntry{name: "o-r-abc/a.txt", body: "data"},
		tarEntry{name: "o-r-abc/link", typeflag: tar.TypeSymlink, link: "target"},
		tarEntry{name: "o-r-abc/tampered", body: "not in the tree"},
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/o/r/tarball/abc" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		serveBytes(w, r, archive)
	}))
	defer srv.Close()
	got := NewClient("token", false).WithBaseURL(srv.URL).readTarballBlobs("/repos/o/r", "abc", want)
	if string(got[gitBlobID([]byte("data"))]) != "data" || string(got[gitBlobID([]byte("target"))]) != "target" {
		t.Errorf("regular file and symlink target must be returned by their git ids: %v", got)
	}
	if len(got) != 2 {
		t.Errorf("only blobs whose recomputed id is in the tree may be kept, got %d", len(got))
	}
}

func TestReadTarballBlobsFailuresReturnEmpty(t *testing.T) {
	want := map[string]bool{gitBlobID([]byte("data")): true}
	for name, handler := range map[string]http.HandlerFunc{
		"not found": http.NotFound,
		"not gzip":  func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("plain text")) },
		"truncated": func(w http.ResponseWriter, r *http.Request) {
			serveBytes(w, r, []byte{0x1f, 0x8b, 0x08, 0, 0, 0, 0, 0, 0, 0xff, 0x01})
		},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(handler)
			defer srv.Close()
			if got := NewClient("token", false).WithBaseURL(srv.URL).readTarballBlobs("/repos/o/r", "abc", want); len(got) != 0 {
				t.Errorf("got %v, want empty so callers fall back to per-blob reads", got)
			}
		})
	}
}

// With a tarball the tree is read without one Blobs call per file; a blob the
// archive lacks (export-ignore) still comes through the Blobs API.
func TestTrackedTreeUsesTarball(t *testing.T) {
	dataID, ignoredID := gitBlobID([]byte("data")), gitBlobID([]byte("ignored"))
	archive := buildTarball(t, tarEntry{name: "o-r-head/a.txt", body: "data"})
	blobReads := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body any
		switch r.URL.Path {
		case "/repos/o/r/commits/main":
			body = map[string]any{"sha": "head", "commit": map[string]any{"tree": map[string]any{"sha": "root"}}}
		case "/repos/o/r/git/trees/root":
			body = map[string]any{"sha": "root", "tree": []any{
				map[string]any{"path": "a.txt", "type": "blob", "sha": dataID},
				map[string]any{"path": "b.txt", "type": "blob", "sha": dataID},
				map[string]any{"path": ".hidden", "type": "blob", "sha": ignoredID},
			}}
		case "/repos/o/r/tarball/head":
			serveBytes(w, r, archive)
			return
		case "/repos/o/r/git/blobs/" + ignoredID:
			blobReads++
			body = map[string]any{"sha": ignoredID, "size": 7, "encoding": "base64", "content": base64.StdEncoding.EncodeToString([]byte("ignored"))}
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(body)
	}))
	defer srv.Close()
	_, blobs, err := NewClient("token", false).WithBaseURL(srv.URL).TrackedTree("o", "r", "main")
	if err != nil || len(blobs) != 3 {
		t.Fatalf("TrackedTree = %d blobs, %v", len(blobs), err)
	}
	if blobReads != 1 {
		t.Errorf("blob API reads = %d, want 1 (only the export-ignored file)", blobReads)
	}
}

func TestReadTarballBlobsUnreachableServer(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	c := NewClient("token", false).WithBaseURL(srv.URL)
	srv.Close()
	if got := c.readTarballBlobs("/repos/o/r", "abc", map[string]bool{"x": true}); len(got) != 0 {
		t.Errorf("got %v, want empty when the archive cannot be fetched", got)
	}
}
