package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jpvelasco/fundamentum/internal/pinsync"
)

func TestCommandUpdatesTemplate(t *testing.T) {
	dir := t.TempDir()
	old := strings.Repeat("a", 40)
	next := strings.Repeat("b", 40)
	live := "jobs:\n  x:\n    steps:\n      - uses: actions/example@" + next + " # v2\n"
	template := "jobs:\n  x:\n    steps:\n      - uses: actions/example@" + old + " # v1\n      - uses: dtolnay/rust-toolchain@" + old + "\n      - uses: k1LoW/octocov-action@" + old + "\n"
	for path, content := range map[string]string{
		pinsync.LiveDir + "/ci.yml":     live,
		pinsync.TemplateDir + "/ci.yml": template,
	} {
		full := filepath.Join(dir, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	args := os.Args
	t.Cleanup(func() {
		os.Args = args
		if err := os.Chdir(cwd); err != nil {
			t.Error(err)
		}
	})
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	os.Args = []string{"pinsync"}
	main()
	result, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(pinsync.TemplateDir), "ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(result), "actions/example@"+next+" # v2") {
		t.Fatalf("template not updated:\n%s", result)
	}
}
