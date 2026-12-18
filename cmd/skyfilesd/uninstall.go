package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/fried0onion/SkyFiles/internal/uninstall"
)

// cmdUninstall prints the local-data cleanup plan for the selected mode and,
// only when --yes is passed, executes it. Without --force, dirty staging blocks
// execution so unsaved edits are not silently discarded.
func cmdUninstall(args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("uninstall", stderr)
	mode := fs.String("mode", string(uninstall.ModeEverything), "everything | keep-settings | keep-data")
	force := fs.Bool("force", false, "discard unsaved staging edits (never uploads)")
	yes := fs.Bool("yes", false, "actually perform the cleanup (without this, only prints the plan)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	m := uninstall.Mode(*mode)
	switch m {
	case uninstall.ModeEverything, uninstall.ModeKeepSettings, uninstall.ModeKeepData:
	default:
		return fmt.Errorf("invalid --mode %q (use everything, keep-settings or keep-data)", *mode)
	}
	layout := currentLayout()
	plan, err := uninstall.BuildPlan(layout, m)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "SkyFiles uninstall plan (mode: %s)\n", plan.Mode)
	fmt.Fprintf(stdout, "Data root: %s\n", plan.Root)
	if len(plan.Items) == 0 {
		fmt.Fprintln(stdout, "  (no local data found)")
	}
	for _, item := range plan.Items {
		fmt.Fprintf(stdout, "  %-6s %-12s %10s  %s\n", item.Action, item.Kind, humanSize(item.Bytes), item.Name)
	}
	fmt.Fprintf(stdout, "Reclaimable: %s\n", humanSize(plan.ReclaimSize))
	if len(plan.Integration) > 0 {
		fmt.Fprintf(stdout, "OS integration entries to remove: %d\n", len(plan.Integration))
		for _, e := range plan.Integration {
			fmt.Fprintf(stdout, "  - %s: %s\n", e.Kind, e.Location)
		}
	}
	if len(plan.Staging) > 0 {
		fmt.Fprintf(stdout, "Unsaved edits in staging: %d\n", len(plan.Staging))
		for _, st := range plan.Staging {
			fmt.Fprintf(stdout, "  - %s (%s)\n", st.Path, humanSize(st.Size))
		}
	}
	if !*yes {
		fmt.Fprintln(stdout, "\nDry run only. Re-run with --yes to perform this cleanup.")
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	res, err := uninstall.Execute(ctx, layout, m, *force)
	if err != nil {
		var dirty *uninstall.DirtyStagingError
		if errors.As(err, &dirty) {
			return fmt.Errorf("%v; upload, export or discard them first, or pass --force to discard them", err)
		}
		return err
	}
	fmt.Fprintf(stdout, "\nRemoved %s", humanSize(res.FreedBytes))
	if res.RemovedRoot {
		fmt.Fprint(stdout, " (data root removed)")
	}
	fmt.Fprintln(stdout)
	for _, w := range res.Warnings {
		fmt.Fprintf(stderr, "warning: %s\n", w)
	}
	if len(res.RemovedIntegration) > 0 {
		fmt.Fprintf(stdout, "Removed %d OS integration entr%s.\n", len(res.RemovedIntegration), plural(len(res.RemovedIntegration), "y", "ies"))
	}
	fmt.Fprintln(stdout, "Note: shared components (WinFsp, macFUSE/FUSE-T, FUSE, WebView2) are left installed.")
	return nil
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
