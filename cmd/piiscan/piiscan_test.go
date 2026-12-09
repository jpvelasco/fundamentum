package piiscan

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func id() string { return "42" + "4242424242" }

func git(t *testing.T, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func write(t *testing.T, name, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func repo(t *testing.T) {
	t.Helper()
	t.Chdir(t.TempDir())
	git(t, "init", "-q", "-b", "main")
}

func scan(t *testing.T, staged bool, paths ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := run(staged, paths, &out)
	return out.String(), err
}

func TestScanTrackedFiles(t *testing.T) {
	repo(t)
	write(t, "clean.txt", "nothing\n")
	write(t, "bad.go", "x := \""+id()+"\"\n")
	git(t, "add", ".")
	out, err := scan(t, false)
	if !errors.Is(err, ErrFindings) || !strings.Contains(out, `"bad.go":1: account-id`) || strings.Contains(out, id()) {
		t.Errorf("tracked scan = %q, %v; want a safe finding for bad.go", out, err)
	}
}

func TestScanHonorsAllowlistLikeCI(t *testing.T) {
	repo(t)
	write(t, "pkg/scan_test.go", "x := \""+id()+"\"\n")
	write(t, ".github/pii-allowlist.txt", "path: **/*_test.go\n")
	git(t, "add", ".")
	out, err := scan(t, false)
	if err != nil || !strings.Contains(out, `path exemption "**/*_test.go" waved 1 file(s)`) {
		t.Errorf("a reviewed path exemption must pass and be summarized: %q, %v", out, err)
	}
}

func TestScanPathsAndStaged(t *testing.T) {
	repo(t)
	write(t, "ok.txt", "fine\n")
	git(t, "add", ".")
	git(t, "commit", "-q", "-m", "base")
	write(t, "new.go", "x := \""+id()+"\"\n")
	git(t, "add", "new.go")
	// The index holds the finding; the working tree is then scrubbed.
	write(t, "new.go", "x := 1\n")
	if _, err := scan(t, true); !errors.Is(err, ErrFindings) {
		t.Errorf("--staged must judge the staged blob, got %v", err)
	}
	if out, err := scan(t, false, "new.go"); err != nil || !strings.Contains(out, "1 file(s) clean") {
		t.Errorf("PATH scan reads the working tree: %q, %v", out, err)
	}
	git(t, "add", "new.go")
	if out, err := scan(t, true); err != nil || !strings.Contains(out, "1 file(s) clean") {
		t.Errorf("scrubbed staged file = %q, %v", out, err)
	}
}

func TestScanFailuresAreNotPasses(t *testing.T) {
	repo(t)
	if _, err := scan(t, false, "missing.txt"); err == nil || !strings.Contains(err.Error(), "cannot read") {
		t.Errorf("an unreadable path must fail, got %v", err)
	}
	write(t, ".github/pii-allowlist.txt", "not-an-id\n")
	if _, err := scan(t, false, "x"); err == nil || !strings.Contains(err.Error(), "invalid policy") {
		t.Errorf("a malformed allowlist must fail closed, got %v", err)
	}
	if err := os.Remove(".github/pii-allowlist.txt"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(".github/pii-allowlist.txt", 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := scan(t, false, "x"); err == nil || !strings.Contains(err.Error(), "cannot read .github/pii-allowlist.txt") {
		t.Errorf("an unreadable allowlist must fail closed, got %v", err)
	}
	t.Chdir(t.TempDir())
	if _, err := scan(t, true); err == nil || !strings.Contains(err.Error(), "git work tree") {
		t.Errorf("outside a repo = %v, want a git work tree hint", err)
	}
}

func TestScanOutsideRepoTrackedMode(t *testing.T) {
	t.Chdir(t.TempDir())
	if _, err := scan(t, false); err == nil || !strings.Contains(err.Error(), "git work tree") {
		t.Errorf("tracked scan outside a repo = %v, want a git work tree hint", err)
	}
}

func TestNewCmdRejectsStagedWithPaths(t *testing.T) {
	cmd := NewCmd()
	cmd.SetArgs([]string{"--staged", "a.txt"})
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "not both") {
		t.Errorf("err = %v, want a flag conflict", err)
	}
}
