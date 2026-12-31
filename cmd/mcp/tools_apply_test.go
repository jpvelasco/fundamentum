package mcp

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jpvelasco/fundamentum/internal/github"
)

func TestRun_ApplyToolRejected(t *testing.T) {
	resetGlobals(t)
	called := false
	newClient = func(token string, verbose bool) *github.Client {
		called = true
		return github.NewClient(token, verbose)
	}
	_, err := (&toolSet{}).run("apply", json.RawMessage(`{"repo":"owner/repo"}`))
	if err == nil || !strings.Contains(err.Error(), "unknown tool") || called {
		t.Fatalf("apply must be rejected before creating a client: %v", err)
	}
}

func TestServe_ToolsCallDispatch(t *testing.T) {
	resetGlobals(t)
	srv := mockGitHub(t)
	defer srv.Close()
	newClient = func(token string, verbose bool) *github.Client {
		return github.NewClient(token, verbose).WithBaseURL(srv.URL)
	}
	s := &server{tools: &toolSet{}}
	resps := serveRoundTrip(t, s,
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"audit","arguments":{"repo":"owner/repo"}}}`,
	)
	if len(resps) != 1 {
		t.Fatalf("responses = %d, want 1", len(resps))
	}
	// The mock repo has no protect-main, so audit FAILs — the tool must
	// surface that as isError content, never as a JSON-RPC protocol error.
	if resps[0].Error != nil {
		t.Fatalf("tools/call returned protocol error: %+v", resps[0].Error)
	}
	var result struct {
		IsError bool `json:"isError"`
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	b, _ := json.Marshal(resps[0].Result)
	if err := json.Unmarshal(b, &result); err != nil {
		t.Fatalf("result: %v", err)
	}
	if !result.IsError {
		t.Errorf("audit against unprotected repo must be isError; got: %v", result.Content)
	}
	if len(result.Content) == 0 || !strings.Contains(result.Content[0].Text, "audit failed") || !strings.Contains(result.Content[0].Text, "protect-main") {
		t.Errorf("tools/call audit content: %+v", result.Content)
	}
}

func TestServe_ToolsCallUnknownToolIsErrorContent(t *testing.T) {
	resetGlobals(t)
	s := &server{tools: &toolSet{}}
	resps := serveRoundTrip(t, s,
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"nope","arguments":{"repo":"owner/repo"}}}`,
		`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"apply","arguments":{"repo":"owner/repo"}}}`,
	)
	if len(resps) != 2 {
		t.Fatalf("responses = %d, want 2", len(resps))
	}
	for _, response := range resps {
		if response.Error != nil {
			t.Fatalf("unknown tool must be isError content, not protocol error: %+v", response)
		}
		var result struct {
			IsError bool `json:"isError"`
		}
		b, _ := json.Marshal(response.Result)
		_ = json.Unmarshal(b, &result)
		if !result.IsError {
			t.Errorf("unknown tool result = %+v, want isError", result)
		}
	}
}
