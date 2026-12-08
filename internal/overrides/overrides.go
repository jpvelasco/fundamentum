// Package overrides parses .github/fundamentum-overrides.txt, the reviewed
// record of deliberate differences from fundamentum's baseline. An override
// pins the exact content a maintainer accepted, so audit and apply stop
// flagging that file while any further, unreviewed edit still surfaces.
package overrides

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// Path is where a repo records its overrides.
const Path = ".github/fundamentum-overrides.txt"

// LegacyLabels is the key that silences the legacy P0/P1/P2 label migration
// advice for repos that are not migrating.
const LegacyLabels = "legacy-priority-labels"

const ignoreValue = "ignore"

// Entry is one parsed override line.
type Entry struct {
	Hash   string // "sha256:<hex>"; empty for an ignore entry
	Ignore bool   // value was the literal "ignore"
	Reason string
}

// Note renders the reason for a report line: " (reason)", or "" when none.
func (e Entry) Note() string {
	if e.Reason == "" {
		return ""
	}
	return " (" + e.Reason + ")"
}

// Set maps a file path (or a key such as LegacyLabels) to its override.
type Set map[string]Entry

// Verdict is how live content relates to an override.
type Verdict int

const (
	// NoEntry means the path has no override.
	NoEntry Verdict = iota
	// Accepted means the live content is exactly what was reviewed.
	Accepted
	// Stale means an override exists for different content: the file changed
	// after it was reviewed.
	Stale
)

// Parse reads override lines: `<key> <sha256:hex|ignore> [# reason]`. Blank
// lines and lines starting with # are skipped. A malformed line is an error
// naming its line number so a typo never silently disables an override.
func Parse(data []byte) (Set, error) {
	set := Set{}
	for i, raw := range strings.Split(string(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		body, reason, _ := strings.Cut(line, "#")
		fields := strings.Fields(body)
		if len(fields) != 2 {
			return nil, fmt.Errorf("%s line %d: want `<path> <sha256:hex|ignore> # reason`, got %q", Path, i+1, line)
		}
		entry := Entry{Reason: strings.TrimSpace(reason)}
		switch {
		case fields[1] == ignoreValue:
			entry.Ignore = true
		case validHash(fields[1]):
			entry.Hash = fields[1]
		default:
			return nil, fmt.Errorf("%s line %d: %q is not `ignore` or `sha256:` plus 64 hex digits", Path, i+1, fields[1])
		}
		set[fields[0]] = entry
	}
	return set, nil
}

func validHash(v string) bool {
	hexPart, ok := strings.CutPrefix(v, "sha256:")
	if !ok || len(hexPart) != 64 {
		return false
	}
	_, err := hex.DecodeString(hexPart)
	return err == nil
}

// Hash returns the pin recorded for content.
func Hash(content []byte) string {
	sum := sha256.Sum256(content)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// Line is the override line that would accept content as-is.
func Line(path string, content []byte) string {
	return path + " " + Hash(content) + " # reason"
}

// Ignored reports whether key carries an `ignore` override.
func (s Set) Ignored(key string) bool {
	return s[key].Ignore
}

// Decide compares live content against the override for path.
func (s Set) Decide(path string, live []byte) (Verdict, Entry) {
	entry, ok := s[path]
	switch {
	case !ok || entry.Hash == "":
		return NoEntry, entry
	case entry.Hash == Hash(live):
		return Accepted, entry
	default:
		return Stale, entry
	}
}

// Has reports whether path has a content override, so callers can skip
// reading a file nobody pinned.
func (s Set) Has(path string) bool {
	return s[path].Hash != ""
}
