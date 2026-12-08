package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultConfig(t *testing.T) {
	cfg := DefaultConfig()

	if len(cfg.Policies.MergeMethods) != 1 || cfg.Policies.MergeMethods[0] != "squash" {
		t.Errorf("default MergeMethods = %v, want [squash]", cfg.Policies.MergeMethods)
	}
	if !cfg.Policies.Review.RequireThreadResolution {
		t.Error("default RequireThreadResolution = false, want true")
	}
	if !cfg.Policies.Review.DismissStaleReviews {
		t.Error("default DismissStaleReviews = false, want true")
	}
	if !cfg.Policies.Review.RequireCodeOwnerReview {
		t.Error("default RequireCodeOwnerReview = false, want true")
	}
	if cfg.Policies.RequiredChecks != nil {
		t.Errorf("default RequiredChecks = %v, want nil", cfg.Policies.RequiredChecks)
	}
}

func TestLoadMissingFile(t *testing.T) {
	cfg, err := Load("/nonexistent/path/.fundamentum.yaml")
	if err != nil {
		t.Fatalf("Load() error = %v, want nil for missing file", err)
	}

	// Should return defaults.
	defaults := DefaultConfig()
	if len(cfg.Policies.MergeMethods) != len(defaults.Policies.MergeMethods) {
		t.Errorf("Load() MergeMethods = %v, want defaults %v", cfg.Policies.MergeMethods, defaults.Policies.MergeMethods)
	}
}

func TestLoadValidConfig(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, ".fundamentum.yaml")

	content := `
policies:
  merge_methods:
    - merge
    - squash
  review:
    require_thread_resolution: false
    dismiss_stale_reviews: false
  required_checks:
    - "Lint"
    - "Test"
`

	if err := os.WriteFile(cfgPath, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if len(cfg.Policies.MergeMethods) != 2 {
		t.Errorf("MergeMethods = %v, want [merge squash]", cfg.Policies.MergeMethods)
	}
	if cfg.Policies.Review.RequireThreadResolution {
		t.Error("RequireThreadResolution = true, want false")
	}
	if cfg.Policies.Review.DismissStaleReviews {
		t.Error("DismissStaleReviews = true, want false")
	}
	if len(cfg.Policies.RequiredChecks) != 2 {
		t.Errorf("RequiredChecks = %v, want [Lint Test]", cfg.Policies.RequiredChecks)
	}
}

func TestValidateValid(t *testing.T) {
	cfg := DefaultConfig()
	if err := cfg.Validate(); err != nil {
		t.Errorf("Validate() error = %v, want nil", err)
	}
}

func TestValidateInvalidMergeMethod(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Policies.MergeMethods = []string{"invalid"}

	err := cfg.Validate()
	if err == nil {
		t.Error("Validate() error = nil, want error for invalid merge method")
	}
}

func TestValidateMultipleMethods(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Policies.MergeMethods = []string{"merge", "squash", "rebase"}

	if err := cfg.Validate(); err != nil {
		t.Errorf("Validate() error = %v, want nil for valid methods", err)
	}
}