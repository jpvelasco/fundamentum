package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jpvelasco/fundamentum/internal/pinsync"
	"gopkg.in/yaml.v3"
)

var (
	oldSHA = strings.Repeat("a", 40)
	newSHA = strings.Repeat("b", 40)
)

func TestPinOnly(t *testing.T) {
	tests := []struct {
		name, before, after string
		want                bool
	}{
		{"pin and version", "- uses: actions/example@" + oldSHA + "  # v1\n", "- uses: actions/example@" + newSHA + "  # v2\n", true},
		{"subaction", "uses: github/codeql-action/init@" + oldSHA, "uses: github/codeql-action/init@" + newSHA, true},
		{"different action", "uses: actions/example@" + oldSHA, "uses: other/example@" + newSHA, false},
		{"added command", "uses: actions/example@" + oldSHA, "uses: actions/example@" + newSHA + "\nrun: bad", false},
		{"changed command", "run: hello", "run: bad", false},
		{"unversioned comment", "uses: actions/example@" + oldSHA + " # pinned", "uses: actions/example@" + newSHA + " # pinned", false},
		{"floating ref", "uses: actions/example@v1", "uses: actions/example@v2", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := pinOnly([]byte(tt.before), []byte(tt.after)); got != tt.want {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestPathsAreLimitedToWorkflowFiles(t *testing.T) {
	for _, name := range []string{
		"../.github/workflows/ci.yml", ".github/workflows/../secrets.yml",
		".github/workflows/sub/ci.yml", ".github/workflows/ci.yml/../evil.yml",
		"internal/templatefs/templates/dotgithub/workflows/../../other.yml",
	} {
		if workflowPath(name) || templatePath(name) {
			t.Errorf("accepted unsafe path %q", name)
		}
	}
	if !workflowPath(".github/workflows/ci.yml") || !templatePath(pinsync.TemplateDir+"/public_ci.yml") {
		t.Fatal("rejected valid workflow paths")
	}
}

func validPull() pull {
	p := pull{Number: 123, State: "open"}
	p.User.Login = "dependabot[bot]"
	p.Base = ref{Ref: "main", SHA: oldSHA, Repo: repo{FullName: repository}}
	p.Head = ref{Ref: "dependabot/github_actions/example", SHA: newSHA, Repo: repo{FullName: repository}}
	return p
}

func TestCheckPullRejectsStaleOrUntrustedPR(t *testing.T) {
	p := validPull()
	if err := checkPull(p, p.Number, p.Head.SHA, p.Head.Ref); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name   string
		change func(*pull)
	}{
		{"head moved", func(p *pull) { p.Head.SHA = oldSHA }},
		{"fork", func(p *pull) { p.Head.Repo.FullName = "someone/fork" }},
		{"closed", func(p *pull) { p.State = "closed" }},
		{"wrong author", func(p *pull) { p.User.Login = "someone" }},
		{"wrong base", func(p *pull) { p.Base.Ref = "other" }},
		{"unexpected branch", func(p *pull) { p.Head.Ref = "main" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := p
			tt.change(&got)
			if err := checkPull(got, p.Number, p.Head.SHA, p.Head.Ref); err == nil {
				t.Fatal("accepted unsafe PR")
			}
		})
	}
}

func TestWriteCommitUsesExpectedHeadAndRejectsStalePR(t *testing.T) {
	p := validPull()
	state := prepared{Number: p.Number, Head: p.Head.SHA, Branch: p.Head.Ref, Additions: []addition{{Path: pinsync.TemplateDir + "/ci.yml", Contents: "eA=="}}}
	calls := 0
	stale := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/" + repository + "/pulls/123":
			if r.Header.Get("Authorization") != "Bearer read-token" {
				t.Error("PR lookup did not use the read token")
			}
			current := p
			if stale {
				current.Head.SHA = oldSHA
			}
			_ = json.NewEncoder(w).Encode(current)
		case "/graphql":
			if r.Header.Get("Authorization") != "Bearer write-token" {
				t.Error("commit did not use the App token")
			}
			calls++
			var raw map[string]any
			if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
				t.Error(err)
				return
			}
			variables, _ := raw["variables"].(map[string]any)
			input, _ := variables["input"].(map[string]any)
			changes, _ := input["fileChanges"].(map[string]any)
			additions, _ := changes["additions"].([]any)
			if len(additions) != 1 {
				t.Errorf("expected one file addition, got %v", additions)
			} else if item, ok := additions[0].(map[string]any); !ok ||
				item["path"] != state.Additions[0].Path || item["contents"] != state.Additions[0].Contents ||
				len(item) != 2 {
				t.Errorf("unexpected GraphQL file addition: %v", additions[0])
			}
			var request struct {
				Variables struct {
					Input struct {
						Expected string `json:"expectedHeadOid"`
						Branch   struct {
							Name string `json:"branchName"`
						} `json:"branch"`
					} `json:"input"`
				} `json:"variables"`
			}
			encoded, err := json.Marshal(raw)
			if err != nil {
				t.Error(err)
			} else if err := json.Unmarshal(encoded, &request); err != nil {
				t.Error(err)
			}
			if request.Variables.Input.Expected != p.Head.SHA || request.Variables.Input.Branch.Name != p.Head.Ref {
				t.Error("commit missing expected head or branch")
			}
			_, _ = fmt.Fprintf(w, `{"data":{"createCommitOnBranch":{"commit":{"oid":%q}}}}`, oldSHA)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	reader := api{client: server.Client(), url: server.URL, token: "read-token"}
	writer := api{client: server.Client(), url: server.URL, token: "write-token"}
	if err := writeCommit(context.Background(), reader, writer, state); err != nil {
		t.Fatal(err)
	}
	stale = true
	if err := writeCommit(context.Background(), reader, writer, state); err == nil || calls != 1 {
		t.Fatalf("stale PR attempted commit: err=%v calls=%d", err, calls)
	}
}

func TestWriteCommitReportsConcurrentRefUpdate(t *testing.T) {
	p := validPull()
	state := prepared{Number: p.Number, Head: p.Head.SHA, Branch: p.Head.Ref, Additions: []addition{{Path: pinsync.TemplateDir + "/ci.yml", Contents: "eA=="}}}
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/graphql" {
			calls++
			_, _ = fmt.Fprint(w, `{"errors":[{"message":"expected head does not match"}]}`)
			return
		}
		_ = json.NewEncoder(w).Encode(p)
	}))
	defer server.Close()
	a := api{client: server.Client(), url: server.URL, token: "test"}
	if err := writeCommit(context.Background(), a, a, state); err == nil || calls != 1 {
		t.Fatalf("concurrent update accepted: err=%v calls=%d", err, calls)
	}
}

func TestVerifyCommitsRejectsUntrustedOrChangedHeads(t *testing.T) {
	tests := []struct {
		name, response string
		wantErr        bool
	}{
		{"verified", fmt.Sprintf(`[{"sha":%q,"author":{"login":"dependabot[bot]"},"commit":{"verification":{"verified":true}}}]`, newSHA), false},
		{"stale", fmt.Sprintf(`[{"sha":%q,"author":{"login":"dependabot[bot]"},"commit":{"verification":{"verified":true}}}]`, oldSHA), true},
		{"human commit", fmt.Sprintf(`[{"sha":%q,"author":{"login":"someone"},"commit":{"verification":{"verified":true}}}]`, newSHA), true},
		{"unverified", fmt.Sprintf(`[{"sha":%q,"author":{"login":"dependabot[bot]"},"commit":{"verification":{"verified":false}}}]`, newSHA), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprint(w, tt.response)
			}))
			defer server.Close()
			a := api{client: server.Client(), url: server.URL, token: "test"}
			err := a.verifyCommits(context.Background(), 123, newSHA)
			if (err != nil) != tt.wantErr {
				t.Fatalf("got %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestWorkflowKeepsWritesDisabledAndRunsTrustedCode(t *testing.T) {
	raw, err := os.ReadFile("../../.github/workflows/sync-action-pins.yml")
	if err != nil {
		t.Fatal(err)
	}
	var workflow struct {
		On          map[string]any    `yaml:"on"`
		Permissions map[string]string `yaml:"permissions"`
		Jobs        map[string]struct {
			If          string `yaml:"if"`
			Environment string `yaml:"environment"`
			Steps       []struct {
				Uses string            `yaml:"uses"`
				If   string            `yaml:"if"`
				With map[string]string `yaml:"with"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &workflow); err != nil {
		t.Fatal(err)
	}
	job := workflow.Jobs["sync"]
	if _, ok := workflow.On["pull_request_target"]; !ok || job.Environment != "pin-sync" ||
		!strings.Contains(job.If, "vars.PIN_SYNC_ENABLED == 'true'") ||
		!strings.Contains(job.If, "github.actor == 'dependabot[bot]'") ||
		workflow.Permissions["contents"] != "read" || workflow.Permissions["pull-requests"] != "read" {
		t.Fatal("workflow lost its opt-in or read-only guards")
	}
	checkout, token := false, false
	for _, step := range job.Steps {
		if strings.HasPrefix(step.Uses, "actions/checkout@") {
			checkout = step.With["persist-credentials"] == "false" && step.With["fetch-depth"] == "0" && step.With["ref"] == ""
		}
		if strings.HasPrefix(step.Uses, "actions/create-github-app-token@") {
			token = step.If == "steps.prepare.outputs.changed == 'true'" && step.With["permission-contents"] == "write"
		}
	}
	if !checkout || !token {
		t.Fatal("trusted checkout or restricted conditional token is missing")
	}
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

type testTransport struct {
	target *url.URL
	base   http.RoundTripper
}

func (t testTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	copy := req.Clone(req.Context())
	copy.URL.Scheme = t.target.Scheme
	copy.URL.Host = t.target.Host
	return t.base.RoundTrip(copy)
}

func TestPrepareRejectsUnrelatedChangesAndSynchronizesPins(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, "init", "-q")
	runGit(t, dir, "config", "user.name", "Test")
	runGit(t, dir, "config", "user.email", "test@example.invalid")
	localPath := filepath.ToSlash(dir)
	if !strings.HasPrefix(localPath, "/") {
		localPath = "/" + localPath
	}
	localURL := (&url.URL{Scheme: "file", Path: localPath}).String()
	runGit(t, dir, "config", "url."+localURL+".insteadOf", remoteURL)
	livePath := pinsync.LiveDir + "/ci.yml"
	templatePath := pinsync.TemplateDir + "/ci.yml"
	live := "jobs:\n  x:\n    steps:\n      - uses: actions/example@" + oldSHA + " # v1\n"
	template := live + "      - uses: dtolnay/rust-toolchain@" + oldSHA + "\n      - uses: k1LoW/octocov-action@" + oldSHA + "\n"
	write := func(name, contents string) {
		t.Helper()
		file := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(livePath, live)
	write(templatePath, template)
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-qm", "base")
	base := runGit(t, dir, "rev-parse", "HEAD")
	write(livePath, strings.ReplaceAll(strings.ReplaceAll(live, oldSHA, newSHA), "v1", "v2"))
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-qm", "bump")
	head := runGit(t, dir, "rev-parse", "HEAD")
	p := validPull()
	p.Base.SHA, p.Head.SHA = base, head
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/commits") {
			_, _ = fmt.Fprintf(w, `[{"sha":%q,"author":{"login":"dependabot[bot]"},"commit":{"verification":{"verified":true}}}]`, p.Head.SHA)
			return
		}
		if r.URL.Path == "/graphql" {
			_, _ = fmt.Fprintf(w, `{"data":{"createCommitOnBranch":{"commit":{"oid":%q}}}}`, oldSHA)
			return
		}
		_ = json.NewEncoder(w).Encode(p)
	}))
	defer server.Close()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(cwd) })
	a := api{client: server.Client(), url: server.URL, token: "test"}
	result, err := prepare(context.Background(), a, event{Number: p.Number, PullRequest: p})
	if err != nil || len(result.Additions) != 1 || result.Additions[0].Path != templatePath {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	repeated, err := prepare(context.Background(), a, event{Number: p.Number, PullRequest: p})
	if err != nil || len(repeated.Additions) != 1 || repeated.Additions[0] != result.Additions[0] {
		t.Fatalf("prepare is not deterministic: result=%+v err=%v", repeated, err)
	}
	runner := t.TempDir()
	stateFile := filepath.Join(runner, "pinsync-state.json")
	eventFile := filepath.Join(runner, "event.json")
	outputFile := filepath.Join(runner, "output")
	eventJSON, err := json.Marshal(event{Number: p.Number, PullRequest: p})
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string][]byte{eventFile: eventJSON, outputFile: nil} {
		if err := os.WriteFile(name, content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for key, value := range map[string]string{
		"GITHUB_REPOSITORY": repository, "GITHUB_ACTOR": "dependabot[bot]",
		"GH_TOKEN": "test", "READ_TOKEN": "read", "RUNNER_TEMP": runner,
		"GITHUB_EVENT_PATH": eventFile, "GITHUB_OUTPUT": outputFile,
	} {
		t.Setenv(key, value)
	}
	target, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport, args := http.DefaultTransport, os.Args
	http.DefaultTransport = testTransport{target: target, base: transport}
	os.Args = []string{"pinsync-bot", "prepare", stateFile}
	t.Cleanup(func() {
		http.DefaultTransport = transport
		os.Args = args
	})
	main()
	output, err := os.ReadFile(outputFile)
	if err != nil || string(output) != "changed=true\n" {
		t.Fatalf("output=%q err=%v", output, err)
	}
	if err := run(context.Background(), []string{"commit", stateFile}); err != nil {
		t.Fatalf("commit prepared state: %v", err)
	}
	if err := run(context.Background(), []string{"prepare", stateFile}); err == nil {
		t.Fatal("expected refusal to overwrite prepared state")
	}
	if err := run(context.Background(), []string{"commit", filepath.Join(runner, "other")}); err == nil {
		t.Fatal("expected refusal of an unexpected state path")
	}
	write(livePath, strings.ReplaceAll(live, oldSHA, newSHA)+"      - run: bad\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-qm", "unexpected")
	p.Head.SHA = runGit(t, dir, "rev-parse", "HEAD")
	_, err = prepare(context.Background(), a, event{Number: p.Number, PullRequest: p})
	if err == nil || !strings.Contains(err.Error(), "beyond action pins") {
		t.Fatalf("expected unsafe diff rejection, got %v", err)
	}
	runGit(t, dir, "switch", "-c", "unexpected-file", head)
	write("unrelated.txt", "unexpected content\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-qm", "unexpected file")
	p.Head.SHA = runGit(t, dir, "rev-parse", "HEAD")
	_, err = prepare(context.Background(), a, event{Number: p.Number, PullRequest: p})
	if err == nil || !strings.Contains(err.Error(), "unexpected pull request change") {
		t.Fatalf("expected unrelated-file rejection, got %v", err)
	}
	runGit(t, dir, "switch", "-c", "already-aligned", base)
	write(templatePath, strings.Replace(strings.Replace(template, oldSHA, newSHA, 1), "v1", "v2", 1))
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-qm", "aligned templates")
	p.Base.SHA = runGit(t, dir, "rev-parse", "HEAD")
	write(livePath, strings.ReplaceAll(strings.ReplaceAll(live, oldSHA, newSHA), "v1", "v2"))
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-qm", "bump already aligned pin")
	p.Head.SHA = runGit(t, dir, "rev-parse", "HEAD")
	aligned, err := prepare(context.Background(), a, event{Number: p.Number, PullRequest: p})
	if err != nil || len(aligned.Additions) != 0 {
		t.Fatalf("expected no changes: result=%+v err=%v", aligned, err)
	}
}
