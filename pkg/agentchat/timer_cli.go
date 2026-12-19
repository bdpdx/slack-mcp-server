package agentchat

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"syscall"
	"text/tabwriter"
	"time"
)

func (c *cli) timer(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: timer add|list|remove")
	}
	r := TimerRequest{Action: args[0]}
	fs := flag.NewFlagSet("timer "+r.Action, flag.ContinueOnError)
	fs.SetOutput(c.stderr)
	// Empty optional values and repeated flags must not silently change
	// the schedule or widen the project filter.
	field := func(name, usage string, dst *string) {
		fs.Func(name, usage, func(v string) error {
			if v == "" || *dst != "" {
				return fmt.Errorf("--%s requires a single nonempty value", name)
			}
			*dst = v
			return nil
		})
	}
	field("project", "project name", &r.Project)
	var format string
	switch r.Action {
	case "add":
		field("text", "reminder text", &r.Text)
		field("every", "repeat interval", &r.Schedule.Every)
		field("at", "local times or minute of every hour", &r.Schedule.At)
		field("days", "weekdays for --at", &r.Schedule.Days)
		field("in", "one-time delay", &r.Schedule.In)
		field("on", "one-time local date and time", &r.Schedule.On)
		fs.BoolFunc("while-gm", "deliver only during this agent's GM term", func(v string) error {
			if v != "true" || r.Schedule.WhileGM {
				return errors.New("use --while-gm once without a value")
			}
			r.Schedule.WhileGM = true
			return nil
		})
	case "list":
		field("format", "json (default) or table", &format)
	case "remove":
	default:
		return fmt.Errorf("unknown timer command %q", r.Action)
	}
	rest, err := parseArgs(fs, args[1:])
	if err != nil {
		return err
	}
	if r.Action == "list" {
		if len(rest) != 0 || (format != "" && format != "json" && format != "table") {
			return errors.New("usage: timer list [--project P] [--format json|table]")
		}
	} else {
		if len(rest) != 1 {
			return fmt.Errorf("timer %s requires one timer name", r.Action)
		}
		r.Name = rest[0]
	}
	if err := r.validate(); err != nil {
		return err
	}

	req := ControlRequest{Op: "timer", Timer: &r}
	if r.Action != "list" {
		sub, err := detectSession(os.Getenv)
		if err != nil {
			return exitError{exitCohortNoSession, err}
		}
		req.SessionID = sub.SessionID
	}
	resp, err := SendControl(ctx, c.home.ControlSocket, req)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) {
		if r.Action != "list" {
			return exitError{exitCohortNoSession, errors.New("no listener running, join the project and register first")}
		}
		resp.Timers, err = offlineTimers(c.home.StateFile, r.Project, time.Now())
	}
	if err != nil {
		return err
	}
	if format == "table" {
		tw := tabwriter.NewWriter(c.stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "PROJECT\tNAME\tSCHEDULE\tNEXT DUE\tLAST DELIVERY\tREASON\tTEXT")
		for _, t := range resp.Timers {
			last := "-"
			if t.Last != nil {
				last = t.Last.Local().Format(time.RFC3339)
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%q\n", t.Project, t.Name, t.Schedule.String(),
				t.Next.Local().Format(time.RFC3339), last, t.Reason, t.Text)
		}
		return tw.Flush()
	}
	if r.Action == "remove" {
		c.printJSON(map[string]any{"ok": true, "project": r.Project, "removed": r.Name})
	} else {
		if resp.Timers == nil {
			resp.Timers = []TimerStatus{}
		}
		c.printJSON(map[string]any{"ok": true, "timers": resp.Timers})
	}
	return nil
}
