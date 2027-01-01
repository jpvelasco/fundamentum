package pinsync

import (
	"strings"
	"testing"
	"testing/fstest"
)

const (
	oldSHA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	newSHA = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

func fixtures(live, template string) fstest.MapFS {
	return fstest.MapFS{
		LiveDir + "/ci.yml":         &fstest.MapFile{Data: []byte(live)},
		TemplateDir + "/ci.yml":     &fstest.MapFile{Data: []byte(template)},
		TemplateDir + "/extra.yaml": &fstest.MapFile{Data: []byte("jobs:\n  x:\n    steps:\n      - uses: dtolnay/rust-toolchain@" + oldSHA + "\n      - uses: k1LoW/octocov-action@" + oldSHA + "\n")},
	}
}

func TestChangesSyncsPinsWithoutChangingOtherYAML(t *testing.T) {
	live := "jobs:\n  test:\n    steps:\n      - uses: actions/example@" + newSHA + " # v2\n"
	template := "jobs:\n  test:\n    steps:\n      # uses: ignore/example@v1\n      - uses: 'actions/example@" + oldSHA + "' #v1\n        with:\n          uses: not-an-action\n      - run: |\n          echo 'uses: not-an-action'\n"
	root := fixtures(live, template)
	changes, diagnostics, err := Changes(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(diagnostics) != 1 || !strings.Contains(diagnostics[0], LiveDir+"/ci.yml") || !strings.Contains(diagnostics[0], TemplateDir+"/ci.yml") || !strings.Contains(diagnostics[0], Command) {
		t.Fatalf("unexpected diagnostics: %v", diagnostics)
	}
	want := strings.Replace(template, oldSHA, newSHA, 1)
	want = strings.Replace(want, "#v1", "#v2", 1)
	path := TemplateDir + "/ci.yml"
	if got := string(changes[path]); got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	root[path] = &fstest.MapFile{Data: changes[path]}
	changes, diagnostics, err = Changes(root)
	if err != nil || len(changes) != 0 || len(diagnostics) != 0 {
		t.Fatalf("second sync: changes=%v diagnostics=%v err=%v", changes, diagnostics, err)
	}
}

func TestChangesRejectsAmbiguousAndUnmanagedReferences(t *testing.T) {
	base := "jobs:\n  test:\n    steps:\n      - uses: actions/example@" + newSHA + "\n"
	tests := []struct {
		name, live, template, want string
	}{
		{"conflicting live", base + "      - uses: actions/example@" + oldSHA + "\n", base, "conflicting live pins"},
		{"unknown template", base, "jobs:\n  x:\n    steps:\n      - uses: other/example@" + oldSHA + "\n", "no live source"},
		{"floating action", base, "jobs:\n  x:\n    steps:\n      - uses: actions/example@v1\n", "not pinned"},
		{"unmanaged now live", base + "      - uses: dtolnay/rust-toolchain@" + oldSHA + "\n", base, "exception for dtolnay/rust-toolchain is stale"},
		{"duplicate uses", base, "jobs:\n  x:\n    steps:\n      - uses: actions/example@" + oldSHA + "\n        uses: actions/example@" + newSHA + "\n", "already defined"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := Changes(fixtures(tt.live, tt.template))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("got %v, want %q", err, tt.want)
			}
		})
	}
}

func TestExplicitExceptionIsScopedAndExpires(t *testing.T) {
	live := "jobs:\n  test:\n    steps:\n      - uses: actions/example@" + newSHA + "\n"
	template := strings.Replace(live, newSHA, oldSHA, 1)
	ex := exception{path: TemplateDir + "/ci.yml", action: "actions/example", sha: oldSHA}
	exceptions[ex] = "test reason"
	t.Cleanup(func() { delete(exceptions, ex) })
	root := fixtures(live, template)
	changes, diagnostics, err := Changes(root)
	if err != nil || len(changes) != 0 || len(diagnostics) != 0 {
		t.Fatalf("exception: changes=%v diagnostics=%v err=%v", changes, diagnostics, err)
	}
	root[TemplateDir+"/ci.yml"] = &fstest.MapFile{Data: []byte(live)}
	_, _, err = Changes(root)
	if err == nil || !strings.Contains(err.Error(), "stale pin exception") {
		t.Fatalf("expected stale exception error, got %v", err)
	}
}

func TestStaleExceptionFailsWithoutUnmanagedActions(t *testing.T) {
	saved := unmanaged
	unmanaged = map[string]string{}
	t.Cleanup(func() { unmanaged = saved })
	ex := exception{path: TemplateDir + "/ci.yml", action: "actions/example", sha: oldSHA}
	exceptions[ex] = "test reason"
	t.Cleanup(func() { delete(exceptions, ex) })
	aligned := "jobs:\n  x:\n    steps:\n      - uses: actions/example@" + newSHA + "\n"
	root := fixtures(aligned, aligned)
	delete(root, TemplateDir+"/extra.yaml")
	_, _, err := Changes(root)
	if err == nil || !strings.Contains(err.Error(), "stale pin exception") {
		t.Fatalf("expected stale exception error, got %v", err)
	}
}

func TestChangesRejectsAmbiguousVersionComments(t *testing.T) {
	ref := func(sha, comment string) string {
		return "jobs:\n  x:\n    steps:\n      - uses: actions/example@" + sha + comment + "\n"
	}
	tests := []struct {
		name, live, template string
	}{
		{"missing live version", ref(newSHA, ""), ref(oldSHA, " # v1")},
		{"missing template version", ref(newSHA, " # v2"), ref(oldSHA, "")},
		{"unrecognized template comment", ref(newSHA, ""), ref(oldSHA, " # old version")},
		{"conflicting live versions", ref(newSHA, " # v2") + "      - uses: actions/example@" + newSHA + " # v3\n", ref(oldSHA, " # v1")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := Changes(fixtures(tt.live, tt.template))
			if err == nil || !strings.Contains(err.Error(), "version comment") {
				t.Fatalf("expected ambiguous version comment error, got %v", err)
			}
		})
	}
}

func TestCodeQLSubactionsMustMatch(t *testing.T) {
	live := "jobs:\n  test:\n    steps:\n      - uses: github/codeql-action/init@" + newSHA + "\n      - uses: github/codeql-action/analyze@" + newSHA + "\n"
	template := "jobs:\n  test:\n    steps:\n      - uses: github/codeql-action/init@" + newSHA + "\n      - uses: github/codeql-action/analyze@" + oldSHA + "\n"
	_, diagnostics, err := Changes(fixtures(live, template))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(diagnostics, "\n"), "subactions use different SHAs") {
		t.Fatalf("missing CodeQL mismatch: %v", diagnostics)
	}
}

func TestChangesRejectsInvalidWorkflows(t *testing.T) {
	valid := "jobs:\n  x:\n    steps:\n      - uses: actions/example@" + oldSHA + "\n"
	tests := []struct {
		name string
		root fstest.MapFS
		want string
	}{
		{"missing live directory", fstest.MapFS{}, "read .github/workflows"},
		{"invalid live YAML", fixtures("jobs: [", valid), "parse .github/workflows/ci.yml"},
		{"missing jobs", fixtures("name: test\n", valid), "missing or unsupported jobs"},
		{"invalid job", fixtures("jobs:\n  x: bad\n", valid), "unsupported job"},
		{"invalid steps", fixtures("jobs:\n  x:\n    steps: bad\n", valid), "unsupported steps"},
		{"invalid step", fixtures("jobs:\n  x:\n    steps:\n      - bad\n", valid), "unsupported step"},
		{"invalid uses", fixtures("jobs:\n  x:\n    steps:\n      - uses: [bad]\n", valid), "unsupported uses"},
		{"invalid template", fixtures(valid, "jobs: ["), "parse internal/templatefs"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := Changes(tt.root)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("got %v, want %q", err, tt.want)
			}
		})
	}
}
