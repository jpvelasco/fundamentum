package github

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestOverridesCachedPerRepo(t *testing.T) {
	reads := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads++
		_ = json.NewEncoder(w).Encode(map[string]string{"content": base64.StdEncoding.EncodeToString([]byte("legacy-priority-labels ignore\n")), "sha": "s"})
	}))
	defer srv.Close()
	c := NewClient("t", false).WithBaseURL(srv.URL)
	for range 3 {
		set, err := c.Overrides("o", "r")
		if err != nil || !set.Ignored("legacy-priority-labels") {
			t.Fatalf("Overrides = %v, %v", set, err)
		}
	}
	if reads != 1 {
		t.Errorf("overrides file read %d times, want 1", reads)
	}
}

func TestOverridesAbsentAndErrors(t *testing.T) {
	missing := httptest.NewServer(http.NotFoundHandler())
	defer missing.Close()
	if set, err := NewClient("t", false).WithBaseURL(missing.URL).Overrides("o", "r"); err != nil || len(set) != 0 {
		t.Errorf("absent file = %v, %v, want empty set", set, err)
	}
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusInternalServerError) }))
	defer broken.Close()
	c := NewClient("t", false).WithBaseURL(broken.URL)
	c.retryDelay = func(int, time.Duration) time.Duration { return 0 }
	if _, err := c.Overrides("o", "r"); err == nil {
		t.Error("a failed read must surface")
	}
}
