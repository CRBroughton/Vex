// Command vex is the Vex CLI.
package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/CRBroughton/vex/cli/internal/catalog"
	"github.com/CRBroughton/vex/cli/internal/fleet"
	"github.com/CRBroughton/vex/cli/internal/scaffold"
	"github.com/charmbracelet/x/term"
)

// Set at build time (-ldflags -X) to the templates, modules and schemas
// baked into the Nix store, so vex works offline. VEX_TEMPLATES,
// VEX_MODULES and VEX_SCHEMA override them, for `go run` during development.
var (
	templatesDir = ""
	modulesDir   = ""
	schemaDir    = ""
)

// vexRev is the commit a released vex was built from (-ldflags -X).
var vexRev = ""

// unpack is set in the one-file vex, which carries those directories
// (standalone.go).
var unpack func() (func(), error)

func main() {
	remove := func() {}
	if unpack != nil {
		var err error
		if remove, err = unpack(); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
	}
	code := run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	remove()
	os.Exit(code)
}

func dir(baked, env string) string {
	if v := os.Getenv(env); v != "" {
		return v
	}
	return baked
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		usage(stdout)
		return 0
	}
	switch args[0] {
	case "ls", "list", "inspect", "apply", "rm", "add", "remove", "set", "unset":
		if isSolo(args[1:]) {
			return runSolo(args[0], args[1:], stdout, stderr)
		}
	}
	switch args[0] {
	case "install":
		return runInstall(args[1:], stdin, stdout, stderr)
	case "new":
		return runNew(args[1:], stdin, stdout, stderr)
	case "check":
		return runCheck(args[1:], stdout, stderr)
	case "init", "ls", "inspect", "apply", "rm":
		return runLocal(args[0], args[1:], stdout, stderr)
	case "add", "remove", "set", "unset":
		if isLocal(args[1:]) {
			return runLocal(args[0], args[1:], stdout, stderr)
		}
		return runEdit(args[0], args[1:], stdout, stderr)
	case "list":
		if isLocal(args[1:]) {
			return runLocal("ls", args[1:], stdout, stderr)
		}
		return runList(args[1:], stdout, stderr)
	case "report":
		return runReport(args[1:], stdout, stderr)
	case "server":
		return runServer(args[1:], stdout, stderr)
	case "deploy":
		return runDeploy(args[1:], stdout, stderr)
	case "hub":
		return runHub(args[1:], stderr)
	case "serve":
		return runServe(args[1:], stdin, stdout, stderr)
	case "keys":
		return runKeys(args[1:], stdout, stderr)
	case "join":
		return runJoin(args[1:], stdin, stdout, stderr)
	case "setup":
		return runSetup(args[1:], stdin, stdout, stderr)
	case "help", "-h", "--help":
		usage(stdout)
		return 0
	}
	fmt.Fprintf(stderr, "error: unknown command %q\n", args[0])
	usage(stderr)
	return 1
}

func usage(w io.Writer) {
	templates, _ := scaffold.List(dir(templatesDir, "VEX_TEMPLATES"))
	fmt.Fprintln(w, "vex — an opinionated, declarative developer environment")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Usage:")
	fmt.Fprintln(w, "  vex new <template> [directory]   start a project from a template")
	fmt.Fprintf(w, "      templates: %s\n", strings.Join(templates, ", "))
	fmt.Fprintln(w, "  vex check [fleet directory]      check every hosts/*/vex.json and users/*/vex.json")
	fmt.Fprintln(w, "  vex install                      install NixOS with Vex on this computer, from the NixOS installer (vex install --help)")
	fmt.Fprintln(w, "  vex setup <address>              start a fleet: its repo, keys, and the server at <address> (vex setup --help)")
	fmt.Fprintln(w, "  vex setup --here                 start a fleet with this machine as its server: a fleet of one")
	fmt.Fprintln(w, "  vex join <address>               add the machine at <address> to your fleet (vex join --help)")
	fmt.Fprintln(w, "  vex server move <machine>        make another machine of the fleet its server (vex server --help)")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, localUsage)
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, editUsage)
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, fleetUsage)
}

func runNew(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	templates := dir(templatesDir, "VEX_TEMPLATES")
	if _, err := scaffold.List(templates); err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if len(args) == 0 || args[0] == "" {
		fmt.Fprintln(stderr, "error: missing template name")
		usage(stdout)
		return 1
	}
	template, target := args[0], "."
	if len(args) > 1 {
		target = args[1]
	}

	err := scaffold.New(scaffold.Options{
		TemplatesDir: templates,
		Template:     template,
		Dir:          target,
		Prompter:     scaffold.NewPrompter(stdin, stderr, isTerminal(stdin)),
		Stdout:       stdout,
		Stderr:       stderr,
	})
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		if _, unknown := err.(scaffold.UnknownTemplateError); unknown {
			usage(stdout)
		}
		return 1
	}
	return 0
}

func loadCatalog() (*catalog.Catalog, error) {
	return catalog.Load(dir(modulesDir, "VEX_MODULES"), dir(schemaDir, "VEX_SCHEMA"))
}

func runCheck(args []string, stdout, stderr io.Writer) int {
	root := "."
	if len(args) > 0 {
		root = args[0]
	}
	cat, err := loadCatalog()
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	f, err := fleet.Load(root)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	problems := fleet.Check(f, cat)
	for _, p := range problems {
		fmt.Fprintln(stderr, p)
	}
	if len(problems) > 0 {
		fmt.Fprintf(stderr, "%d problem%s\n", len(problems), plural(len(problems)))
		return 1
	}
	fmt.Fprintf(stdout, "ok: %d host%s, %d user%s\n",
		len(f.Hosts), plural(len(f.Hosts)), len(f.Users), plural(len(f.Users)))
	return 0
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// isTerminal reports whether r is a terminal (not just a character device:
// /dev/null is one too). Prompts are only shown to a person, as with bash's
// `read -p`.
func isTerminal(r io.Reader) bool {
	f, ok := r.(*os.File)
	return ok && term.IsTerminal(f.Fd())
}
