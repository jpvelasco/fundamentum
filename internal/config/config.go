// Package config provides repository profile configuration for fundamentum.
// It allows repos to declare policy preferences via .fundamentum.yaml instead
// of forcing the strictest defaults on every repo.
package config

import (
	"fmt"
	"os"

	"gopkg.in/yaml.v3"
)

// Config represents the repo profile configuration from .fundamentum.yaml.
// It allows repos to declare policy preferences instead of forcing the
// strictest defaults on every repo.
type Config struct {
	// Policies holds branch protection and review policy preferences.
	Policies Policies `yaml:"policies"`
}

// Policies declares the intended branch protection and review policies.
type Policies struct {
	// MergeMethods lists the allowed merge methods. Default: [squash].
	// Options: merge, squash, rebase.
	MergeMethods []string `yaml:"merge_methods"`

	// Review holds review policy preferences.
	Review ReviewPolicies `yaml:"review"`

	// RequiredChecks lists the required status checks. When empty, the
	// default CI pack checks are used.
	RequiredChecks []string `yaml:"required_checks"`
}

// ReviewPolicies declares review-related branch protection settings.
type ReviewPolicies struct {
	// RequireThreadResolution enforces review thread resolution before merge.
	// Default: true.
	RequireThreadResolution bool `yaml:"require_thread_resolution"`

	// DismissStaleReviews dismisses stale reviews on push. Default: true.
	DismissStaleReviews bool `yaml:"dismiss_stale_reviews"`

	// RequireCodeOwnerReview requires CODEOWNERS approval. Default: true.
	RequireCodeOwnerReview bool `yaml:"require_code_owner_review"`
}

// DefaultConfig returns a Config with the strictest defaults.
func DefaultConfig() Config {
	return Config{
		Policies: Policies{
			MergeMethods: []string{"squash"},
			Review: ReviewPolicies{
				RequireThreadResolution: true,
				DismissStaleReviews:     true,
				RequireCodeOwnerReview:  true,
			},
			RequiredChecks: nil, // nil means use defaults
		},
	}
}

// Load reads and parses a .fundamentum.yaml file from the given path.
// Returns DefaultConfig() if the file does not exist.
func Load(path string) (Config, error) {
	cfg := DefaultConfig()

	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return cfg, fmt.Errorf("read config %s: %w", path, err)
	}

	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return cfg, fmt.Errorf("parse config %s: %w", path, err)
	}

	return cfg, nil
}

// Validate checks that the config values are valid.
func (c Config) Validate() error {
	validMethods := map[string]bool{
		"merge":  true,
		"squash": true,
		"rebase": true,
	}

	for _, method := range c.Policies.MergeMethods {
		if !validMethods[method] {
			return fmt.Errorf("invalid merge method %q: must be merge, squash, or rebase", method)
		}
	}

	return nil
}