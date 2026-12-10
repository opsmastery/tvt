package main

import (
	"context"
	"encoding/csv"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/opsmastery/tvt/pkg/collect/datadog"
)

type usageOptions struct {
	Source         string
	Out            string
	Window         int
	EventRetention int
	Now            string
	Gaps           bool
}

func cmdUsage(args []string, stdout, stderr io.Writer) int {
	var o usageOptions
	fs := flag.NewFlagSet("usage", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, `usage: tvt usage [flags]

Reads when each Datadog monitor, dashboard and SLO was last used, and writes
it as a CSV (kind,id,last_used,source) for opsmk prune (ADR 0014). Read-only.

last_used is the latest time the asset could have been used: a use tvt saw,
or an upper bound from the evidence. Assets with no evidence get no row and
are listed as gaps.

Credentials come from the environment: DD_API_KEY, DD_APP_KEY (monitors_read,
dashboards_read, slos_read, events_read) and DD_SITE for a site other than
datadoghq.com.

Flags:`)
		fs.PrintDefaults()
	}
	fs.StringVar(&o.Source, "source", "datadog", "vendor to read (datadog)")
	fs.StringVar(&o.Out, "out", "vendor-usage.csv", "CSV to write; - for standard output")
	fs.IntVar(&o.Window, "window", 90, "how far back to look for use, in days")
	fs.IntVar(&o.EventRetention, "event-retention", 15, "days of events the account keeps; alert history is trusted over the shorter of this and --window")
	fs.StringVar(&o.Now, "now", "", "reference time, RFC 3339 (default: now)")
	fs.BoolVar(&o.Gaps, "gaps", false, "list every asset without evidence")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	if fs.NArg() > 0 || o.Window < 1 || o.EventRetention < 1 {
		fs.Usage()
		return exitUsage
	}
	if o.Source != "datadog" {
		fmt.Fprintf(stderr, "tvt usage: unsupported source %q (supported: datadog)\n", o.Source)
		return exitUsage
	}
	if err := runUsage(context.Background(), o, os.Getenv, stdout, stderr); err != nil {
		fmt.Fprintf(stderr, "tvt usage: %v\n", err)
		return exitError
	}
	return exitOK
}

// newDatadogClient builds the client; tests point it at a local server.
var newDatadogClient = datadog.New

func runUsage(ctx context.Context, o usageOptions, getenv func(string) string, stdout, stderr io.Writer) error {
	now := time.Now().UTC()
	if o.Now != "" {
		t, err := time.Parse(time.RFC3339, o.Now)
		if err != nil {
			return fmt.Errorf("--now: %w", err)
		}
		now = t.UTC()
	}
	c, err := newDatadogClient(getenv("DD_SITE"), getenv("DD_API_KEY"), getenv("DD_APP_KEY"))
	if err != nil {
		return err
	}
	day := 24 * time.Hour
	r, err := c.Usage(ctx, datadog.Options{
		Now:            now,
		Window:         time.Duration(o.Window) * day,
		EventRetention: time.Duration(o.EventRetention) * day,
	})
	if err != nil {
		if datadog.Forbidden(err) {
			return fmt.Errorf("%w (the application key needs monitors_read, dashboards_read, slos_read and events_read)", err)
		}
		return err
	}
	summary := stdout
	if o.Out == "-" {
		summary = stderr // keep standard output for the CSV
		if err := writeUsageCSV(stdout, r.Usage); err != nil {
			return err
		}
	} else if err := writeUsageFile(o.Out, r.Usage); err != nil {
		return err
	}

	gapsBy := map[string]int{}
	for _, g := range r.Gaps {
		gapsBy[g.Kind]++
	}
	usedBy := map[string]int{}
	for _, u := range r.Usage {
		usedBy[u.Kind]++
	}
	fmt.Fprintf(summary, "Read %d monitors, %d dashboards and %d SLOs; alert history from %s.\n",
		r.Monitors, r.Dashboards, r.SLOs, r.EventsFrom.Format("2006-01-02"))
	fmt.Fprintf(summary, "Wrote %d rows to %s: %d monitors, %d SLOs.\n", len(r.Usage), o.Out, usedBy[datadog.KindMonitor], usedBy[datadog.KindSLO])
	if len(r.Gaps) > 0 {
		fmt.Fprintf(summary, "No evidence for %d assets (no row, so never retired): %d monitors, %d dashboards, %d SLOs.\n",
			len(r.Gaps), gapsBy[datadog.KindMonitor], gapsBy[datadog.KindDashboard], gapsBy[datadog.KindSLO])
		if gapsBy[datadog.KindDashboard] > 0 {
			fmt.Fprintln(summary, "Dashboard views and SLO views are in Datadog Audit Trail, which tvt does not read yet.")
		}
		if o.Gaps {
			for _, g := range r.Gaps {
				fmt.Fprintf(summary, "  %s %s (%s): %s\n", g.Kind, g.ID, g.Title, g.Reason)
			}
		} else {
			fmt.Fprintln(summary, "Run with --gaps to list them.")
		}
	}
	return nil
}

func writeUsageCSV(w io.Writer, rows []datadog.Usage) error {
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"kind", "id", "last_used", "source"})
	for _, u := range rows {
		_ = cw.Write([]string{u.Kind, u.ID, u.LastUsed.UTC().Format(time.RFC3339), "datadog:" + u.Source})
	}
	cw.Flush()
	return cw.Error()
}

// writeUsageFile writes through a temporary file in the same folder,
// renamed into place, so a failed run leaves no partial CSV.
func writeUsageFile(path string, rows []datadog.Usage) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() { _ = os.Remove(tmp) }() // a no-op once renamed
	if err := writeUsageCSV(f, rows); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
