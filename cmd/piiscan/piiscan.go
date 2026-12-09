// Package piiscan runs the CI PII gate's scanner locally, so a pre-commit hook
// and the pii-gate check share one implementation and one allowlist.
package piiscan

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/jpvelasco/fundamentum/internal/pii"
	"github.com/spf13/cobra"
)

// ErrFindings is returned when the scan found identifiers; the findings are
// already printed, so callers need not echo the error.
var ErrFindings = errors.New("pii-scan: identifier-shaped values found; scrub them or add reviewed exemptions")

// NewCmd returns the pii-scan subcommand.
func NewCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "pii-scan [PATH...]",
		Short: "Scan local files with the CI PII gate's scanner and allowlist",
		Long: "Scan the named files and directories (default: the current directory) using the same shapes, exemptions, and " + pii.AllowlistPath + " as the pii-gate check. " +
			"Run it from the repository root so paths match the allowlist's path globs. .git is skipped; symlinks are not followed. " +
			"Exits non-zero on findings or when the scan could not run. Output carries file:line and shape, never the value. " +
			"Pre-commit hook: `git diff --cached --name-only -z --diff-filter=ACMR | xargs -0 -r fundamentum pii-scan` (-r keeps GNU xargs from scanning the whole tree when nothing is staged; modern BSD xargs ignores it).",
		RunE: func(cmd *cobra.Command, args []string) error {
			cmd.SilenceUsage = true
			return run(args, cmd.OutOrStdout())
		},
	}
}

func run(roots []string, out io.Writer) error {
	policy, err := loadPolicy()
	if err != nil {
		return err
	}
	if len(roots) == 0 {
		roots = []string{"."}
	}
	paths, err := collect(roots)
	if err != nil {
		return err
	}
	count, err := pii.ScanFiles(paths, os.ReadFile, policy, out)
	if err != nil {
		return err
	}
	if count > 0 {
		return ErrFindings
	}
	_, _ = fmt.Fprintf(out, "pii-scan: %d file(s) clean\n", len(paths))
	return nil
}

// collect expands roots into slash-separated regular-file paths. Directories
// are walked without entering .git; symlinks and other non-regular entries are
// skipped (the CI helper scans blobs, so there is nothing to follow).
func collect(roots []string) ([]string, error) {
	var paths []string
	seen := map[string]bool{}
	for _, root := range roots {
		// Clean so a root like ./docs/a.md matches the tree path CI sees, and
		// overlapping roots cannot scan (and count) a file twice.
		err := filepath.WalkDir(filepath.Clean(root), func(p string, d fs.DirEntry, err error) error {
			switch {
			case err != nil:
				return fmt.Errorf("cannot read %s", pii.SafePath(p))
			case d.IsDir() && d.Name() == ".git":
				return filepath.SkipDir
			case d.Type().IsRegular():
				if name := filepath.ToSlash(p); !seen[name] {
					seen[name] = true
					paths = append(paths, name)
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return paths, nil
}

// loadPolicy reads the working-tree allowlist; an absent file is an empty
// policy, exactly as the CI helper treats a tree without one.
func loadPolicy() (pii.Policy, error) {
	body, err := os.ReadFile(pii.AllowlistPath)
	if errors.Is(err, os.ErrNotExist) {
		return pii.Policy{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cannot read %s: %w", pii.AllowlistPath, err)
	}
	return pii.ParsePolicy(body, pii.AllowlistPath)
}
