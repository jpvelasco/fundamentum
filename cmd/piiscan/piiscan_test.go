package piiscan

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func id() string { return "42" + "4242424242" }

func write(t *testing.T, name, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(body), 0600); err != nil {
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
	write(t, "clean.txt", "nothing\n")
	write(t, "pkg/bad.go", "x := \""+id()+"\"\n")
	write(t, ".git/objects/blob", id())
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
	write(t, "ok.txt", "fine\n")
	write(t, "bad.txt", id())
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

func TestScanHonorsAllowlistLikeCI(t *testing.T) {
	t.Chdir(t.TempDir())
	write(t, "pkg/scan_test.go", "x := \""+id()+"\"\n")
	write(t, ".github/pii-allowlist.txt", "path: **/*_test.go\n")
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
	write(t, ".github/pii-allowlist.txt", "not-an-id\n")
	if _, err := scan(t, "."); err == nil || !strings.Contains(err.Error(), "invalid policy") {
		t.Errorf("a malformed allowlist must fail closed, got %v", err)
	}
	if err := os.Remove(".github/pii-allowlist.txt"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(".github/pii-allowlist.txt", 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := scan(t, "."); err == nil || !strings.Contains(err.Error(), "cannot read .github/pii-allowlist.txt") {
		t.Errorf("an unreadable allowlist must fail closed, got %v", err)
	}
}

func TestNewCmdRunsScan(t *testing.T) {
	t.Chdir(t.TempDir())
	write(t, "a.txt", "fine\n")
	cmd := NewCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"a.txt"})
	if err := cmd.Execute(); err != nil || !strings.Contains(out.String(), "1 file(s) clean") {
		t.Errorf("Execute = %v, %q", err, out.String())
	}
}
