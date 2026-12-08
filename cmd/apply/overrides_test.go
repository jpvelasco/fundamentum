package apply

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jpvelasco/fundamentum/internal/github"
	"github.com/jpvelasco/fundamentum/internal/overrides"
	"github.com/jpvelasco/fundamentum/internal/wizard"
)

func TestFileItemActionSkipsReviewedOverride(t *testing.T) {
	const path = ".github/dependabot.yml"
	live := "updates: [custom]\n"
	for _, tc := range []struct {
		name, pin string
		want      wizard.Action
	}{
		{"reviewed override is left alone", overrides.Hash([]byte(live)), wizard.ActionSkip},
		{"edited after review is updated", overrides.Hash([]byte("older\n")), wizard.ActionUpdate},
		{"no override is updated", "", wizard.ActionUpdate},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{path: live}
			if tc.pin != "" {
				files[overrides.Path] = path + " " + tc.pin + " # custom groups\n"
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, ok := files[strings.TrimPrefix(r.URL.Path, "/repos/o/r/contents/")]
				if !ok {
					http.NotFound(w, r)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]string{"content": base64.StdEncoding.EncodeToString([]byte(body)), "sha": "s"})
			}))
			defer srv.Close()
			c := github.NewClient("t", false).WithBaseURL(srv.URL)
			action, detail, err := fileItemAction(c, "o", "r", path, "updates: []\n")
			if err != nil || action != tc.want {
				t.Fatalf("action = %v, %v, want %v", action, err, tc.want)
			}
			if tc.want == wizard.ActionSkip && !strings.Contains(detail, "intentional override (custom groups)") {
				t.Errorf("detail = %q, want the override reason", detail)
			}
		})
	}
}
