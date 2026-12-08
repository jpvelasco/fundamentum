package overrides

import (
	"strings"
	"testing"
)

func TestParseAndDecide(t *testing.T) {
	content := []byte("updates: []\n")
	data := "# reviewed overrides\n\n" +
		".github/dependabot.yml " + Hash(content) + " # custom groups\n" +
		"legacy-priority-labels ignore # not migrating\n"
	set, err := Parse([]byte(data))
	if err != nil {
		t.Fatal(err)
	}
	if v, e := set.Decide(".github/dependabot.yml", content); v != Accepted || e.Reason != "custom groups" {
		t.Errorf("same content = %v %+v, want Accepted with reason", v, e)
	}
	if v, _ := set.Decide(".github/dependabot.yml", []byte("changed")); v != Stale {
		t.Errorf("edited content = %v, want Stale", v)
	}
	if v, _ := set.Decide("SECURITY.md", content); v != NoEntry {
		t.Errorf("unlisted path = %v, want NoEntry", v)
	}
	if !set.Ignored(LegacyLabels) || set.Ignored("other") {
		t.Error("ignore entry must silence only its own key")
	}
	if v, _ := set.Decide(LegacyLabels, content); v != NoEntry || set.Has(LegacyLabels) {
		t.Error("an ignore entry never pins content")
	}
	if !set.Has(".github/dependabot.yml") {
		t.Error("pinned path must report Has")
	}
}

func TestParseRejectsMalformedLines(t *testing.T) {
	for name, line := range map[string]string{
		"missing value": ".github/dependabot.yml",
		"bad hash":      ".github/dependabot.yml sha256:abc",
		"not hex":       ".github/dependabot.yml sha256:" + strings.Repeat("z", 64),
		"extra field":   ".github/dependabot.yml ignore extra",
	} {
		if _, err := Parse([]byte("ok.txt ignore\n" + line + "\n")); err == nil || !strings.Contains(err.Error(), "line 2") {
			t.Errorf("%s: err = %v, want an error naming line 2", name, err)
		}
	}
}

func TestParseToleratesBOMAndCRLF(t *testing.T) {
	set, err := Parse([]byte("\xef\xbb\xbflegacy-priority-labels ignore\r\n"))
	if err != nil || !set.Ignored(LegacyLabels) {
		t.Errorf("BOM/CRLF file = %v, %v", set, err)
	}
}

func TestLineAcceptsContent(t *testing.T) {
	content := []byte("x")
	set, err := Parse([]byte(Line("a.yml", content)))
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := set.Decide("a.yml", content); v != Accepted {
		t.Errorf("Line output must round-trip through Parse, got %v", v)
	}
}
