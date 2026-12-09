package pii

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"testing"
)

func TestGlobMatch(t *testing.T) {
	for _, tc := range []struct {
		glob, name string
		want       bool
	}{
		{"**/*_test.go", "internal/x/scan_test.go", true},
		{"**/*_test.go", "scan_test.go", true},
		{"**/*_test.go", "internal/x/scan.go", false},
		{"docs/**", "docs/guide/a.md", true},
		{"docs/**", "src/docs/a.md", false},
		{"testdata/*.txt", "testdata/a.txt", true},
		{"testdata/*.txt", "testdata/sub/a.txt", false},
		{"a/**/z", "a/z", true},
		{"a/**/z", "a/b/c/z", true},
		{"a/?.md", "a/b.md", true},
	} {
		if got := globMatch(tc.glob, tc.name); got != tc.want {
			t.Errorf("globMatch(%q, %q) = %v, want %v", tc.glob, tc.name, got, tc.want)
		}
	}
	if globMatch("[", "a") {
		t.Error("a malformed segment must not match")
	}
}

func TestParsePolicyPathEntries(t *testing.T) {
	policy, err := ParsePolicy([]byte("path: **/*_test.go # fixtures\npath:docs/**\n"+fixture()+"\n"), AllowlistPath)
	if err != nil {
		t.Fatal(err)
	}
	if policy.pathRule("a/b_test.go") != "**/*_test.go" || policy.pathRule("docs/x.md") != "docs/**" || policy.pathRule("src/main.go") != "" {
		t.Errorf("path rules misapplied: %v", policy)
	}
	if !policy[fixture()] {
		t.Error("exact values must keep working next to path entries")
	}
	for name, line := range map[string]string{
		"whole tree":     "path: **",
		"whole tree 2":   "path: **/*",
		"empty":          "path:",
		"absolute":       "path: /docs/**",
		"malformed glob": "path: docs/[",
	} {
		_, err := ParsePolicy([]byte("# header\n"+line+"\n"), AllowlistPath)
		if err == nil || !strings.Contains(err.Error(), ":2") {
			t.Errorf("%s: err = %v, want a line-2 diagnostic", name, err)
		}
	}
}

func TestScanFileExemptions(t *testing.T) {
	policy, err := ParsePolicy([]byte("path: **/*_test.go\n"), AllowlistPath)
	if err != nil {
		t.Fatal(err)
	}
	body := []byte("id := \"" + fixture() + "\"\n")
	if r := ScanFile("scan_test.go", body, policy); len(r.Matches) != 0 || len(r.Waived) != 1 || r.PathRule != "**/*_test.go" {
		t.Errorf("test file must be waived by its path rule: %+v", r)
	}
	if r := ScanFile("scan.go", body, policy); len(r.Matches) != 1 || len(r.Waived) != 0 {
		t.Errorf("a real account id outside the exempt paths must still fail: %+v", r)
	}
	if r := ScanFile("clean_test.go", []byte("nothing here"), policy); r.PathRule != "" || len(r.Waived) != 0 {
		t.Errorf("a path rule only reports files it actually waved: %+v", r)
	}

	same := InlineMarker + "\nline " + fixture() + "\nplain " + fixture() + "\n"
	r := ScanFile("a.go", []byte(same), nil)
	if len(r.Waived) != 1 || r.Waived[0].Line != 2 || len(r.Matches) != 1 || r.Matches[0].Line != 3 {
		t.Errorf("a marker waives its own line and the next only: %+v", r)
	}
	inline := fixture() + " // " + InlineMarker + "\n"
	if r := ScanFile("a.go", []byte(inline), nil); len(r.Waived) != 1 || len(r.Matches) != 0 {
		t.Errorf("same-line marker: %+v", r)
	}
	if r := ScanFile("a.go", []byte(InlineMarker), nil); len(r.Matches)+len(r.Waived) != 0 {
		t.Errorf("a marker alone is not a finding: %+v", r)
	}
}

func multiFixture(files ...[2]string) ([]byte, []byte) {
	var manifest, batch bytes.Buffer
	for i, f := range files {
		sha := fmt.Sprintf("%040x", i+1)
		fmt.Fprintf(&manifest, "100644 blob %s\t%s\x00", sha, f[0])
		fmt.Fprintf(&batch, "%s blob %d\n%s\n", sha, len(f[1]), f[1])
	}
	return manifest.Bytes(), batch.Bytes()
}

// The run log tells reviewers what the exemptions waved through, without
// echoing any identifier value.
func TestRunSummarizesWaivers(t *testing.T) {
	manifest, batch := multiFixture(
		[2]string{AllowlistPath, "path: **/*_test.go # fixtures\n"},
		[2]string{"scan_test.go", "x := " + fixture() + "\n"},
		[2]string{"notes.md", "// " + InlineMarker + "\n" + fixture() + "\n"},
	)
	var out bytes.Buffer
	if code := Run(bytes.NewReader(manifest), bytes.NewReader(batch), &out); code != 0 {
		t.Fatalf("exit %d, want 0:\n%s", code, out.String())
	}
	log := out.String()
	for _, want := range []string{`path exemption "**/*_test.go" waved 1 file(s)`, `waived by pii-gate:ignore: "notes.md":2: account-id`, "tracked tree clean"} {
		if !strings.Contains(log, want) {
			t.Errorf("log missing %q:\n%s", want, log)
		}
	}
	if strings.Contains(log, fixture()) {
		t.Errorf("summary must never echo the identifier:\n%s", log)
	}

	manifest, batch = multiFixture([2]string{"prod.go", "x := " + fixture() + "\n"})
	if code := Run(bytes.NewReader(manifest), bytes.NewReader(batch), io.Discard); code != 1 {
		t.Errorf("an unexempted value outside test paths must fail, got %d", code)
	}
}

func TestScanFiles(t *testing.T) {
	files := map[string]string{"a.go": "x := " + fixture() + "\n", "b.go": "clean\n"}
	read := func(name string) ([]byte, error) {
		body, ok := files[name]
		if !ok {
			return nil, io.ErrUnexpectedEOF
		}
		return []byte(body), nil
	}
	var out bytes.Buffer
	count, err := ScanFiles([]string{"a.go", "b.go"}, read, nil, &out)
	if err != nil || count != 1 || strings.Contains(out.String(), fixture()) || !strings.Contains(out.String(), `"a.go":1: account-id`) {
		t.Errorf("ScanFiles = %d, %v, %q", count, err, out.String())
	}
	if count, err := ScanFiles([]string{"b.go"}, read, nil, io.Discard); err != nil || count != 0 {
		t.Errorf("clean file = %d, %v", count, err)
	}
	if _, err := ScanFiles([]string{"gone.go"}, read, nil, io.Discard); err == nil || !strings.Contains(err.Error(), "cannot read") {
		t.Errorf("an unreadable file must fail, got %v", err)
	}
}
