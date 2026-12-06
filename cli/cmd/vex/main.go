// Command vex is the Vex CLI.
package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/CRBroughton/vex/cli/internal/scaffold"
)

// templatesDir is set at build time (-ldflags -X) to the templates baked
// into the Nix store, so `vex new` works offline. VEX_TEMPLATES overrides
// it, for `go run` during development.
var templatesDir = ""

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	dir := templatesDir
	if env := os.Getenv("VEX_TEMPLATES"); env != "" {
		dir = env
	}
	templates, err := scaffold.List(dir)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	if len(args) == 0 || args[0] != "new" {
		usage(stdout, templates)
		return 0
	}

	args = args[1:]
	if len(args) == 0 || args[0] == "" {
		fmt.Fprintln(stderr, "error: missing template name")
		usage(stdout, templates)
		return 1
	}
	template, target := args[0], "."
	if len(args) > 1 {
		target = args[1]
	}

	err = scaffold.New(scaffold.Options{
		TemplatesDir: dir,
		Template:     template,
		Dir:          target,
		Prompter:     scaffold.NewPrompter(stdin, stderr, isTerminal(stdin)),
		Stdout:       stdout,
		Stderr:       stderr,
	})
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		if _, unknown := err.(scaffold.UnknownTemplateError); unknown {
			usage(stdout, templates)
		}
		return 1
	}
	return 0
}

func usage(w io.Writer, templates []string) {
	fmt.Fprintln(w, "vex — an opinionated, declarative developer environment")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Usage: vex new <template> [directory]")
	fmt.Fprintf(w, "  Templates: %s\n", strings.Join(templates, ", "))
}

// isTerminal reports whether r is a character device: prompts are only
// shown to a person, as with bash's `read -p`.
func isTerminal(r io.Reader) bool {
	f, ok := r.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}
