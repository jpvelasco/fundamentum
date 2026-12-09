package github

import (
	"sort"

	"gopkg.in/yaml.v3"
)

// UntimedJobs lists "path:job" for every job in the given workflow files that
// sets no timeout-minutes, so GitHub's 6-hour default would let a stalled
// runner hold a merge. Reusable-workflow calls (`uses:` at job level) are
// exempt — GitHub rejects timeout-minutes there — and unparsable files are
// skipped (their check names already report as unverifiable).
func UntimedJobs(files map[string]string) []string {
	var out []string
	for path, body := range files {
		var wf struct {
			Jobs map[string]struct {
				Uses    string `yaml:"uses"`
				Timeout any    `yaml:"timeout-minutes"`
			} `yaml:"jobs"`
		}
		if yaml.Unmarshal([]byte(body), &wf) != nil {
			continue
		}
		for id, job := range wf.Jobs {
			if job.Uses == "" && job.Timeout == nil {
				out = append(out, path+":"+id)
			}
		}
	}
	sort.Strings(out)
	return out
}
