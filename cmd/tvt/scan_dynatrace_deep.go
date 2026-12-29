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

// The rate card keys of a query over spans and of trace ingest.
const (
	traceQueryPriceKey  = "TRACE_QUERY"
	traceIngestPriceKey = "TRACE_INGEST"
)

// queryCost is the most tvt's scanned bytes can have cost at the card's
// query prices: the log query price, and for the bytes scanned over
// spans the trace query price. Zero without a card.
func queryCost(card *cost.PriceCard, scanned, overSpans int64) float64 {
	return float64(scanned-overSpans)/dynatrace.GiB*dynatracePrice(card, queryPriceKey) +
		float64(overSpans)/dynatrace.GiB*dynatracePrice(card, traceQueryPriceKey)
}

// deepBuckets are the buckets of one table that a deep scan reads, in
// the order it reads them: those with records, by name.
func deepBuckets(u *graph.BackendUsage, table string) []graph.StorageBucket {
	var of []graph.StorageBucket
	for _, b := range u.Buckets {
		if b.Table == table && b.Records > 0 {
			of = append(of, b)
		}
	}
	sort.Slice(of, func(i, j int) bool { return of[i].Name < of[j].Name })
	return of
}

// deepScan sends the billed queries of a deep scan: one per logs bucket
// with records, for the bucket's volume per log.source, then one per
// spans bucket with records, for its volume per service. It holds one
// budget for all of them, and the logs come first: the budget is split
// among the logs buckets as if there were no spans (a logs bucket's
// share is what is left divided by the logs buckets still to read), and
// the spans buckets split what the logs reads left over in the same
// way. No query is sent with a scan limit above what is left, and a
// bucket that cannot be read under it is a gap in the result, not an
// empty answer. A query that fails for any other reason fails the scan.
//
// billed is the scan's billing usage: a service's spans are priced only
// when it holds billed trace ingest for the bucket to share out.
//
// It returns what its queries scanned, which the caller adds to the
// scan's footprint.
func deepScan(ctx context.Context, c *dynatrace.Client, u *graph.BackendUsage, billed []dynatrace.BilledUsage, days, budgetGiB int, card *cost.PriceCard, out io.Writer) (int64, error) {
	d := &graph.DeepScan{Days: days, BudgetBytes: int64(budgetGiB) * dynatrace.GiB, LogSources: []graph.LogSourceVolume{}, Gaps: []string{}}
	var buckets []graph.StorageBucket
	var after []int // per bucket: the buckets of its table still to read, itself included
	for _, table := range []string{"logs", "spans"} {
		of := deepBuckets(u, table)
		for i := range of {
			after = append(after, len(of)-i)
		}
		buckets = append(buckets, of...)
	}
	var spanNotes []string
	for i, b := range buckets {
		left := d.BudgetBytes - d.ScannedBytes
		// Grail takes a scan limit in whole GiB, so a query needs a whole
		// GiB of budget left to be held under it.
		if left < dynatrace.GiB {
			d.Gaps = append(d.Gaps, fmt.Sprintf("%s: not read, less than 1 GiB of the scan budget was left and a query cannot be capped lower", b.Name))
			continue
		}
		allowance := left / int64(after[i])
		ratio, ok := dynatrace.SamplingRatioFor(deepEstimate(b, days), allowance)
		if !ok {
			d.Gaps = append(d.Gaps, fmt.Sprintf("%s: not read, its share of the scan budget (%.2f GiB) is too small for the bucket even at one record in %d",
				b.Name, float64(allowance)/dynatrace.GiB, dynatrace.SamplingRatios[len(dynatrace.SamplingRatios)-1]))
			continue
		}
		limit := int(min(max(allowance/dynatrace.GiB, 1), left/dynatrace.GiB))
		d.Queries++
		d.QueryLimitBytes = max(d.QueryLimitBytes, int64(limit)*dynatrace.GiB)
		var sources []dynatrace.LogSource
		var services []dynatrace.SpanService
		var n int64
		var err error
		if b.Table == "spans" {
			d.SpanQueries++
			services, n, err = c.DeepSpanServices(ctx, b.Name, days, ratio, limit)
			d.SpanScannedBytes += n
		} else {
			sources, n, err = c.DeepLogSources(ctx, b.Name, days, ratio, limit)
		}
		d.ScannedBytes += n
		var inc *dynatrace.IncompleteError
		switch {
		case errors.As(err, &inc):
			d.Gaps = append(d.Gaps, fmt.Sprintf("%s: read stopped, the answer was not complete at a scan limit of %d GiB (%s)", b.Name, limit, inc.Type))
			continue
		case dynatrace.Forbidden(err):
			return d.ScannedBytes, fmt.Errorf("--deep needs the scope storage:%s:read on the platform token, nothing was written: %w", b.Table, err)
		case err != nil:
			return d.ScannedBytes, err
		}
		if b.Table == "spans" {
			rows, notes := spanServiceRows(b, services, ratio, billed, days, card)
			d.SpanServices = append(d.SpanServices, rows...)
			spanNotes = append(spanNotes, notes...)
		} else {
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
		}
		if len(sources)+len(services) == 0 {
			d.Gaps = append(d.Gaps, fmt.Sprintf("%s: read, and no record came back for the last %d days at one record in %d", b.Name, days, ratio))
		}
	}
	d.Cost = queryCost(card, d.ScannedBytes, d.SpanScannedBytes)
	u.Deep = d
	u.Notes = append(u.Notes, fmt.Sprintf("Log sources come from billed queries over the logs of the last %d days (scan --deep), one per bucket. A source's cost is its share of the content bytes read, applied to the bucket's billed ingest: an estimate, since Dynatrace bills a record by more than its content. A sampled bucket is read one record in N: its counts are the sample's times N, and a source with few records can be missing.", days))
	if d.SpanQueries > 0 {
		u.Notes = append(u.Notes, fmt.Sprintf("Span volume per service comes from billed queries over the spans of the last %d days (scan --deep), one per spans bucket. A query returns a count of spans and the sum of their ingest sizes as Dynatrace counts them (dt.ingest.size) per service, never a span. A sampled bucket is read one span in N: its counts are the sample's times N, and a service with few spans can be missing.", days))
		u.Notes = append(u.Notes, spanNotes...)
	}
	fmt.Fprintf(out, "%-12s %s\n", "deep", deepLine(d))
	for _, g := range d.Gaps {
		fmt.Fprintf(out, "%-12s deep scan, %s\n", "gap", g)
	}
	return d.ScannedBytes, nil
}

// spanServiceRows turns one spans bucket's answer into report rows, with
// what has to be said about them.
//
// A service's share is of the ingest bytes read, or of the spans when
// not every span carried a size. Its cost is that share of the bucket's
// billed trace ingest, and only that: the billing events hold what
// Dynatrace billed for trace ingest per bucket, and when they bill no
// byte there is nothing to share out and no row is priced. Ingest that
// is recorded and not billed, as a Full-Stack host's is, costs nothing
// here.
func spanServiceRows(b graph.StorageBucket, services []dynatrace.SpanService, ratio int, billed []dynatrace.BilledUsage, days int, card *cost.PriceCard) ([]graph.SpanServiceVolume, []string) {
	if len(services) == 0 {
		return nil, nil
	}
	var events, billedBytes int64
	for _, x := range billed {
		if x.Capability == dynatrace.TraceIngest && x.Bucket == b.Name {
			events += x.Events
			billedBytes += x.Bytes
		}
	}
	var bytes, spans, sized int64
	for _, s := range services {
		bytes += s.IngestBytes
		spans += s.Spans
		sized += s.Sized
	}
	bySize := bytes > 0 && sized == spans
	billedGiB := float64(billedBytes) / dynatrace.GiB
	price := dynatracePrice(card, traceIngestPriceKey)
	rows := make([]graph.SpanServiceVolume, 0, len(services))
	for _, s := range services {
		row := graph.SpanServiceVolume{Bucket: b.Name, Service: s.Service, ServiceID: s.ServiceID, Spans: s.Spans * int64(ratio),
			IngestBytes: s.IngestBytes * int64(ratio), SamplingRatio: ratio}
		switch {
		case bySize:
			row.Share = float64(s.IngestBytes) / float64(bytes)
		case spans > 0:
			row.Share = float64(s.Spans) / float64(spans)
		}
		row.BilledGiB = row.Share * billedGiB
		row.Cost = row.BilledGiB * price
		rows = append(rows, row)
	}
	var notes []string
	if !bySize {
		notes = append(notes, fmt.Sprintf("%s: %d of the %d spans read carry no ingest size, so a service's share is by span count.", b.Name, spans-sized, spans))
	}
	switch {
	case billedBytes > 0 && price > 0:
		notes = append(notes, fmt.Sprintf("%s: a service's cost is its share of the bucket's spans, applied to the %.4f GiB of trace ingest billed for the bucket in the last %d days: an estimate.", b.Name, billedGiB, days))
	case billedBytes > 0:
		notes = append(notes, fmt.Sprintf("%s: its services carry no cost. %.4f GiB of trace ingest was billed for the bucket in the last %d days, and the price card has no %s price.", b.Name, billedGiB, days, traceIngestPriceKey))
	case events > 0:
		notes = append(notes, fmt.Sprintf("%s: its services carry no cost. The bucket's %s of the last %d days bill no bytes, so there is no billed trace ingest to share out.",
			b.Name, plural(int(events), "trace ingest billing event", "trace ingest billing events"), days))
	default:
		notes = append(notes, fmt.Sprintf("%s: its services carry no cost. No trace ingest billing event names the bucket in the last %d days.", b.Name, days))
	}
	return rows, notes
}

// deepLine is the scan's one line on its billed queries.
func deepLine(d *graph.DeepScan) string {
	buckets := map[string]bool{}
	for _, s := range d.LogSources {
		buckets[s.Bucket] = true
	}
	found := plural(len(d.LogSources), "log source", "log sources")
	if d.SpanQueries > 0 {
		for _, s := range d.SpanServices {
			buckets[s.Bucket] = true
		}
		found += " and " + plural(len(d.SpanServices), "service with spans", "services with spans")
	}
	return fmt.Sprintf("%s over %s scanned %d bytes of a %d GiB budget: %s in %s, %s not read",
		plural(d.Queries, "billed query", "billed queries"), deepTables(d), d.ScannedBytes, d.BudgetBytes/dynatrace.GiB,
		found, plural(len(buckets), "bucket", "buckets"), plural(len(d.Gaps), "bucket", "buckets"))
}

// deepTables names the tables the deep scan's queries read.
func deepTables(d *graph.DeepScan) string {
	switch {
	case d.SpanQueries == 0:
		return "logs"
	case d.SpanQueries == d.Queries:
		return "spans"
	}
	return "logs and spans"
}
