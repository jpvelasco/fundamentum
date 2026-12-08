// Package piiscan runs the CI PII gate's scanner locally, so a pre-commit hook
// and the pii-gate check share one implementation and one allowlist.
package piiscan

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"

	"github.com/jpvelasco/fundamentum/internal/pii"
	"github.com/spf13/cobra"
)

// ErrFindings is returned when the scan found identifiers; the findings are
// already printed, so callers need not echo the error.
var ErrFindings = errors.New("pii-scan: identifier-shaped values found; scrub them or add reviewed exemptions")

// NewCmd returns the pii-scan subcommand.
func NewCmd() *cobra.Command {
	var staged bool
	cmd := &cobra.Command{
		Use:   "pii-scan [--staged | PATH...]",
		Short: "Scan local files with the CI PII gate's scanner and allowlist",
		Long: "Scan the working tree's tracked files (or only the named PATHs, or with --staged only the staged blobs) using the same shapes, exemptions, and " + pii.AllowlistPath + " as the pii-gate check. " +
			"Exits non-zero on findings or when the scan could not run. Output carries file:line and shape, never the value. Pre-commit hook: `fundamentum pii-scan --staged`.",
		RunE: func(cmd *cobra.Command, args []string) error {
			cmd.SilenceUsage = true
			if staged && len(args) > 0 {
				return errors.New("pass --staged or PATH arguments, not both")
			}
			return run(staged, args, cmd.OutOrStdout())
		},
	}
	cmd.Flags().BoolVar(&staged, "staged", false, "scan the staged blobs of added, copied, or modified files")
	return cmd
}

func run(staged bool, paths []string, out io.Writer) error {
	policy, err := loadPolicy()
	if err != nil {
		return err
	}
	read := os.ReadFile
	switch {
	case staged:
		if paths, err = gitPaths("diff", "--cached", "--name-only", "-z", "--diff-filter=ACM"); err != nil {
			return err
		}
		read = func(name string) ([]byte, error) { return gitOutput("show", ":"+name) }
	case len(paths) == 0:
		if paths, err = gitPaths("ls-files", "-z"); err != nil {
			return err
		}
	}
	count, err := pii.ScanFiles(paths, read, policy, out)
	if err != nil {
		return err
	}
	if count > 0 {
		return ErrFindings
	}
	_, _ = fmt.Fprintf(out, "pii-scan: %d file(s) clean\n", len(paths))
	return nil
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

func gitOutput(args ...string) ([]byte, error) {
	out, err := exec.Command("git", args...).Output() // #nosec G204 -- fixed git subcommands; only the staged path is interpolated after ":"
	if err != nil {
		return nil, fmt.Errorf("git %s failed; run inside a git work tree", args[0])
	}
	return out, nil
}

func gitPaths(args ...string) ([]string, error) {
	out, err := gitOutput(args...)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, p := range bytes.Split(out, []byte{0}) {
		if len(p) > 0 {
			paths = append(paths, string(p))
		}
	}
	return paths, nil
}
