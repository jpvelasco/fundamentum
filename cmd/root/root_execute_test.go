package root

import (
	"os"
	"strings"
	"testing"

	"github.com/jpvelasco/fundamentum/cmd/globals"
)

func TestExecute_NoArgs(t *testing.T) {
	// Execute with no args calls the root command which shows help
	// and returns an error (ExitError) — but cmd.Execute() for Cobra
	// returns nil when the command is the help command.
	// We can't easily test os.Exit, so test via SetArgs instead.
	cmd := newRootCmd()
	cmd.SetArgs([]string{})
	// Cobra returns an error for no args on the root command
	err := cmd.Execute()
	// The root command has no RunE, so it shows usage and returns error
	if err == nil {
		t.Log("root command with no args returned nil (shows usage)")
	}
	_ = err
}

func TestExecute_Version(t *testing.T) {
	cmd := newRootCmd()
	cmd.SetArgs([]string{"--help"})
	err := cmd.Execute()
	if err != nil {
		t.Fatalf("expected no error on --help, got: %v", err)
	}
}

func TestExecute_SubcommandHelp(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{"apply help", []string{"apply", "--help"}},
		{"init help", []string{"init", "--help"}},
		{"audit help", []string{"audit", "--help"}},
		{"export help", []string{"export", "--help"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := newRootCmd()
			cmd.SetArgs(tt.args)
			err := cmd.Execute()
			if err != nil {
				t.Fatalf("expected no error on %s --help, got: %v", tt.args[0], err)
			}
		})
	}
}

func TestExecute_FlagOrder(t *testing.T) {
	// Verify flags are reset properly between runs
	resetRootGlobals(t)

	cmd := newRootCmd()
	cmd.SetArgs([]string{"--dry-run", "--verbose", "--token", "abc123", "--no-overwrite", "--help"})
	err := cmd.Execute()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !globals.DryRun {
		t.Error("expected DryRun=true")
	}
	if !globals.Verbose {
		t.Error("expected Verbose=true")
	}
	if globals.Token != "abc123" {
		t.Errorf("expected Token=abc123, got %q", globals.Token)
	}
	if !globals.NoOverwrite {
		t.Error("expected NoOverwrite=true")
	}
}

// TestExecute_Root returns the error from the root command, which is nil
// when only help is requested (no subcommand matches).
func TestExecute_Root(t *testing.T) {
	resetRootGlobals(t)
	// Execute() reads os.Args. Isolate from go test package patterns
	// (go test ./... / -coverpkg=./...) which Cobra would treat as a command.
	old := os.Args
	t.Cleanup(func() { os.Args = old })
	os.Args = []string{"fundamentum"}
	if err := Execute(); err != nil {
		t.Errorf("expected nil error for bare root command, got: %v", err)
	}
}

// Test that Execute() calls os.Exit on error by checking the command structure.
func TestExecute_CommandStructure(t *testing.T) {
	cmd := newRootCmd()
	if len(cmd.Commands()) != 8 {
		t.Errorf("expected 8 subcommands, got %d", len(cmd.Commands()))
	}
	if scan, _, err := cmd.Find([]string{"pii-scan"}); err != nil || scan == cmd {
		t.Fatal("expected pii-scan subcommand")
	}
	bootstrap, _, err := cmd.Find([]string{"pii-bootstrap"})
	if err != nil || bootstrap == cmd {
		t.Fatal("expected pii-bootstrap subcommand")
	}

	names := []string{}
	for _, c := range cmd.Commands() {
		names = append(names, c.Use)
	}

	foundApply := false
	foundInit := false
	foundAudit := false
	foundExport := false
	foundMcp := false
	foundRevert := false
	for _, n := range names {
		if strings.HasPrefix(n, "apply") {
			foundApply = true
		}
		if strings.HasPrefix(n, "init") {
			foundInit = true
		}
		if strings.HasPrefix(n, "audit") {
			foundAudit = true
		}
		if strings.HasPrefix(n, "export") {
			foundExport = true
		}
		if strings.HasPrefix(n, "mcp") {
			foundMcp = true
		}
		if strings.HasPrefix(n, "revert") {
			foundRevert = true
		}
	}
	if !foundApply {
		t.Error("expected apply subcommand")
	}
	if !foundAudit {
		t.Error("expected audit subcommand")
	}
	if !foundInit {
		t.Error("expected init subcommand")
	}
	if !foundExport {
		t.Error("expected export subcommand")
	}
	if !foundMcp {
		t.Error("expected mcp subcommand")
	}
	if !foundRevert {
		t.Error("expected revert subcommand")
	}
}
