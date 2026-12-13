package github

import (
	"net/http"
	"testing"
)

func TestIsSecurityFeatureUnavailable(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"code scanning not enabled", &HTTPError{StatusCode: http.StatusForbidden, Msg: `403 Forbidden: {"message":"Code scanning is not enabled for this repository. Please enable code scanning in the repository settings."}`}, true},
		{"advanced security must be enabled", &HTTPError{StatusCode: http.StatusForbidden, Msg: `403 Forbidden: Advanced Security must be enabled for this repository to use code scanning`}, true},
		{"code security or GHAS must be enabled", &HTTPError{StatusCode: http.StatusForbidden, Msg: `403 Forbidden: GitHub Code Security or GitHub Advanced Security must be enabled for this repository to use code scanning`}, true},
		{"token scope", &HTTPError{StatusCode: http.StatusForbidden, Msg: "403 Forbidden: Resource not accessible by personal access token"}, false},
		{"integration scope", &HTTPError{StatusCode: http.StatusForbidden, Msg: "403 Forbidden: Resource not accessible by integration"}, false},
		{"admin rights", &HTTPError{StatusCode: http.StatusForbidden, Msg: "403 Forbidden: Must have admin rights to Repository."}, false},
		{"saml enforcement", &HTTPError{StatusCode: http.StatusForbidden, Msg: "403 Forbidden: SAML enforcement requires SAML authentication"}, false},
		{"rate limited", &HTTPError{StatusCode: http.StatusForbidden, RateLimited: true, Msg: "403 Forbidden: API rate limit exceeded"}, false},
		{"404", &HTTPError{StatusCode: http.StatusNotFound, Msg: "404 Not Found"}, false},
		{"500", &HTTPError{StatusCode: http.StatusInternalServerError, Msg: "500 Internal Server Error"}, false},
		{"upgrade to github", &HTTPError{StatusCode: http.StatusForbidden, Msg: "403 Forbidden: Upgrade to GitHub Pro or make this repository public to enable this feature."}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsSecurityFeatureUnavailable(tt.err); got != tt.want {
				t.Errorf("IsSecurityFeatureUnavailable(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}

func TestIsPlanGated(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"branch protection gated", &HTTPError{StatusCode: http.StatusForbidden, Msg: "403 Forbidden: Upgrade to GitHub Pro or make this repository public to enable this feature."}, true},
		{"security feature gated", &HTTPError{StatusCode: http.StatusForbidden, Msg: `403 Forbidden: Code scanning is not enabled for this repository.`}, true},
		{"token scope", &HTTPError{StatusCode: http.StatusForbidden, Msg: "403 Forbidden: Resource not accessible by personal access token"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsPlanGated(tt.err); got != tt.want {
				t.Errorf("IsPlanGated(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}