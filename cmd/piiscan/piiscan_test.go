package piiscan

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"testing/fstest"
)

func id() string { return "42" + "4242424242" }

// tree materializes files in the current directory. CopyFS creates the
// directories, so the tests never pick permission bits themselves.
func tree(t *testing.T, files map[string]string) {
	t.Helper()
	fsys := fstest.MapFS{}
	for name, body := range files {
		fsys[name] = &fstest.MapFile{Data: []byte(body)}
	}
	if err := os.CopyFS(".", fsys); err != nil {
		t.Fatal(err)
	}
}

func scan(t *testing.T, paths ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := run(paths, &out)
	return out.String(), err
}

func TestScanWalksDirectoriesAndSkipsGit(t *testing.T) {
	t.Chdir(t.TempDir())
	tree(t, map[string]string{"clean.txt": "nothing\n", "pkg/bad.go": "x := \"" + id() + "\"\n", ".git/objects/blob": id()})
	out, err := scan(t)
	if !errors.Is(err, ErrFindings) || !strings.Contains(out, `"pkg/bad.go":1: account-id`) || strings.Contains(out, id()) {
		t.Errorf("walk = %q, %v; want a safe finding for pkg/bad.go", out, err)
	}
	if strings.Contains(out, ".git") {
		t.Errorf(".git must be skipped: %q", out)
	}
}

func TestScanNamedPathsAndSymlinks(t *testing.T) {
	t.Chdir(t.TempDir())
	tree(t, map[string]string{"ok.txt": "fine\n", "bad.txt": id()})
	if err := os.Symlink("bad.txt", "link.txt"); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	if out, err := scan(t, "ok.txt", "link.txt"); err != nil || !strings.Contains(out, "1 file(s) clean") {
		t.Errorf("a symlink is not followed: %q, %v", out, err)
	}
	if _, err := scan(t, "bad.txt"); !errors.Is(err, ErrFindings) {
		t.Errorf("a named file with a finding must fail, got %v", err)
	}
}

func TestScanCleansAndDedupesRoots(t *testing.T) {
	t.Chdir(t.TempDir())
	tree(t, map[string]string{"docs/guide.md": id(), ".github/pii-allowlist.txt": "path: docs/**\n"})
	out, err := scan(t, "./docs/guide.md", "docs", ".")
	if err != nil {
		t.Fatalf("a root spelled ./docs/guide.md must match the docs/** exemption like CI: %v\n%s", err, out)
	}
	if !strings.Contains(out, "waved 1 file(s)") {
		t.Errorf("overlapping roots must scan each file once: %q", out)
	}
}

func TestScanHonorsAllowlistLikeCI(t *testing.T) {
	t.Chdir(t.TempDir())
	tree(t, map[string]string{"pkg/scan_test.go": "x := \"" + id() + "\"\n", ".github/pii-allowlist.txt": "path: **/*_test.go\n"})
	out, err := scan(t)
	if err != nil || !strings.Contains(out, `path exemption "**/*_test.go" waved 1 file(s)`) {
		t.Errorf("a reviewed path exemption must pass and be summarized: %q, %v", out, err)
	}
}

func TestScanFailuresAreNotPasses(t *testing.T) {
	t.Chdir(t.TempDir())
	if _, err := scan(t, "missing.txt"); err == nil || !strings.Contains(err.Error(), "cannot read") {
		t.Errorf("an unreadable path must fail, got %v", err)
	}
	tree(t, map[string]string{".github/pii-allowlist.txt": "not-an-id\n"})
	if _, err := scan(t, "."); err == nil || !strings.Contains(err.Error(), "invalid policy") {
		t.Errorf("a malformed allowlist must fail closed, got %v", err)
	}
}

func TestScanUnreadableAllowlistFailsClosed(t *testing.T) {
	t.Chdir(t.TempDir())
	// A directory where the allowlist file belongs cannot be read as one.
	tree(t, map[string]string{".github/pii-allowlist.txt/x": ""})
	if _, err := scan(t, "."); err == nil || !strings.Contains(err.Error(), "cannot read .github/pii-allowlist.txt") {
		t.Errorf("an unreadable allowlist must fail closed, got %v", err)
	}
}

func TestNewCmdRunsScan(t *testing.T) {
	t.Chdir(t.TempDir())
	tree(t, map[string]string{"a.txt": "fine\n"})
	cmd := NewCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"a.txt"})
	if err := cmd.Execute(); err != nil || !strings.Contains(out.String(), "1 file(s) clean") {
		t.Errorf("Execute = %v, %q", err, out.String())
	}
}

func TestManifestScansStagedBlobsAndPolicy(t *testing.T) {
	t.Chdir(t.TempDir())
	sha1, sha2 := strings.Repeat("a", 40), strings.Repeat("b", 40)
	manifest := "100644 blob " + sha1 + "\tfile.txt\x00" +
		"100644 blob " + sha2 + "\t.github/pii-allowlist.txt\x00"
	batch := fmt.Sprintf("%s blob %d\n%s\n%s blob %d\n%s\n", sha1, len(id()), id(), sha2, len("# reviewed\n"), "# reviewed\n")
	tree(t, map[string]string{
		"manifest": manifest, "batch": batch,
		"file.txt":                  "clean working copy",
		".github/pii-allowlist.txt": id() + "\n",
	})
	cmd := NewCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--manifest", "manifest", "--batch", "batch"})
	if err := cmd.Execute(); !errors.Is(err, ErrFindings) || !strings.Contains(out.String(), `"file.txt":1: account-id`) || strings.Contains(out.String(), id()) {
		t.Fatalf("staged finding not reported safely: %v, %q", err, out.String())
	}
}

func TestManifestRequiresCompleteInputs(t *testing.T) {
	t.Chdir(t.TempDir())
	tree(t, map[string]string{"manifest": "invalid\x00", "batch": ""})
	for _, args := range [][]string{
		{"--manifest=", "--batch="},
		{"--manifest", "manifest"},
		{"--manifest", "manifest", "--batch", "batch", "file.txt"},
		{"--manifest", "manifest", "--batch", "batch"},
		{"--manifest", "missing", "--batch", "batch"},
	} {
		cmd := NewCmd()
		cmd.SetOut(&bytes.Buffer{})
		cmd.SetArgs(args)
		if err := cmd.Execute(); err == nil {
			t.Fatalf("expected failure for %v", args)
		}
	}
}
