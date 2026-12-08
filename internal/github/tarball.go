package github

import (
	"archive/tar"
	"compress/gzip"
	// nosemgrep: go.lang.security.audit.crypto.use_of_weak_crypto.use-of-sha1, go.lang.security.audit.crypto.blocklist-sha1
	"crypto/sha1" // #nosec G505 -- git object ids are SHA-1 by definition; used for identity, not security
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

const (
	// maxTarballBytes caps the unpacked bytes held from one archive; a larger
	// repo falls back to per-blob reads rather than exhausting memory.
	maxTarballBytes = 256 << 20
	// tarballTimeout covers the whole download; the default client timeout is
	// sized for JSON calls, not repository archives.
	tarballTimeout = 5 * time.Minute
)

// readTarballBlobs downloads the archive of one commit and returns the file
// contents whose git blob id is in want, keyed by that id. One request
// replaces a Git Blobs call per file; the archive is served from the
// codeload host, which does not draw down the REST core quota.
//
// Identity is preserved: an entry is kept only when its recomputed git blob
// id equals the id the pinned tree listed, so a moved ref or a tampered
// archive cannot slip content in. Anything absent, mismatched, oversized, or
// excluded by export-ignore is simply missing from the result and the caller
// reads it through the Blobs API. Any failure returns an empty map.
func (c *Client) readTarballBlobs(base, commit string, want map[string]bool) map[string][]byte {
	got := map[string][]byte{}
	long := *c
	long.Verbose = false
	long.client = &http.Client{Timeout: tarballTimeout, Transport: c.client.Transport}
	resp, err := long.get(base + "/tarball/" + url.PathEscape(commit))
	if err != nil {
		return got
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return got
	}
	gz, err := gzip.NewReader(resp.Body)
	if err != nil {
		return got
	}
	defer func() { _ = gz.Close() }()
	tr := tar.NewReader(gz)
	total := 0
	for {
		hdr, err := tr.Next()
		if err != nil {
			if !errors.Is(err, io.EOF) {
				return map[string][]byte{}
			}
			return got
		}
		var data []byte
		switch hdr.Typeflag {
		case tar.TypeReg:
			if hdr.Size > maxTarballBytes-int64(total) {
				return map[string][]byte{}
			}
			data, err = io.ReadAll(io.LimitReader(tr, hdr.Size))
			if err != nil {
				return map[string][]byte{}
			}
		case tar.TypeSymlink:
			data = []byte(hdr.Linkname) // a git symlink blob is its target path
		default:
			continue
		}
		id := gitBlobID(data)
		if want[id] {
			if _, dup := got[id]; !dup {
				got[id] = data
				total += len(data)
			}
		}
	}
}

// gitBlobID is the object id git assigns to a blob with this content.
func gitBlobID(data []byte) string {
	// nosemgrep: go.lang.security.audit.crypto.use_of_weak_crypto.use-of-sha1
	h := sha1.New() // #nosec G401 -- git object id, not a security primitive
	_, _ = fmt.Fprintf(h, "blob %d\x00", len(data))
	_, _ = h.Write(data)
	return hex.EncodeToString(h.Sum(nil))
}
