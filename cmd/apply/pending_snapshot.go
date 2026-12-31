package apply

import (
	"encoding/base64"
	"fmt"
	"strings"

	"github.com/jpvelasco/fundamentum/cmd/revert"
	"github.com/jpvelasco/fundamentum/internal/github"
)

func preservePendingSnapshot(c *github.Client, owner, repo, branch, head string, changes []github.FileChange) ([]github.FileChange, error) {
	content, sha, ok, err := c.GetFileContent(owner, repo, revert.BaselinePath, head)
	if err != nil {
		return nil, fmt.Errorf("read pending snapshot: %w", err)
	}
	if !ok || sha == "" {
		return nil, fmt.Errorf("pending hardening PR has no usable snapshot; merge or close it before applying again")
	}
	_, baseSHA, baseExists, err := c.GetFileContent(owner, repo, revert.BaselinePath, branch)
	if err != nil {
		return nil, fmt.Errorf("read default-branch snapshot: %w", err)
	}
	if baseExists {
		if baseSHA == "" {
			return nil, fmt.Errorf("default-branch snapshot has no SHA; cannot safely compare pending state")
		}
		if baseSHA == sha {
			return nil, fmt.Errorf("pending hardening PR has no distinct snapshot; merge or close it before applying again")
		}
	}
	raw, err := base64.StdEncoding.DecodeString(content)
	if err != nil {
		return nil, fmt.Errorf("decode pending snapshot: %w", err)
	}
	previous, err := revert.DecodeSnapshot(raw)
	if err != nil {
		return nil, fmt.Errorf("parse pending snapshot: %w", err)
	}
	if previous.Version != 1 || !strings.EqualFold(previous.Owner, owner) || !strings.EqualFold(previous.Repo, repo) || previous.Branch != branch {
		return nil, fmt.Errorf("pending snapshot belongs to a different repository, branch, or version")
	}
	result := append([]github.FileChange(nil), changes...)
	for i := range result {
		if result[i].Path != revert.BaselinePath {
			continue
		}
		current, err := revert.DecodeSnapshot(result[i].Content)
		if err != nil {
			return nil, fmt.Errorf("parse new snapshot: %w", err)
		}
		for _, feature := range previous.Unavailable {
			if !containsString(current.Unavailable, feature) {
				return nil, fmt.Errorf("feature %s became available while the snapshot was pending; merge the PR before applying again", feature)
			}
		}
		files := make(map[string]bool)
		for _, file := range previous.Files {
			if files[file.Path] {
				return nil, fmt.Errorf("pending snapshot contains duplicate file %q", file.Path)
			}
			files[file.Path] = true
		}
		for _, file := range current.Files {
			if !files[file.Path] {
				previous.Files = append(previous.Files, file)
				files[file.Path] = true
			}
		}
		labels := make(map[string]bool)
		for _, label := range previous.Labels {
			labels[strings.ToLower(label.Name)] = true
		}
		for _, label := range current.Labels {
			key := strings.ToLower(label.Name)
			if !labels[key] {
				previous.Labels = append(previous.Labels, label)
				labels[key] = true
			}
		}
		result[i].Content, err = previous.Encode()
		if err != nil {
			return nil, fmt.Errorf("encode merged snapshot: %w", err)
		}
		return result, nil
	}
	return nil, fmt.Errorf("new snapshot is missing")
}

func containsString(values []string, value string) bool {
	for _, v := range values {
		if v == value {
			return true
		}
	}
	return false
}
