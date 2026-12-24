package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"

	"github.com/opsmastery/tvt/pkg/collect/dynatrace"
	"github.com/opsmastery/tvt/pkg/cost"
	"github.com/opsmastery/tvt/pkg/graph"
)

// maxScanBudgetGiB bounds --scan-budget-gib: a typo should not become a
// bill.
const maxScanBudgetGiB = 10000

// validateDeep checks the deep scan's settings once the config is read,
// before any request.
func (o scanOptions) validateDeep() error {
	switch {
	case o.ScanBudgetGiB < 0 || o.ScanBudgetGiB > maxScanBudgetGiB:
		return fmt.Errorf("--scan-budget-gib must be between 1 and %d", maxScanBudgetGiB)
	case o.Deep && o.ScanBudgetGiB == 0:
		return errors.New("--deep sends billed queries and needs a budget: set --scan-budget-gib (or scan_budget_gib in tvt.yaml) to the most GiB they may scan in all")
	}
	return nil
}

// deepEstimate is how many bytes a query over the bucket's last days
// days is expected to scan: the larger of what the bucket stores for
// those days and what it was billed for ingesting in the window. Zero
// when the bucket reports neither.
func deepEstimate(b graph.StorageBucket, days int) int64 {
	stored := b.StoredBytes
	if b.RetentionDays > days {
		stored = int64(float64(stored) * float64(days) / float64(b.RetentionDays))
	}
	return max(stored, int64(b.IngestGiB*dynatrace.GiB))
}

// deepScan sends the billed queries of a deep scan: one per logs bucket
// with records, for the bucket's volume per log.source. It holds the
// budget: no query is sent with a scan limit above what is left, and a
// bucket that cannot be read under it is a gap in the result, not an
// empty answer. A query that fails for any other reason fails the scan.
//
// It returns what its queries scanned, which the caller adds to the
// scan's footprint.
func deepScan(ctx context.Context, c *dynatrace.Client, u *graph.BackendUsage, days, budgetGiB int, card *cost.PriceCard, out io.Writer) (int64, error) {
	d := &graph.DeepScan{Days: days, BudgetBytes: int64(budgetGiB) * dynatrace.GiB, LogSources: []graph.LogSourceVolume{}, Gaps: []string{}}
	var buckets []graph.StorageBucket
	for _, b := range u.Buckets {
		if b.Table == "logs" && b.Records > 0 {
			buckets = append(buckets, b)
		}
	}
	sort.Slice(buckets, func(i, j int) bool { return buckets[i].Name < buckets[j].Name })
	for i, b := range buckets {
		left := d.BudgetBytes - d.ScannedBytes
		// Grail takes a scan limit in whole GiB, so a query needs a whole
		// GiB of budget left to be held under it.
		if left < dynatrace.GiB {
			d.Gaps = append(d.Gaps, fmt.Sprintf("%s: not read, less than 1 GiB of the scan budget was left and a query cannot be capped lower", b.Name))
			continue
		}
		allowance := left / int64(len(buckets)-i)
		ratio, ok := dynatrace.SamplingRatioFor(deepEstimate(b, days), allowance)
		if !ok {
			d.Gaps = append(d.Gaps, fmt.Sprintf("%s: not read, its share of the scan budget (%.2f GiB) is too small for the bucket even at one record in %d",
				b.Name, float64(allowance)/dynatrace.GiB, dynatrace.SamplingRatios[len(dynatrace.SamplingRatios)-1]))
			continue
		}
		limit := int(min(max(allowance/dynatrace.GiB, 1), left/dynatrace.GiB))
		d.Queries++
		d.QueryLimitBytes = max(d.QueryLimitBytes, int64(limit)*dynatrace.GiB)
		sources, n, err := c.DeepLogSources(ctx, b.Name, days, ratio, limit)
		d.ScannedBytes += n
		var inc *dynatrace.IncompleteError
		switch {
		case errors.As(err, &inc):
			d.Gaps = append(d.Gaps, fmt.Sprintf("%s: read stopped, the answer was not complete at a scan limit of %d GiB (%s)", b.Name, limit, inc.Type))
			continue
		case dynatrace.Forbidden(err):
			return d.ScannedBytes, fmt.Errorf("--deep needs the scope storage:logs:read on the platform token, nothing was written: %w", err)
		case err != nil:
			return d.ScannedBytes, err
		}
		var content, records int64
		for _, s := range sources {
			content += s.ContentBytes
			records += s.Records
		}
		for _, s := range sources {
			row := graph.LogSourceVolume{Bucket: b.Name, Source: s.Source, Records: s.Records * int64(ratio),
				ContentBytes: s.ContentBytes * int64(ratio), SamplingRatio: ratio}
			switch {
			case content > 0:
				row.Share = float64(s.ContentBytes) / float64(content)
			case records > 0:
				row.Share = float64(s.Records) / float64(records)
			}
			row.IngestGiB, row.Cost = row.Share*b.IngestGiB, row.Share*b.IngestCost
			d.LogSources = append(d.LogSources, row)
		}
		if len(sources) == 0 {
			d.Gaps = append(d.Gaps, fmt.Sprintf("%s: read, and no record came back for the last %d days at one record in %d", b.Name, days, ratio))
		}
	}
	d.Cost = float64(d.ScannedBytes) / dynatrace.GiB * dynatracePrice(card, queryPriceKey)
	u.Deep = d
	u.Notes = append(u.Notes, fmt.Sprintf("Log sources come from billed queries over the logs of the last %d days (scan --deep), one per bucket. A source's cost is its share of the content bytes read, applied to the bucket's billed ingest: an estimate, since Dynatrace bills a record by more than its content. A sampled bucket is read one record in N: its counts are the sample's times N, and a source with few records can be missing.", days))
	fmt.Fprintf(out, "%-12s %s\n", "deep", deepLine(d))
	for _, g := range d.Gaps {
		fmt.Fprintf(out, "%-12s deep scan, %s\n", "gap", g)
	}
	return d.ScannedBytes, nil
}

// deepLine is the scan's one line on its billed queries.
func deepLine(d *graph.DeepScan) string {
	buckets := map[string]bool{}
	for _, s := range d.LogSources {
		buckets[s.Bucket] = true
	}
	return fmt.Sprintf("%s over logs scanned %d bytes of a %d GiB budget: %s in %s, %s not read",
		plural(d.Queries, "billed query", "billed queries"), d.ScannedBytes, d.BudgetBytes/dynatrace.GiB,
		plural(len(d.LogSources), "log source", "log sources"), plural(len(buckets), "bucket", "buckets"), plural(len(d.Gaps), "bucket", "buckets"))
}
