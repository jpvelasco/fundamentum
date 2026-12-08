package audit

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jpvelasco/fundamentum/internal/github"
	"github.com/jpvelasco/fundamentum/internal/overrides"
)

func contentsServer(t *testing.T, files map[string]string) *github.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := files[strings.TrimPrefix(r.URL.Path, "/repos/o/r/contents/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"content": base64.StdEncoding.EncodeToString([]byte(body)), "sha": "s"})
	}))
	t.Cleanup(srv.Close)
	return github.NewClient("t", false).WithBaseURL(srv.URL)
}

func TestDriftCheckHonorsReviewedOverrides(t *testing.T) {
	const path = ".github/dependabot.yml"
	live := "updates: [custom]\n"
	for _, tc := range []struct {
		name      string
		overrides string
		files     map[string]string
		want      status
		detail    string
	}{
		{"unrecorded drift tells how to record it", "", map[string]string{path: live}, statusWarn, overrides.Path},
		{"reviewed override passes", path + " " + overrides.Hash([]byte(live)) + " # custom groups\n", map[string]string{path: live}, statusPass, "intentional override (custom groups)"},
		{"edited after review warns", path + " " + overrides.Hash([]byte("older\n")) + "\n", map[string]string{path: live}, statusWarn, "changed since its override was reviewed"},
		{"malformed overrides file is surfaced", path + "\n", map[string]string{path: live}, statusWarn, "line 1"},
		{"live file vanished", "", map[string]string{}, statusWarn, "content differs"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{}
			for k, v := range tc.files {
				files[k] = v
			}
			if tc.overrides != "" {
				files[overrides.Path] = tc.overrides
			}
			got := driftCheck(contentsServer(t, files), "o", "r", path, "content differs from template (+1/-1)")
			if got.Status != tc.want || !strings.Contains(got.Detail, tc.detail) {
				t.Errorf("driftCheck = %+v, want %v containing %q", got, tc.want, tc.detail)
			}
		})
	}
}
