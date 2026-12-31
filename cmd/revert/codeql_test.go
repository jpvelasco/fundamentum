package revert

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jpvelasco/fundamentum/internal/github"
)

func TestRevertRestoresCodeQLDefaultSetup(t *testing.T) {
	tests := []struct {
		name        string
		prior       bool
		current     string
		unavailable bool
		mode        Mode
		patchStatus int
		wantPatch   string
		wantErr     bool
	}{
		{name: "disable", current: "configured", mode: ModeSettings, wantPatch: "not-configured"},
		{name: "enable", prior: true, current: "not-configured", mode: ModeSettings, wantPatch: "configured"},
		{name: "already enabled", prior: true, current: "configured", mode: ModeSettings},
		{name: "already disabled", current: "not-configured", mode: ModeSettings},
		{name: "unavailable", current: "configured", unavailable: true, mode: ModeSettings},
		{name: "files only", current: "configured", mode: ModeFiles},
		{name: "patch rejected", current: "configured", mode: ModeSettings, patchStatus: http.StatusForbidden, wantPatch: "not-configured", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reads, patches := 0, 0
			var state string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/repos/o/r/code-scanning/default-setup" {
					if r.Method == http.MethodGet {
						reads++
						_ = json.NewEncoder(w).Encode(map[string]string{"state": tt.current})
						return
					}
					patches++
					var body struct {
						State string `json:"state"`
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					state = body.State
					if tt.patchStatus != 0 {
						w.WriteHeader(tt.patchStatus)
					} else {
						w.WriteHeader(http.StatusAccepted)
					}
					return
				}
				w.WriteHeader(http.StatusOK)
			}))
			defer srv.Close()
			snap := &Snapshot{Security: SecurityState{
				DependabotAlerts: true, AutomatedFixes: true, SecretScanning: true,
				PushProtection: true, CodeQLDefaultSetup: tt.prior,
			}}
			if tt.unavailable {
				snap.Unavailable = []string{UnavailableCodeScanning}
			}
			err := execute(github.NewClient("test", false).WithBaseURL(srv.URL), "o", "r", snap, tt.mode, io.Discard)
			if (err != nil) != tt.wantErr {
				t.Fatalf("execute error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.unavailable || tt.mode == ModeFiles {
				if reads != 0 || patches != 0 {
					t.Fatalf("unexpected CodeQL requests: reads=%d patches=%d", reads, patches)
				}
			} else if reads != 1 || state != tt.wantPatch || (patches != 0) != (tt.wantPatch != "") {
				t.Fatalf("reads=%d patches=%d state=%q, want state=%q", reads, patches, state, tt.wantPatch)
			}
		})
	}
}
