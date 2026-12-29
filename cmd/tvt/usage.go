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
	Source string
	Out    string
	Gaps   bool
}

func cmdUsage(args []string, stdout, stderr io.Writer) int {
	var o usageOptions
	fs := flag.NewFlagSet("usage", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, `usage: tvt usage [flags]

Reads when each Datadog monitor, dashboard and SLO was last used, or with
--source dynatrace when each Dynatrace dashboard was last opened, and writes
it as a CSV (kind,id,last_used,source) for opsmk prune (ADR 0014). Read-only.

last_used is the latest time the asset could have been used: a use tvt saw,
or an upper bound from the evidence. Assets with no evidence get no row and
are listed as gaps.

Credentials come from the environment: DD_API_KEY, DD_APP_KEY (monitors_read,
dashboards_read, slos_read, and audit_logs_read for dashboard and SLO views)
and DD_SITE for a site other than datadoghq.com. For Dynatrace:
DT_ENVIRONMENT and DT_PLATFORM_TOKEN, as for tvt scan --source dynatrace.

Flags:`)
		fs.PrintDefaults()
	}
	fs.StringVar(&o.Source, "source", "datadog", "vendor to read: datadog or dynatrace")
	fs.StringVar(&o.Out, "out", "vendor-usage.csv", "CSV to write; - for standard output")
	fs.BoolVar(&o.Gaps, "gaps", false, "list every asset without evidence")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	if fs.NArg() > 0 {
		fs.Usage()
		return exitUsage
	}
	run := runUsage
	switch o.Source {
	case "datadog":
	case "dynatrace":
		run = runDynatraceUsage
	default:
		fmt.Fprintf(stderr, "tvt usage: unsupported source %q (supported: datadog, dynatrace)\n", o.Source)
		return exitUsage
	}
	if err := run(context.Background(), o, os.Getenv, stdout, stderr); err != nil {
		fmt.Fprintf(stderr, "tvt usage: %v\n", err)
		return exitError
	}
	return exitOK
}

// newDatadogClient builds the client; tests point it at a local server.
var newDatadogClient = datadog.New

// usageNow is the time of the read; tests fix it.
var usageNow = time.Now

func runUsage(ctx context.Context, o usageOptions, getenv func(string) string, stdout, stderr io.Writer) error {
	c, err := newDatadogClient(getenv("DD_SITE"), getenv("DD_API_KEY"), getenv("DD_APP_KEY"))
	if err != nil {
		return err
	}
	r, err := c.Usage(ctx, datadog.Options{Now: usageNow().UTC()})
	if err != nil {
		if datadog.Forbidden(err) {
			return fmt.Errorf("%w (the application key needs monitors_read, dashboards_read and slos_read)", err)
		}
		return err
	}
	summary := stdout
	if o.Out == "-" {
		summary = stderr // keep standard output for the CSV
		if err := writeUsageCSV(stdout, "datadog", r.Usage); err != nil {
			return err
		}
	} else if err := writeUsageFile(o.Out, "datadog", r.Usage); err != nil {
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
	fmt.Fprintf(summary, "Read %d monitors, %d dashboards and %d SLOs.\n", r.Monitors, r.Dashboards, r.SLOs)
	fmt.Fprintf(summary, "Wrote %d rows to %s: %d monitors, %d dashboards, %d SLOs.\n", len(r.Usage), o.Out,
		usedBy[datadog.KindMonitor], usedBy[datadog.KindDashboard], usedBy[datadog.KindSLO])
	if r.AuditFrom.IsZero() {
		fmt.Fprintf(summary, "Dashboard and SLO views: %s.\n", r.AuditGap)
	} else {
		fmt.Fprintf(summary, "Dashboard and SLO views from Audit Trail since %s. Views through shared links, embeds or API keys are not recorded there.\n",
			r.AuditFrom.Format(time.RFC3339))
	}
	if len(r.Gaps) > 0 {
		fmt.Fprintf(summary, "No evidence for %d assets (no row, so never retired): %d monitors, %d dashboards, %d SLOs.\n",
			len(r.Gaps), gapsBy[datadog.KindMonitor], gapsBy[datadog.KindDashboard], gapsBy[datadog.KindSLO])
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

// writeUsageCSV writes the rows, each source prefixed with its vendor.
func writeUsageCSV(w io.Writer, vendor string, rows []datadog.Usage) error {
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"kind", "id", "last_used", "source"})
	for _, u := range rows {
		_ = cw.Write([]string{u.Kind, u.ID, u.LastUsed.UTC().Format(time.RFC3339), vendor + ":" + u.Source})
	}
	cw.Flush()
	return cw.Error()
}

// writeUsageFile writes through a temporary file in the same folder,
// renamed into place, so a failed run leaves no partial CSV.
func writeUsageFile(path, vendor string, rows []datadog.Usage) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() { _ = os.Remove(tmp) }() // a no-op once renamed
	if err := writeUsageCSV(f, vendor, rows); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
