package root

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jpvelasco/fundamentum/cmd/globals"
)

// resetRootGlobals restores package-level flag state after a test mutates it.
func resetRootGlobals(t *testing.T) {
	t.Cleanup(func() {
		globals.DryRun = false
		globals.Verbose = false
		globals.Token = ""
		globals.NoOverwrite = false
		globals.Strict = false
		globals.RequireChecks = nil
		globals.CIPack = ""
		globals.ViaPR = false
		globals.Preset = ""
		globals.AdvancedSecurity = false
		globals.FromFile = ""
		globals.BotManaged = false
		globals.PolicyChecks = nil
		globals.AppAudit = false
		globals.AppAuditPolicy = nil
		globals.AppPrivateKeys = nil
		globals.AppPrivateKeyEnvs = nil
		globals.AppTokenEnvs = nil
		globals.ResetExplicit()
	})
	globals.ResetExplicit()
}

func TestAppAuditFlagAndCredentialExport(t *testing.T) {
	for _, flag := range []string{"--app-audit", "--app-audit=false"} {
		t.Run(flag, func(t *testing.T) {
			resetRootGlobals(t)
			cmd := newRootCmd()
			var out strings.Builder
			cmd.SetOut(&out)
			cmd.SetArgs([]string{"export", "--bot-managed", flag, "--app-private-key", "123=/private/key.pem", "--app-private-key-env", "234=PRIVATE_PEM", "--app-installation-token-env", "345=PRIVATE_TOKEN"})
			if err := cmd.Execute(); err != nil {
				t.Fatal(err)
			}
			var b globals.Baseline
			if err := json.Unmarshal([]byte(out.String()), &b); err != nil {
				t.Fatal(err)
			}
			if b.AppAudit == nil || b.AppAudit.Enabled == nil || *b.AppAudit.Enabled != (flag == "--app-audit") || !globals.Explicit("app-audit") {
				t.Fatalf("exported app choice = %+v", b.AppAudit)
			}
			for _, secret := range []string{"/private", "PRIVATE_PEM", "PRIVATE_TOKEN"} {
				if strings.Contains(out.String(), secret) {
					t.Fatal("runtime credentials exported")
				}
			}
		})
	}
}

func TestBotManagedFlagWithPresets(t *testing.T) {
	for _, preset := range []string{"", "oss", "private", "strict"} {
		for _, flag := range []string{"--bot-managed", "--bot-managed=true", "--bot-managed=false"} {
			t.Run(preset+"/"+flag, func(t *testing.T) {
				resetRootGlobals(t)
				cmd := newRootCmd()
				var out strings.Builder
				cmd.SetOut(&out)
				cmd.SetArgs([]string{"export", "--preset=" + preset, flag})
				if err := cmd.Execute(); err != nil {
					t.Fatal(err)
				}
				var baseline globals.Baseline
				if err := json.Unmarshal([]byte(out.String()), &baseline); err != nil {
					t.Fatal(err)
				}
				if baseline.BotManaged != (flag != "--bot-managed=false") || !globals.Explicit("bot-managed") {
					t.Errorf("flag not preserved: %+v", baseline)
				}
				if baseline.Preset != preset || baseline.Strict != (preset == "strict") {
					t.Errorf("preset not preserved: %+v", baseline)
				}
			})
		}
	}
	t.Run("invalid boolean", func(t *testing.T) {
		resetRootGlobals(t)
		cmd := newRootCmd()
		cmd.SetOut(&strings.Builder{})
		cmd.SetErr(&strings.Builder{})
		cmd.SetArgs([]string{"export", "--bot-managed=invalid"})
		if err := cmd.Execute(); err == nil {
			t.Fatal("invalid boolean must be refused")
		}
	})
}

func TestStrictPresetExplicitFalseExport(t *testing.T) {
	resetRootGlobals(t)
	cmd := newRootCmd()
	var out strings.Builder
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"export", "--preset=strict", "--strict=false", "--advanced-security=false"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	var baseline globals.Baseline
	if err := json.Unmarshal([]byte(out.String()), &baseline); err != nil {
		t.Fatal(err)
	}
	if baseline.Strict || baseline.AdvancedSecurity {
		t.Fatalf("explicit false flags overridden: %+v", baseline)
	}
}

func TestRequireChecksFlag(t *testing.T) {
	resetRootGlobals(t)

	cmd := newRootCmd()
	cmd.SetArgs([]string{"--require-checks", "Lint,Test (ubuntu-latest)", "--help"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []string{"Lint", "Test (ubuntu-latest)"}
	if len(globals.RequireChecks) != len(want) {
		t.Fatalf("RequireChecks = %#v, want %#v", globals.RequireChecks, want)
	}
	for i, name := range want {
		if globals.RequireChecks[i] != name {
			t.Errorf("RequireChecks[%d] = %q, want %q", i, globals.RequireChecks[i], name)
		}
	}
}

func TestPresetFlag(t *testing.T) {
	resetRootGlobals(t)

	cmd := newRootCmd()
	cmd.SetArgs([]string{"--preset", "oss", "--help"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if globals.Preset != "oss" {
		t.Errorf("Preset = %q, want oss", globals.Preset)
	}
}

func TestPRFlag(t *testing.T) {
	resetRootGlobals(t)

	cmd := newRootCmd()
	cmd.SetArgs([]string{"--pr", "--help"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !globals.ViaPR {
		t.Error("expected ViaPR=true after --pr flag")
	}
}

func TestCIPackFlag(t *testing.T) {
	resetRootGlobals(t)

	cmd := newRootCmd()
	cmd.SetArgs([]string{"--ci", "generic", "--help"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if globals.CIPack != "generic" {
		t.Errorf("CIPack = %q, want generic", globals.CIPack)
	}
}

func TestStrictFalseRecordsExplicit(t *testing.T) {
	resetRootGlobals(t)

	// Cobra returns flag.ErrHelp before PersistentPreRun, so --help never
	// notes the flag. export RunE returns before any network call.
	cmd := newRootCmd()
	cmd.SetOut(&strings.Builder{})
	cmd.SetArgs([]string{"--strict=false", "export"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if globals.Strict {
		t.Error("expected Strict=false after --strict=false")
	}
	if !globals.Explicit("strict") {
		t.Error("expected --strict=false to be recorded as explicit")
	}
	if globals.Explicit("advanced-security") || globals.Explicit("no-overwrite") {
		t.Error("flags the operator did not pass must not be explicit")
	}
}

func TestNoteExplicitBaselineFlags(t *testing.T) {
	resetRootGlobals(t)

	cmd := newRootCmd()
	export := cmd.Commands()[0]
	for _, child := range cmd.Commands() {
		if child.Name() == "export" {
			export = child
			break
		}
	}
	// ParseFlags merges persistent flags; calling PreRun before that sees
	// an empty local set and Changed is always false.
	if err := export.ParseFlags([]string{"--strict=false", "--advanced-security=false", "--no-overwrite=false"}); err != nil {
		t.Fatal(err)
	}
	if err := noteExplicitBaselineFlags(export, nil); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"strict", "advanced-security", "no-overwrite"} {
		if !globals.Explicit(name) {
			t.Errorf("%s was passed and must be explicit", name)
		}
	}
}

func TestChildCommandsInheritBaselinePreRun(t *testing.T) {
	cmd := newRootCmd()
	for _, child := range cmd.Commands() {
		if child.PersistentPreRunE != nil || child.PersistentPreRun != nil || child.PreRunE != nil || child.PreRun != nil {
			t.Errorf("%s sets its own pre-run; it must inherit the root baseline note", child.Name())
		}
	}
}

func TestStrictFlag(t *testing.T) {
	resetRootGlobals(t)

	cmd := newRootCmd()
	cmd.SetArgs([]string{"--strict", "--help"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !globals.Strict {
		t.Error("expected Strict=true after --strict flag")
	}
}

func TestDryRunFlag(t *testing.T) {
	resetRootGlobals(t)

	cmd := newRootCmd()
	cmd.SetArgs([]string{"--dry-run", "--help"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !globals.DryRun {
		t.Error("expected DryRun=true after --dry-run flag")
	}
}

func TestVersionFlag(t *testing.T) {
	cmd := newRootCmd()
	cmd.SetArgs([]string{"--version"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("expected no error on --version, got: %v", err)
	}
}

func TestVersionDefault(t *testing.T) {
	if Version == "" {
		t.Error("expected non-empty default Version")
	}
}
