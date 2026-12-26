package main

import (
	"fmt"
	"io"
	"os/exec"
)

const serverUsage = `Usage: vex server move <machine> [--server=vex@<server>]

Makes <machine>, already in the fleet and reporting, the fleet server: it
takes over building, the cache and the dashboard. One commit moves the
server module and its secrets and points every machine at <machine>. The
current server builds it for everyone and moves last, once the others have
it. Machines away for more than a day miss it: join them again after.
vex then uses vex@<machine> (saved in ~/.config/vex/config.json).
`

func runServer(args []string, stdout, stderr io.Writer) int {
	flags, rest := splitFlags(args)
	if len(rest) != 2 || rest[0] != "move" || has(flags, "help") {
		fmt.Fprint(stderr, serverUsage)
		return 2
	}
	to := rest[1]
	server := flagOr(flags, "server", loadUserConfig().Server)
	if server == "" {
		fmt.Fprintln(stderr, "error: which fleet? --server=vex@<server> (vex setup saves it)")
		return 1
	}
	cmd := exec.Command("ssh", "-o", "BatchMode=yes", server, "server", "move", to)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if err := cmd.Run(); err != nil {
		return 1
	}
	if err := saveUserConfig(userConfig{Server: "vex@" + to}); err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "vex now uses vex@%s, not %s (%s)\n", to, server, userConfigPath())
	return 0
}
