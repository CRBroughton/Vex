package fleetview

import (
	"fmt"
	"io"
	"strings"
)

// Symbol is a host state's one-character marker.
func (s State) Symbol() string {
	return [...]string{"✗", "○", "◐", "…", "!", "●"}[s]
}

// Name is a host state's word.
func (s State) Name() string {
	return [...]string{"failed", "offline", "busy", "waiting", "attention", "ok"}[s]
}

// WriteStatus prints the fleet as plain text: `ssh vex@server status`.
func (v *View) WriteStatus(w io.Writer) {
	if v.Main != "" {
		fmt.Fprintf(w, "fleet  %s %s\n", Short(v.Main), v.Message(v.Main))
	}
	if b := v.Builder; b != nil {
		switch {
		case b.Run.Running:
			fmt.Fprintf(w, "build  building %s, started %s\n", Short(b.Run.Rev), v.Ago(b.Run.StartedAt))
		case b.Run.Error != "":
			fmt.Fprintf(w, "build  %s at %s\n", b.Run.Error, Short(b.Run.Rev))
		case !b.CheckedAt.IsZero():
			fmt.Fprintf(w, "build  idle, checked %s\n", v.Ago(b.CheckedAt))
		}
	}
	if text, failed := v.UpdateBadge(); text != "" {
		how := "updates apply applies it"
		if failed {
			how = "updates says why"
		}
		fmt.Fprintf(w, "%s (%s)\n", text, how)
	}
	fmt.Fprintln(w)
	width := 4
	for _, h := range v.Hosts {
		width = max(width, len(h.Name))
	}
	for _, h := range v.Hosts {
		seen := "never"
		if h.Report != nil {
			seen = v.Ago(h.Report.ReceivedAt)
		}
		fmt.Fprintf(w, "%s %-*s  %-7s  %-9s  %s\n", h.State.Symbol(), width, h.Name, Short(h.Deployed), seen, h.Summary)
	}
	if len(v.Hosts) == 0 {
		fmt.Fprintln(w, "no hosts yet")
	}
}

// WriteEvents prints the activity feed, oldest first.
func (v *View) WriteEvents(w io.Writer) {
	for _, e := range v.Events {
		fmt.Fprintf(w, "%s  %-12s %s\n", e.Time.Local().Format("Jan 02 15:04:05"), e.Host, strings.TrimSpace(e.Text))
	}
}
