// Package pinsync compares action pins in live and embedded workflows.
package pinsync

import (
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	LiveDir     = ".github/workflows"
	TemplateDir = "internal/templatefs/templates/dotgithub/workflows"
	Command     = "go run ./tools/pinsync"
)

var (
	actionRef = regexp.MustCompile(`^([^/@\s]+/[^/@\s]+)(?:/[^@\s]+)?@([0-9a-f]{40})$`)
	version   = regexp.MustCompile(`^#[ \t]*(v[0-9][A-Za-z0-9.+-]*)[ \t]*$`)
	// These actions are used only by language or visibility-specific templates.
	unmanaged = map[string]string{
		"dtolnay/rust-toolchain": "Rust templates have no live Rust workflow",
		"k1low/octocov-action":   "private coverage has no live octocov workflow",
	}
	// Any intentional difference must name the exact template, action, and SHA.
	exceptions = map[exception]string{}
)

type exception struct {
	path   string
	action string
	sha    string
}

type reference struct {
	action  string
	value   string
	sha     string
	tag     string
	comment string
	path    string
	line    int
}

type file struct {
	path string
	body []byte
	refs []reference
}

func readFiles(root fs.FS, dir string) ([]file, error) {
	entries, err := fs.ReadDir(root, dir)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", dir, err)
	}
	var result []file
	for _, entry := range entries {
		if entry.IsDir() || (!strings.HasSuffix(entry.Name(), ".yml") && !strings.HasSuffix(entry.Name(), ".yaml")) {
			continue
		}
		path := dir + "/" + entry.Name()
		body, err := fs.ReadFile(root, path)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", path, err)
		}
		var doc yaml.Node
		if err := yaml.Unmarshal(body, &doc); err != nil {
			return nil, fmt.Errorf("parse %s: %w", path, err)
		}
		var validated any
		if err := doc.Decode(&validated); err != nil {
			return nil, fmt.Errorf("parse %s: %w", path, err)
		}
		f := file{path: path, body: body}
		if err := collectWorkflow(&doc, path, &f.refs); err != nil {
			return nil, err
		}
		result = append(result, f)
	}
	if len(result) == 0 {
		return nil, fmt.Errorf("no workflow files found in %s", dir)
	}
	return result, nil
}

func field(node *yaml.Node, key string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i+1]
		}
	}
	return nil
}

func collectWorkflow(doc *yaml.Node, path string, refs *[]reference) error {
	if len(doc.Content) != 1 {
		return fmt.Errorf("%s: invalid workflow document", path)
	}
	jobs := field(doc.Content[0], "jobs")
	if jobs == nil || jobs.Kind != yaml.MappingNode {
		return fmt.Errorf("%s: missing or unsupported jobs mapping", path)
	}
	for i := 1; i < len(jobs.Content); i += 2 {
		job := jobs.Content[i]
		if job.Kind != yaml.MappingNode {
			return fmt.Errorf("%s:%d: unsupported job", path, job.Line)
		}
		if err := collectRef(field(job, "uses"), path, refs); err != nil {
			return err
		}
		steps := field(job, "steps")
		if steps == nil {
			continue
		}
		if steps.Kind != yaml.SequenceNode {
			return fmt.Errorf("%s:%d: unsupported steps", path, steps.Line)
		}
		for _, step := range steps.Content {
			if step.Kind != yaml.MappingNode {
				return fmt.Errorf("%s:%d: unsupported step", path, step.Line)
			}
			if err := collectRef(field(step, "uses"), path, refs); err != nil {
				return err
			}
		}
	}
	return nil
}

func collectRef(value *yaml.Node, path string, refs *[]reference) error {
	if value == nil {
		return nil
	}
	if value.Kind != yaml.ScalarNode {
		return fmt.Errorf("%s:%d: unsupported uses value", path, value.Line)
	}
	if strings.HasPrefix(value.Value, "./") || strings.HasPrefix(value.Value, "docker://") {
		return nil
	}
	match := actionRef.FindStringSubmatch(value.Value)
	if match == nil {
		return fmt.Errorf("%s:%d: action %q is not pinned to a full SHA", path, value.Line, value.Value)
	}
	tag := ""
	if comment := version.FindStringSubmatch(value.LineComment); comment != nil {
		tag = comment[1]
	}
	*refs = append(*refs, reference{
		action: strings.ToLower(match[1]), value: value.Value,
		sha: match[2], tag: tag, comment: value.LineComment, path: path, line: value.Line,
	})
	return nil
}

// Changes returns the template files that need synchronization and diagnostics.
// It rejects ambiguous live pins and unmanaged actions without a recorded reason.
func Changes(root fs.FS) (map[string][]byte, []string, error) {
	live, err := readFiles(root, LiveDir)
	if err != nil {
		return nil, nil, err
	}
	templates, err := readFiles(root, TemplateDir)
	if err != nil {
		return nil, nil, err
	}
	sources := map[string]reference{}
	for _, f := range live {
		for _, ref := range f.refs {
			old, ok := sources[ref.action]
			if ok && old.sha != ref.sha {
				return nil, nil, fmt.Errorf("%s has conflicting live pins in %s:%d and %s:%d", ref.action, old.path, old.line, ref.path, ref.line)
			}
			if ok && old.tag != "" && ref.tag != "" && old.tag != ref.tag {
				return nil, nil, fmt.Errorf("%s has conflicting live version comments in %s:%d and %s:%d", ref.action, old.path, old.line, ref.path, ref.line)
			}
			if !ok || (old.tag == "" && ref.tag != "") {
				sources[ref.action] = ref
			}
		}
	}
	for action := range unmanaged {
		if _, ok := sources[action]; ok {
			return nil, nil, fmt.Errorf("unmanaged exception for %s is stale: a live source exists", action)
		}
	}
	seenUnmanaged := map[string]bool{}
	seenExceptions := map[exception]bool{}
	changes := map[string][]byte{}
	var diagnostics []string
	for _, f := range templates {
		lines := strings.Split(string(f.body), "\n")
		codeqlSHA := ""
		for _, ref := range f.refs {
			if ref.action == "github/codeql-action" {
				if codeqlSHA != "" && codeqlSHA != ref.sha {
					diagnostics = append(diagnostics, fmt.Sprintf("%s: github/codeql-action subactions use different SHAs", f.path))
				}
				codeqlSHA = ref.sha
			}
			src, ok := sources[ref.action]
			if !ok {
				if unmanaged[ref.action] == "" {
					return nil, nil, fmt.Errorf("%s:%d: %s has no live source or documented exception", ref.path, ref.line, ref.action)
				}
				seenUnmanaged[ref.action] = true
				continue
			}
			if src.sha == ref.sha {
				continue
			}
			ex := exception{path: ref.path, action: ref.action, sha: ref.sha}
			if reason, ok := exceptions[ex]; ok {
				if strings.TrimSpace(reason) == "" || ref.action == "github/codeql-action" {
					return nil, nil, fmt.Errorf("%s:%d: invalid exception for %s", ref.path, ref.line, ref.action)
				}
				seenExceptions[ex] = true
				continue
			}
			diagnostics = append(diagnostics, fmt.Sprintf("%s: %s:%d has %s; %s:%d has %s; run %s",
				ref.action, ref.path, ref.line, ref.sha, src.path, src.line, src.sha, Command))
			line := lines[ref.line-1]
			if strings.Count(line, ref.value) != 1 {
				return nil, nil, fmt.Errorf("%s:%d: cannot safely update action reference", ref.path, ref.line)
			}
			line = strings.Replace(line, ref.value, strings.Replace(ref.value, ref.sha, src.sha, 1), 1)
			if (src.tag == "") != (ref.tag == "") || (ref.tag == "" && ref.comment != "") {
				return nil, nil, fmt.Errorf("%s:%d: cannot safely update version comment for %s", ref.path, ref.line, ref.action)
			}
			if src.tag != "" {
				comment := strings.LastIndex(line, "#")
				if comment < 0 {
					return nil, nil, fmt.Errorf("%s:%d: cannot safely update version comment", ref.path, ref.line)
				}
				line = line[:comment] + strings.Replace(line[comment:], ref.tag, src.tag, 1)
			}
			lines[ref.line-1] = line
		}
		if updated := strings.Join(lines, "\n"); updated != string(f.body) {
			changes[f.path] = []byte(updated)
		}
	}
	for action := range unmanaged {
		if !seenUnmanaged[action] {
			return nil, nil, fmt.Errorf("unmanaged exception for %s is stale: template action is absent", action)
		}
	}
	for ex := range exceptions {
		if !seenExceptions[ex] {
			return nil, nil, fmt.Errorf("stale pin exception for %s in %s", ex.action, ex.path)
		}
	}
	sort.Strings(diagnostics)
	return changes, diagnostics, nil
}
