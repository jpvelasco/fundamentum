// pinsync copies live action pins to embedded workflows.
package main

import (
	"fmt"
	"os"
	"sort"

	"github.com/jpvelasco/fundamentum/internal/pinsync"
)

func main() {
	if len(os.Args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: go run ./tools/pinsync")
		os.Exit(2)
	}
	changes, _, err := pinsync.Changes(os.DirFS("."))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	paths := make([]string, 0, len(changes))
	for path := range changes {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		if err := os.WriteFile(path, changes[path], 0o600); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println(path)
	}
}
