package github

import "github.com/jpvelasco/fundamentum/internal/overrides"

// Overrides returns the repo's reviewed overrides (an absent file is an empty
// set). The result is cached per repo for the life of the client, like
// WorkflowFiles: one read serves every file check in a run.
func (c *Client) Overrides(owner, repo string) (overrides.Set, error) {
	key := owner + "/" + repo
	if set, ok := c.overridesCache[key]; ok {
		return set, nil
	}
	data, found, err := c.ReadFileContents(owner, repo, overrides.Path)
	if err != nil {
		return nil, err
	}
	set := overrides.Set{}
	if found {
		if set, err = overrides.Parse(data); err != nil {
			return nil, err
		}
	}
	if c.overridesCache == nil {
		c.overridesCache = map[string]overrides.Set{}
	}
	c.overridesCache[key] = set
	return set, nil
}
