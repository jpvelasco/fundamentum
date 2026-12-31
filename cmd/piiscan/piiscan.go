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
	var manifestPath, batchPath string
	cmd := &cobra.Command{
		Use:   "pii-scan [PATH...]",
		Short: "Scan local files with the CI PII gate's scanner and allowlist",
		Long: "Scan the named files and directories (default: the current directory) using the same shapes, exemptions, and " + pii.AllowlistPath + " as the pii-gate check. " +
			"Run it from the repository root so paths match the allowlist's path globs. .git is skipped; symlinks are not followed. " +
			"Exits non-zero on findings or when the scan could not run. Output carries file:line and shape, never the value. " +
			"For a pre-commit hook, scan staged Git blobs using the manifest and batch procedure in the README; scanning paths reads the working tree instead.",
		RunE: func(cmd *cobra.Command, args []string) error {
			cmd.SilenceUsage = true
			if cmd.Flags().Changed("manifest") || cmd.Flags().Changed("batch") {
				if manifestPath == "" || batchPath == "" || len(args) != 0 {
					return errors.New("--manifest and --batch must be supplied together without paths")
				}
				return runManifest(manifestPath, batchPath, cmd.OutOrStdout())
			}
			return run(args, cmd.OutOrStdout())
		},
	}
	cmd.Flags().StringVar(&manifestPath, "manifest", "", "Git tree manifest produced by git ls-tree -r -z")
	cmd.Flags().StringVar(&batchPath, "batch", "", "matching Git blob batch produced by git cat-file --batch")
	return cmd
}

func runManifest(manifestPath, batchPath string, out io.Writer) error {
	manifest, err := os.Open(manifestPath) // #nosec G304 -- operator-named input
	if err != nil {
		return errors.New("cannot open tracked-tree manifest")
	}
	defer func() { _ = manifest.Close() }()
	batch, err := os.Open(batchPath) // #nosec G304 -- operator-named input
	if err != nil {
		return errors.New("cannot open tracked blobs")
	}
	defer func() { _ = batch.Close() }()
	switch pii.Run(manifest, batch, out) {
	case 0:
		return nil
	case 1:
		return ErrFindings
	default:
		return errors.New("pii-scan: invalid or incomplete tracked-tree input")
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
