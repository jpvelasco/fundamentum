package templatefs

import (
	"os"
	"strings"
	"testing"

	"github.com/jpvelasco/fundamentum/internal/pinsync"
)

func TestActionPinParity(t *testing.T) {
	_, diagnostics, err := pinsync.Changes(os.DirFS("../.."))
	if err != nil {
		t.Fatal(err)
	}
	if len(diagnostics) != 0 {
		t.Fatal(strings.Join(diagnostics, "\n"))
	}
}
