package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/tidefox/gh-hyperion/internal/adapter"
)

const adapterUsage = `  gh-hyperion adapter check [-C dir] [--json]
      Finds .hyperion.toml from dir up to the repository root and checks it
      (docs/adapter.md). Prints every bad key, one per line, and exits 1; --json
      prints the file with its defaults filled in instead of the summary line.`

// adapterCheck exits 0 for a good adapter, 1 for one with bad keys, and 2 when there is no
// adapter to check or the arguments are wrong.
func adapterCheck(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("adapter check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("C", ".", "a directory in the project")
	asJSON := fs.Bool("json", false, "print the adapter with defaults filled in")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "usage:\n"+adapterUsage)
		return 2
	}
	a, path, err := adapter.Load(*dir)
	var bad *adapter.Errors
	switch {
	case errors.As(err, &bad):
		fmt.Fprintln(stdout, bad)
		return 1
	case err != nil:
		fmt.Fprintln(stderr, "adapter check:", err)
		return 2
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(a); err != nil {
			fmt.Fprintln(stderr, "adapter check:", err)
			return 2
		}
		return 0
	}
	fmt.Fprintf(stdout, "adapter: %s ok (project %s, board %s, %d lane%s)\n",
		path, a.Project.Name, a.Project.Board, a.Project.MaxLanes, plural(a.Project.MaxLanes))
	return 0
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
