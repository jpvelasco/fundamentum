package github

import (
	"reflect"
	"testing"
)

func TestUntimedJobs(t *testing.T) {
	files := map[string]string{
		".github/workflows/ci.yml": "jobs:\n  lint:\n    runs-on: ubuntu-latest\n  test:\n    runs-on: ubuntu-latest\n    timeout-minutes: 30\n  expr:\n    runs-on: ubuntu-latest\n    timeout-minutes: ${{ fromJSON('15') }}\n",
		".github/workflows/reuse.yml": "jobs:\n  call:\n    uses: org/repo/.github/workflows/x.yml@main\n",
		".github/workflows/bad.yml":   "jobs: [",
	}
	want := []string{".github/workflows/ci.yml:lint"}
	if got := UntimedJobs(files); !reflect.DeepEqual(got, want) {
		t.Errorf("UntimedJobs = %v, want %v", got, want)
	}
	if got := UntimedJobs(nil); len(got) != 0 {
		t.Errorf("no workflows = %v, want none", got)
	}
}
