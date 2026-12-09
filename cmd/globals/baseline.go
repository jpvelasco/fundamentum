package globals

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// BaselineVersion is the portable baseline schema version.
const BaselineVersion = 1

// Baseline is a portable harden config that apply --from can reapply.
type Baseline struct {
	Version            int      `json:"version"`
	Preset             string   `json:"preset,omitempty"`
	CI                 string   `json:"ci,omitempty"`
	RequireChecks      []string `json:"require_checks,omitempty"`
	AdvancedSecurity   bool     `json:"advanced_security,omitempty"`
	Strict             bool     `json:"strict,omitempty"`
	NoOverwrite        bool     `json:"no_overwrite,omitempty"`
	Skip               []string `json:"skip,omitempty"`
	Only               []string `json:"only,omitempty"`
	Octopus            bool     `json:"octopus,omitempty"`
	CodacyInstructions bool     `json:"codacy_instructions,omitempty"`
	// MergeQueue adds a merge_queue rule and merge_group CI triggers.
	MergeQueue bool `json:"merge_queue,omitempty"`
	// DependabotAutoMerge ships the Dependabot auto-merge workflow
	// (bot-managed only).
	DependabotAutoMerge bool `json:"dependabot_auto_merge,omitempty"`
	// BotManaged opts in to the bot-managed profile. Default false.
	BotManaged bool            `json:"bot_managed,omitempty"`
	AppAudit   *AppAuditConfig `json:"app_audit,omitempty"`
	// BotPolicyChecks are external policy checks the bot-managed profile
	// requires on protect-main; each must name the app that posts it. They are
	// retained for export but ignored by apply/audit while BotManaged is false.
	BotPolicyChecks []PolicyCheck `json:"bot_policy_checks,omitempty"`
	// Keep is a per-file keep list: target paths apply must never overwrite,
	// so hand-tuned workflows survive a re-apply. Reuses the skip-path
	// mechanism (the same exact-path matching as --skip).
	Keep []string `json:"keep,omitempty"`
	// RequireBranchUpToDate is a tri-state: nil keeps the live ruleset
	// policy on reconcile; true/false forces the policy.
	RequireBranchUpToDate *bool `json:"require_branch_up_to_date,omitempty"`
}

// CurrentBaseline snapshots the active flags into a portable baseline.
func CurrentBaseline() Baseline {
	b := Baseline{
		Version:             BaselineVersion,
		Preset:              Preset,
		CI:                  CIPack,
		AdvancedSecurity:    AdvancedSecurity,
		Strict:              Strict,
		NoOverwrite:         NoOverwrite,
		Octopus:             Octopus,
		CodacyInstructions:  CodacyInstructions,
		MergeQueue:          MergeQueue,
		DependabotAutoMerge: DependabotAutoMerge,
		BotManaged:          BotManaged,
		AppAudit:            currentAppAudit(),
	}
	if RequireChecks != nil {
		b.RequireChecks = append([]string{}, RequireChecks...)
	}
	if len(PolicyChecks) > 0 {
		b.BotPolicyChecks = append([]PolicyCheck{}, PolicyChecks...)
	}
	if len(KeepFiles) > 0 {
		b.Keep = append([]string{}, KeepFiles...)
	}
	if SkipSteps != nil {
		b.Skip = append([]string{}, SkipSteps...)
	}
	if OnlySteps != nil {
		b.Only = append([]string{}, OnlySteps...)
	}
	if BranchUpToDateSet {
		v := BranchUpToDate
		b.RequireBranchUpToDate = &v
	}
	return b
}

// WriteBaseline encodes b as indented JSON.
func WriteBaseline(w io.Writer, b Baseline) error {
	if b.Version == 0 {
		b.Version = BaselineVersion
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(b); err != nil {
		return fmt.Errorf("encode baseline: %w", err)
	}
	return nil
}

// LoadBaselineFile reads a JSON baseline and applies it to flag state.
// Explicit flags already set by the operator win over the file, including
// an explicit false on --strict, --advanced-security, and --no-overwrite.
func LoadBaselineFile(path string) error {
	raw, err := readBaselineBytes(path)
	if err != nil {
		return err
	}
	var b Baseline
	if err := json.Unmarshal(raw, &b); err != nil {
		return fmt.Errorf("parse baseline %s: %w", path, err)
	}
	return ApplyBaseline(b)
}

// ApplyBaseline copies file values into unset flag slots. A baseline bool
// is copied only when that flag was not passed and the current value is
// false, so --strict=false stays false even when the file says true.
func ApplyBaseline(b Baseline) error {
	if b.Version != 0 && b.Version != BaselineVersion {
		return fmt.Errorf("unsupported baseline version %d (want %d)", b.Version, BaselineVersion)
	}
	if Preset == "" && b.Preset != "" {
		if _, err := ParsePreset(b.Preset); err != nil {
			return err
		}
		Preset = b.Preset
	}
	if CIPack == "" && b.CI != "" {
		CIPack = b.CI
	}
	if RequireChecks == nil && b.RequireChecks != nil {
		RequireChecks = append([]string{}, b.RequireChecks...)
	}
	if SkipSteps == nil && b.Skip != nil {
		SkipSteps = append([]string{}, b.Skip...)
	}
	if OnlySteps == nil && b.Only != nil {
		OnlySteps = append([]string{}, b.Only...)
	}
	if KeepFiles == nil && b.Keep != nil {
		KeepFiles = append([]string{}, b.Keep...)
	}
	if len(PolicyChecks) == 0 && len(b.BotPolicyChecks) > 0 {
		PolicyChecks = append([]PolicyCheck{}, b.BotPolicyChecks...)
	}
	if AppAuditPolicy == nil {
		AppAuditPolicy = cloneAppAudit(b.AppAudit)
	}
	if b.RequireBranchUpToDate != nil && !Explicit(branchUpToDateFlag) && !BranchUpToDateSet {
		BranchUpToDate = *b.RequireBranchUpToDate
		BranchUpToDateSet = true
	}
	applyBaselineBools(b)
	return nil
}

// FromFile is the --from path for apply/audit.
var FromFile string

func readBaselineBytes(path string) ([]byte, error) {
	clean, err := regularFile(path)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(clean) // #nosec G304 -- path is a regular file the operator named
	if err != nil {
		return nil, fmt.Errorf("read baseline %s: %w", path, err)
	}
	return raw, nil
}

// CreateBaselineFile creates path with 0600 so the baseline is not world-readable.
func CreateBaselineFile(path string) (*os.File, error) {
	clean, err := cleanPath(path)
	if err != nil {
		return nil, err
	}
	return os.OpenFile(clean, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600) // #nosec G304 -- operator-named output
}

func regularFile(path string) (string, error) {
	clean, err := cleanPath(path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(clean)
	if err != nil {
		return "", fmt.Errorf("read baseline %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("read baseline %s: not a regular file", path)
	}
	return clean, nil
}

func cleanPath(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", fmt.Errorf("baseline path is empty")
	}
	return filepath.Clean(path), nil
}
