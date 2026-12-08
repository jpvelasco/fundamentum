package github

import (
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// EmittedChecks is the set of status-check names a group of workflow files
// reports on a pull request. Exact is false when any name could not be
// resolved statically (reusable workflows, matrix include/exclude or
// expression matrices, unresolved expressions, unparsable YAML); callers must
// then treat "absent from Names" as unknown rather than as proof of absence.
type EmittedChecks struct {
	Names map[string]bool
	Exact bool
}

// Missing returns the wanted contexts that no workflow emits, in input order.
func (e EmittedChecks) Missing(wanted []string) []string {
	var out []string
	for _, w := range wanted {
		if !e.Names[w] {
			out = append(out, w)
		}
	}
	return out
}

type checkJob struct {
	Name     string    `yaml:"name"`
	Uses     string    `yaml:"uses"`
	Strategy yaml.Node `yaml:"strategy"`
}

var matrixRef = regexp.MustCompile(`\$\{\{\s*matrix\.([A-Za-z0-9_-]+)\s*\}\}`)

// WorkflowChecks computes the check names the given workflow files (path →
// body) emit: the job `name:` (default: the job id), expanded over a plain
// list-valued matrix. A matrix job without a name reports as
// "id (value, value)" in matrix key order, like GitHub.
func WorkflowChecks(files map[string]string) EmittedChecks {
	out := EmittedChecks{Names: map[string]bool{}, Exact: true}
	for _, body := range files {
		var wf struct {
			Jobs yaml.Node `yaml:"jobs"`
		}
		if err := yaml.Unmarshal([]byte(body), &wf); err != nil || wf.Jobs.Kind != yaml.MappingNode {
			out.Exact = false
			continue
		}
		for i := 0; i+1 < len(wf.Jobs.Content); i += 2 {
			var job checkJob
			if err := wf.Jobs.Content[i+1].Decode(&job); err != nil {
				out.Exact = false
				continue
			}
			names, ok := jobCheckNames(wf.Jobs.Content[i].Value, job)
			if !ok {
				out.Exact = false
			}
			for _, n := range names {
				out.Names[n] = true
			}
		}
	}
	return out
}

func jobCheckNames(id string, job checkJob) ([]string, bool) {
	if job.Uses != "" {
		return nil, false
	}
	keys, combos, ok := matrixCombos(job.Strategy)
	if !ok {
		return nil, false
	}
	template := job.Name
	if template == "" {
		template = id
		if len(keys) > 0 {
			template += " (" + strings.Join(placeholders(keys), ", ") + ")"
		}
	}
	var names []string
	for _, combo := range combos {
		name := matrixRef.ReplaceAllStringFunc(template, func(m string) string {
			return combo[matrixRef.FindStringSubmatch(m)[1]]
		})
		if strings.Contains(name, "${{") {
			return nil, false
		}
		names = append(names, name)
	}
	return names, true
}

func placeholders(keys []string) []string {
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = "${{ matrix." + k + " }}"
	}
	return out
}

// matrixCombos expands a plain matrix (list-valued keys only) into its
// cross product. No strategy yields one empty combination. include/exclude
// and expression-valued matrices are reported as not statically resolvable.
func matrixCombos(strategy yaml.Node) (keys []string, combos []map[string]string, ok bool) {
	combos = []map[string]string{{}}
	if strategy.Kind == 0 {
		return nil, combos, true
	}
	var matrix *yaml.Node
	if strategy.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(strategy.Content); i += 2 {
			if strategy.Content[i].Value == "matrix" {
				matrix = strategy.Content[i+1]
			}
		}
	}
	if matrix == nil {
		return nil, combos, true
	}
	if matrix.Kind != yaml.MappingNode {
		return nil, nil, false
	}
	for i := 0; i+1 < len(matrix.Content); i += 2 {
		key, values := matrix.Content[i].Value, matrix.Content[i+1]
		if key == "include" || key == "exclude" || values.Kind != yaml.SequenceNode {
			return nil, nil, false
		}
		keys = append(keys, key)
		var next []map[string]string
		for _, combo := range combos {
			for _, v := range values.Content {
				c := map[string]string{key: v.Value}
				for k, val := range combo {
					c[k] = val
				}
				next = append(next, c)
			}
		}
		combos = next
	}
	return keys, combos, true
}
