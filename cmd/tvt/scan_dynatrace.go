package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/opsmastery/tvt/pkg/collect"
	"github.com/opsmastery/tvt/pkg/collect/datadog"
	"github.com/opsmastery/tvt/pkg/collect/dynatrace"
	"github.com/opsmastery/tvt/pkg/cost"
	"github.com/opsmastery/tvt/pkg/graph"
	"github.com/opsmastery/tvt/pkg/scan"
)

// dynatrace reports whether the scan reads a Dynatrace environment.
func (o scanOptions) dynatrace() bool { return o.Source == "dynatrace" }

// validateDynatrace checks the flags of a Dynatrace scan. The environment
// and the token come from the environment (DT_ENVIRONMENT,
// DT_PLATFORM_TOKEN), so no backend URL applies.
func (o scanOptions) validateDynatrace() error {
	for name, v := range map[string]string{"grafana": o.Grafana, "prom": o.Prom, "mimir": o.Mimir, "loki": o.Loki} {
		if v != "" {
			return fmt.Errorf("--%s does not apply to --source dynatrace", name)
		}
	}
	if len(o.PromQueryLogs)+len(o.MimirQueryLogs)+len(o.LokiQueryLogs)+len(o.GrafanaLogs) > 0 {
		return errors.New("query log and Grafana log files do not apply to --source dynatrace: it reads Dynatrace's own query log")
	}
	if o.Retry.Retries < 0 || o.Retry.Retries > 10 {
		return errors.New("--retries must be between 0 and 10")
	}
	if o.Retry.Base < 0 || o.Retry.Max < 0 || (o.Retry.Max > 0 && o.Retry.Base > o.Retry.Max) {
		return errors.New("--retry-backoff and --retry-max must not be negative, and --retry-backoff must not exceed --retry-max")
	}
	if o.Window < 1 {
		return errors.New("--window must be at least 1 day")
	}
	if o.DB == "" {
		return errors.New("--db must not be empty")
	}
	if o.ScanBudgetGiB != 0 && !o.Deep {
		return errors.New("--scan-budget-gib does nothing without --deep")
	}
	return nil
}

// newDynatraceClient builds the client; tests point it at a local server.
var newDynatraceClient = dynatrace.New

// runDynatraceScan reads one Dynatrace environment's metrics and their
// readers (ADR 0015) into in, then finishes like any scan. Every read is
// required: one that fails, or that the token may not make, fails the
// scan, because a reader tvt could not list would make its metrics look
// unread.
//
// It sends two kinds of DQL query, both bounded: over the metrics table
// and over dt.system.events. Neither scanned a byte on the tenant ADR
// 0015 was written from. It reads no logs, spans or events, unless the
// user asked for a deep scan (--deep with a budget): then deepScan
// sends billed queries over the logs, and nothing else changes.
func runDynatraceScan(ctx context.Context, o scanOptions, in scan.Inputs, start time.Time, getenv func(string) string, out io.Writer) error {
	if err := o.validateDeep(); err != nil {
		return err
	}
	c, err := newDynatraceClient(dynatrace.Options{Environment: getenv("DT_ENVIRONMENT"), PlatformToken: getenv("DT_PLATFORM_TOKEN")})
	if err != nil {
		return fmt.Errorf("%w (set DT_ENVIRONMENT and DT_PLATFORM_TOKEN)", err)
	}
	checks, err := c.Preflight(ctx)
	if err != nil {
		return err
	}
	var refused []string
	for _, ck := range checks {
		if !ck.OK {
			refused = append(refused, fmt.Sprintf("%s: %s (it gives %s)", ck.Source, ck.Detail, ck.Unlocks))
		}
	}
	if len(refused) > 0 {
		return fmt.Errorf("the platform token cannot read everything a scan needs, nothing was written:\n  %s", strings.Join(refused, "\n  "))
	}
	fmt.Fprintf(out, "%-12s the token can read all %d sources\n", "preflight", len(checks))

	var scanned int64
	inv, n, err := c.MetricInventory(ctx, o.Window)
	if err != nil {
		return err
	}
	scanned += n
	in.MetricsSource = scan.MetricsSourceDynatrace
	var series int64
	for _, m := range inv {
		in.Metrics = append(in.Metrics, collect.MetricCardinality{Metric: m.Key, ActiveSeries: m.Series})
		series += m.Series
	}
	fmt.Fprintf(out, "%-12s %s, %d series written in the last %d days (Dynatrace lists no further back)\n", "metrics",
		plural(len(inv), "metric key", "metric keys"), series, dynatrace.InventoryDays(o.Window))

	detectors, err := c.AnomalyDetectors(ctx)
	if err != nil {
		return err
	}
	slos, err := c.SLOs(ctx)
	if err != nil {
		return err
	}
	docs, docGaps, err := c.Documents(ctx)
	if err != nil {
		return err
	}
	readers := append(append(detectors, slos...), docs...)
	refs, unread := dynatrace.MetricRefs(readers)
	var own, readyMade int
	for _, r := range readers {
		if r.ReadyMade {
			readyMade++
		} else {
			own++
		}
	}
	fmt.Fprintf(out, "%-12s %s, %s, %s (%d ready-made ones are not readers)\n", "readers",
		plural(len(detectors), "anomaly detector", "anomaly detectors"), plural(len(slos), "SLO", "SLOs"),
		plural(len(docs)-readyMade, "dashboard or notebook", "dashboards and notebooks"), readyMade)
	gaps := append(docGaps, unread...)
	surfaces, skipped, err := c.UnreadSurfaces(ctx)
	if err != nil {
		return err
	}
	in.Direct = dynatraceReaders(readers, refs)

	logged, n, err := c.QueryLog(ctx, o.Window)
	if err != nil {
		return err
	}
	scanned += n
	obs := dynatrace.ObservedReads(logged)
	viewed := markDashboardViews(in.Direct, obs.Views)
	// A dashboard the log shows opened and the token cannot list is
	// private to its owner: its tiles are unseen.
	listed := map[string]bool{}
	for _, r := range readers {
		listed[r.ID] = true
	}
	private := 0
	for _, v := range obs.Views {
		if !listed[v.ID] {
			private++
		}
	}
	// The Document API lists what its token's user may see. A dashboard
	// or notebook private to someone else is not in the list, and nothing
	// says how many there are: always a gap, with the count the log proves.
	reason := "a dashboard or notebook private to another user is not listed for this token: a metric only it charts can look unread"
	if private > 0 {
		reason += fmt.Sprintf(". The query log shows %s opened that the token cannot list: what they ran is kept through the log, their stored tiles are unseen",
			plural(private, "such dashboard", "such dashboards"))
	}
	gaps = append(gaps, dynatrace.Gap{Source: privateDocuments, Reason: reason})
	gaps = append(gaps, surfaces...)
	in.Sources = append(in.Sources, dynatraceReaderSource(readers, gaps))
	in.Direct = append(in.Direct, dynatraceObserved(obs)...)
	ql := dynatraceQueryLogSource(logged, obs, start, in.Window)
	in.Sources = append(in.Sources, ql)
	fmt.Fprintf(out, "%-12s %s read, covering %s of the window; %s opened; %d of tvt's own runs dropped\n", "query log",
		plural(len(logged), "distinct query", "distinct queries"), percent(ql.Coverage), plural(viewed, "dashboard", "dashboards"), obs.OwnRuns)
	for _, g := range gaps {
		fmt.Fprintf(out, "%-12s %s: %s\n", "gap", g.Source, g.Reason)
	}
	for _, g := range obs.Gaps {
		fmt.Fprintf(out, "%-12s %s: %s\n", "gap", g.Source, g.Reason)
	}
	billed, n, err := c.BillingUsage(ctx, o.Window)
	if err != nil {
		return err
	}
	scanned += n
	// finish stores what the scan sent, prints it, and writes the scan.
	// It runs after the last request.
	finish := func(more int64) error {
		var deep *graph.DeepScan
		if in.BackendUsage != nil {
			deep = in.BackendUsage.Deep
		}
		var overSpans int64
		if deep != nil {
			overSpans = deep.SpanScannedBytes
		}
		in.Footprint = dynatraceFootprint(c, scanned+more, overSpans, skipped, in.PriceCard)
		for i := range in.Footprint {
			if deep != nil && in.Footprint[i].LimitBytes > 0 {
				in.Footprint[i].LimitBytes = max(in.Footprint[i].LimitBytes, deep.QueryLimitBytes)
			}
		}
		fmt.Fprintf(out, "%-12s %s\n", "footprint", footprintLine(in.Footprint, in.PriceCard, deep))
		return finishScan(ctx, o, in, start, out)
	}
	in.BilledUsage = dynatraceBilledUsage(billed, in.PriceCard)
	fmt.Fprintf(out, "%-12s %s\n", "billing", billedUsageLine(in.BilledUsage, o.Window, in.PriceCard))
	ui := usageInputs{window: o.Window, billed: billed, tables: obs.Tables, logCoverage: ql.Coverage, minCoverage: in.MinCoverage, card: in.PriceCard}
	usage, n, err := readDynatraceUsage(ctx, c, ui)
	if err != nil {
		return err
	}
	scanned += n
	in.BackendUsage = usage
	fmt.Fprintf(out, "%-12s %s\n", "storage", usageLine(usage))
	if o.Deep {
		// The only billed queries of a scan, and only on request.
		n, err := deepScan(ctx, c, usage, billed, o.Window, o.ScanBudgetGiB, in.PriceCard, out)
		if err != nil {
			return err
		}
		scanned += n
	}
	fmt.Fprintf(out, "%-12s %d bytes scanned by tvt's queries\n", "grail", scanned)

	in.DefaultIntervalReason = "Dynatrace is not priced per series interval"
	if in.PriceCard == nil || in.PriceCard.DataPointPrice() <= 0 {
		// A card without Dynatrace prices says nothing about this bill.
		in.PriceCard = nil
		fmt.Fprintf(out, "%-12s not priced: set pricecard in tvt.yaml to dynatrace-dps (list prices) or a card with your own dynatrace rates\n", "cost")
		return finish(0)
	}
	days := dynatrace.InventoryDays(o.Window)
	// Custom keys first, then Dynatrace's own: one count per batch of keys.
	var custom, builtIn []string
	seriesBy := map[string]int64{}
	for _, m := range inv {
		seriesBy[m.Key] = m.Series
		if dynatrace.BuiltIn(m.Key) {
			builtIn = append(builtIn, m.Key)
		} else {
			custom = append(custom, m.Key)
		}
	}
	var pointBytes int64
	points := map[string]int64{}
	var customPoints, builtInPoints int64
	for _, keys := range [][]string{custom, builtIn} {
		got, b, err := c.MetricDataPoints(ctx, keys, days)
		if err != nil {
			return err
		}
		pointBytes += b
		for _, k := range keys {
			points[k] = got[k]
			if dynatrace.BuiltIn(k) {
				builtInPoints += got[k]
			} else {
				customPoints += got[k]
			}
		}
	}
	// The bill for the same days the data points were counted over: the
	// window's own total reaches further back than Dynatrace counts
	// metric data points.
	sameDays := billed
	if days != o.Window {
		if sameDays, n, err = c.BillingUsage(ctx, days); err != nil {
			return err
		}
		pointBytes += n
	}
	// Billed queries of the same days, for what the query log accounts for.
	spend := usage.QuerySpend
	if days != o.Window {
		short, n, err := c.QuerySpends(ctx, days)
		if err != nil {
			return err
		}
		pointBytes += n
		ui.window, ui.spend, ui.billed = days, short, sameDays
		spend = dynatraceSpendRows(ui)
	}
	recs, builtInBilled, hostPoints := reconcileDynatrace(sameDays, spend, metricPoints{len(custom), len(builtIn), customPoints, builtInPoints}, days, in.ReconcileTolerance, in.PriceCard)
	in.Reconciliations = recs
	in.MetricIntervals = map[string]scan.MetricInterval{}
	for k, n := range points {
		mi := dataPointInterval(seriesBy[k], n, days)
		switch {
		case !dynatrace.BuiltIn(k):
		case builtInBilled:
			mi.How += builtInPriced
		case hostPoints > 0:
			mi = scan.MetricInterval{How: mi.How + fmt.Sprintf(builtInHostBilled, hostPoints)}
		default:
			mi = scan.MetricInterval{How: mi.How + builtInNotBilled}
		}
		in.MetricIntervals[k] = mi
	}
	builtInNote := "priced like custom ones, which is too high where host or application monitoring includes them"
	switch {
	case builtInBilled:
	case hostPoints > 0:
		builtInNote = fmt.Sprintf("not priced: the bill holds %d data points from host monitoring and does not say which keys they are of", hostPoints)
	default:
		builtInNote = "in no billing event of those days, so they cost nothing here"
	}
	fmt.Fprintf(out, "%-12s %s priced by the data points ingested in the last %d days, at %s: %d custom, %d built-in (dt.*), %s. An estimate: Dynatrace records no bill per metric key (%d bytes scanned)\n",
		"cost", plural(len(inv), "metric key", "metric keys"), days, in.PriceCard.Name, len(custom), len(builtIn), builtInNote, pointBytes)
	for _, r := range recs {
		fmt.Fprintf(out, "%-12s %s\n", "reconcile", reconciliationLine(r))
	}
	return finish(pointBytes)
}

// dynatraceReaders turns the stored readers into consumers with their
// metric reads. An anomaly detector and an SLO always protect what they
// read. A dashboard or notebook is a stored chart: it protects only when
// the query log shows it was opened (dynatraceObserved).
func dynatraceReaders(readers []dynatrace.Reader, refs []dynatrace.MetricRef) []scan.DirectReader {
	type key struct{ kind, id string }
	reads := map[key][]scan.DirectRead{}
	for _, r := range refs {
		k := key{r.Kind, r.ID}
		rd := scan.DirectRead{Metric: r.Metric, AllLabels: r.AllDims, Assumed: r.Assumed, Labels: dimLabels(r.By, r.Filtered)}
		if r.Assumed {
			rd.Reasons = []string{"a query of this reader could not be read in full"}
		}
		reads[k] = append(reads[k], rd)
	}
	var out []scan.DirectReader
	for _, r := range readers {
		if r.ReadyMade {
			continue
		}
		c := graph.Consumer{ID: "dt:" + r.Kind + ":" + r.ID, Name: r.Name, Expr: strings.Join(r.Queries, "\n")}
		switch r.Kind {
		case dynatrace.KindAnomalyDetector:
			c.Kind = graph.ConsumerAlertRule
		case dynatrace.KindSLO:
			c.Kind = graph.ConsumerSLO
		default:
			c.Kind = graph.ConsumerDashboardPanel
			c.Name = r.Kind + ": " + r.Name
		}
		out = append(out, scan.DirectReader{Consumer: c, Reads: reads[key{r.Kind, r.ID}]})
	}
	return out
}

// markDashboardViews stamps each dashboard the query log shows opened
// with its last view, so what it charts is keep_high like a viewed
// Grafana dashboard's, and returns how many were. A view of a dashboard
// tvt did not list changes nothing here: the queries it ran are app reads
// all the same (dynatraceObserved).
func markDashboardViews(readers []scan.DirectReader, views []dynatrace.DashboardView) int {
	last := map[string]time.Time{}
	for _, v := range views {
		last["dt:"+dynatrace.KindDashboard+":"+v.ID] = v.Last
	}
	n := 0
	for i := range readers {
		if at, ok := last[readers[i].Consumer.ID]; ok {
			readers[i].Consumer.LastViewed = at
			n++
		}
	}
	return n
}

func dimLabels(by, filtered []string) []graph.LabelRef {
	var out []graph.LabelRef
	for _, d := range by {
		out = append(out, graph.LabelRef{Name: d, Use: graph.LabelGroup})
	}
	for _, d := range filtered {
		out = append(out, graph.LabelRef{Name: d, Use: graph.LabelMatch})
	}
	return out
}

// dynatraceObserved turns the query log's reads into three consumers, one
// per kind of sender (ADR 0015, decisions 5 and 6):
//
//   - a query sent with a token is an ad hoc read;
//   - a query sent from a Dynatrace app is someone looking at a
//     dashboard, a notebook or another app, so it counts as a view;
//   - a query Dynatrace ran itself is a stored reader. When tvt listed
//     that reader, its metric is already protected. When it did not (a
//     kind of detector or workflow tvt does not read), the metric is
//     protected all the same: nobody looked, but something depends on it.
func dynatraceObserved(obs dynatrace.Observed) []scan.DirectReader {
	api := scan.DirectReader{Consumer: graph.Consumer{ID: "qlog:dt:api", Kind: graph.ConsumerAdhocQuery,
		Name: "Dynatrace queries sent with a token (query log)"}}
	app := scan.DirectReader{Consumer: graph.Consumer{ID: "qlog:dt:app", Kind: graph.ConsumerDashboardPanel,
		Name: "Dynatrace app queries: dashboards, notebooks and other apps (query log)"}}
	sys := scan.DirectReader{Consumer: graph.Consumer{ID: "dt:system", Kind: graph.ConsumerExternal,
		Name: "queries Dynatrace runs itself: detectors and other stored readers (query log)"}}
	for _, r := range obs.Metrics {
		rd := scan.DirectRead{Metric: r.Metric, AllLabels: r.AllDims, Assumed: r.Assumed, Labels: dimLabels(r.By, r.Filtered), LastSeen: r.Last}
		if r.Assumed {
			rd.Reasons = []string{"a logged query could not be read in full"}
		}
		switch r.Class {
		case dynatrace.ClassAPI:
			api.Reads = append(api.Reads, rd)
		case dynatrace.ClassApp:
			app.Reads = append(app.Reads, rd)
			if r.Last.After(app.Consumer.LastViewed) {
				app.Consumer.LastViewed = r.Last
			}
		case dynatrace.ClassSystem:
			rd.LastSeen = time.Time{} // a dependency, not a dated read
			sys.Reads = append(sys.Reads, rd)
		}
	}
	var out []scan.DirectReader
	for _, d := range []scan.DirectReader{api, app, sys} {
		if len(d.Reads) > 0 {
			out = append(out, d)
		}
	}
	return out
}

// privateDocuments is the gap source of dashboards and notebooks the
// Document API does not list for the scan's token.
const privateDocuments = "private documents"

// dynatraceReaderSource is the coverage row of the stored readers: of
// the places a reader of a metric can live, the share tvt read.
//
// Each place counts the same, whatever its size: anomaly detectors, SLOs,
// dashboards and notebooks, and each surface tvt names as unread
// (private documents, workflows, classic metric events, classic reads).
// A place tvt lists counts for the share of its readers tvt read in full.
// Every unread reader and surface is a line of the gap, and the coverage
// lowers the confidence of every Dynatrace candidate (scan.scoreCandidates).
func dynatraceReaderSource(readers []dynatrace.Reader, gaps []dynatrace.Gap) graph.SourceCoverage {
	s := graph.SourceCoverage{Source: scan.SourceDynatraceReaders, Configured: true, Coverage: 1}
	// The three places tvt lists, with how many of the tenant's own
	// readers each holds and how many of those it could not read in full.
	const detectors, slos, documents = 0, 1, 2
	place := func(kind string) int {
		switch kind {
		case dynatrace.KindAnomalyDetector:
			return detectors
		case dynatrace.KindSLO:
			return slos
		}
		return documents
	}
	var own, bad [3]int
	name := map[string]int{}
	for _, r := range readers {
		if !r.ReadyMade {
			own[place(r.Kind)]++
			name[fmt.Sprintf("%s %q", r.Kind, r.Name)] = place(r.Kind)
		}
	}
	unreadSurfaces := 0
	seen := map[string]bool{}
	var lines []string
	for _, g := range gaps {
		lines = append(lines, g.Source+": "+g.Reason)
		if seen[g.Source] {
			continue
		}
		seen[g.Source] = true
		if p, ok := name[g.Source]; ok {
			bad[p]++
		} else {
			unreadSurfaces++
		}
	}
	read := 0.0
	for p := range own {
		if own[p] == 0 {
			read++ // listed, and empty: nothing there to miss
			continue
		}
		read += float64(max(own[p]-bad[p], 0)) / float64(own[p])
	}
	s.Coverage = read / float64(len(own)+unreadSurfaces)
	sort.Strings(lines)
	const maxLines = 8
	if len(lines) > maxLines {
		lines = append(lines[:maxLines:maxLines], fmt.Sprintf("and %d more", len(lines)-maxLines))
	}
	s.Gap = strings.Join(lines, "\n")
	return s
}

// queryScanLimit is the scan cap every DQL query of a scan carries.
const queryScanLimit = 1 << 30

// queryPriceKey is the rate card key tvt prices its own scanned bytes
// at: the dearest thing a default scan's bytes could be billed as.
const queryPriceKey = "LOG_MANAGEMENT_ANALYZE"

// dynatraceFootprint is what the scan sent the tenant: requests by API
// as the client counted them, the bytes Grail said its queries scanned
// with their cost at the card's query prices (overSpans of the bytes
// were scanned over spans, and are priced as a trace query), and the
// sources it was refused.
func dynatraceFootprint(c *dynatrace.Client, scanned, overSpans int64, skipped []dynatrace.Skipped, card *cost.PriceCard) []graph.Footprint {
	skip := map[string]string{}
	for _, s := range skipped {
		if s.Source == dynatrace.SurfaceWorkflows {
			skip[dynatrace.APIWorkflows] = s.Reason
		}
	}
	apis, writes := c.Footprint()
	var out []graph.Footprint
	for _, a := range apis {
		f := graph.Footprint{API: a.API, Requests: a.Requests, Skipped: skip[a.API]}
		if a.API == dynatrace.APIGrailQuery {
			f.ScannedBytes, f.LimitBytes = scanned, queryScanLimit
			f.Cost = queryCost(card, scanned, overSpans)
		}
		out = append(out, f)
	}
	// The client counts writes in all, not by API. Any would be a bug:
	// put them where they cannot be missed.
	if writes > 0 && len(out) > 0 {
		out[0].Writes = writes
	}
	return out
}

// footprintLine is the scan's line on what it sent.
func footprintLine(fp []graph.Footprint, card *cost.PriceCard, deep *graph.DeepScan) string {
	var total, writes, scanned int64
	var spent float64
	var apis, skipped []string
	for _, f := range fp {
		total += f.Requests
		writes += f.Writes
		scanned += f.ScannedBytes
		spent += f.Cost
		apis = append(apis, fmt.Sprintf("%s %d", f.API, f.Requests))
		if f.Skipped != "" {
			skipped = append(skipped, f.API)
		}
	}
	s := fmt.Sprintf("%s (%s), %s; %d bytes scanned by tvt's queries", plural(int(total), "request", "requests"), strings.Join(apis, ", "),
		plural(int(writes), "write", "writes"), scanned)
	if card != nil && card.Dynatrace != nil && card.Dynatrace.Capabilities[queryPriceKey] > 0 {
		s += fmt.Sprintf(", at most %.6f %s at %s's query price", spent, card.Currency, card.Name)
	}
	switch {
	case deep == nil:
		s += "; each query capped at 1 GiB scanned, and none reads logs, spans or events"
	case deep.SpanQueries > 0:
		switch {
		case dynatracePrice(card, queryPriceKey) > 0 && dynatracePrice(card, traceQueryPriceKey) > 0:
			s += ", the bytes scanned over spans at its trace query price"
		case dynatracePrice(card, queryPriceKey) > 0:
			s += fmt.Sprintf(", the bytes scanned over spans not priced (the card has no %s price)", traceQueryPriceKey)
		}
		s += fmt.Sprintf("; %s over %s (--deep) scanned %d of those bytes, %d of them over spans, under a %d GiB budget, each capped at what was left of it; every other query capped at 1 GiB, and none reads events",
			plural(deep.Queries, "billed query", "billed queries"), deepTables(deep), deep.ScannedBytes, deep.SpanScannedBytes, deep.BudgetBytes/dynatrace.GiB)
	default:
		s += fmt.Sprintf("; %s over logs (--deep) scanned %d of those bytes under a %d GiB budget, each capped at what was left of it; every other query capped at 1 GiB, and none reads spans or events",
			plural(deep.Queries, "billed query", "billed queries"), deep.ScannedBytes, deep.BudgetBytes/dynatrace.GiB)
	}
	if len(skipped) > 0 {
		s += "; skipped: " + strings.Join(skipped, ", ")
	}
	return s
}

// dynatraceQueryLogSource is the coverage row of the query log: the share
// of the window since its earliest logged query. A tenant, or a log, that
// is younger than the window cannot vouch for all of it. This does not
// see a hole inside the logged span.
func dynatraceQueryLogSource(logged []dynatrace.LoggedQuery, obs dynatrace.Observed, start time.Time, window time.Duration) graph.SourceCoverage {
	s := graph.SourceCoverage{Source: scan.SourceDynatraceQueryLog, Configured: true}
	var lines []string
	var first time.Time
	for _, l := range logged {
		if first.IsZero() || l.First.Before(first) {
			first = l.First
		}
	}
	switch {
	case first.IsZero():
		lines = append(lines, "no query was logged in the window, so it cannot show what was read")
	case first.Before(start):
		s.Coverage = min(1, float64(start.Sub(first))/float64(window))
	}
	for _, g := range obs.Gaps {
		lines = append(lines, g.Reason)
	}
	s.Gap = strings.Join(lines, "\n")
	return s
}

// billingEstimate is said of every figure that comes from billing usage
// events: Dynatrace calls them near real-time estimates.
const billingEstimate = "Dynatrace's estimate of the bill, not the invoice"

// dynatraceBilledUsage turns the billing usage events' sums into stored
// rows: each in the unit its capability is priced in, at the card's
// price when the card has one, with how the figure was arrived at.
func dynatraceBilledUsage(billed []dynatrace.BilledUsage, card *cost.PriceCard) []graph.BilledUsage {
	out := make([]graph.BilledUsage, 0, len(billed))
	for _, b := range billed {
		u := graph.BilledUsage{Capability: b.Capability, Bucket: b.Bucket, MetricSource: b.MetricSource, Host: b.Host,
			Events: b.Events, First: b.First, Last: b.Last}
		from := fmt.Sprintf("%s summed: %s", plural(int(b.Events), "billing usage event", "billing usage events"), billingEstimate)
		key, q, unit, ok := b.Quantity()
		switch {
		case !ok:
			u.Method = from + ". Not priced: tvt has no recorded billing event of this capability to read its unit from"
		default:
			u.Key, u.Quantity, u.Unit = key, q, unit
			price := 0.0
			if card != nil && card.Dynatrace != nil {
				price = card.Dynatrace.Capabilities[key]
			}
			switch {
			case card == nil || card.Dynatrace == nil:
				u.Method = from + ". Not priced: the scan has no price card with Dynatrace rates"
			case price <= 0:
				u.Method = fmt.Sprintf("%s. Not priced: %s has no %s price", from, card.Name, key)
			default:
				u.Cost = q * price
				u.Method = fmt.Sprintf("%s, at %s's %s price", from, card.Name, key)
				if b.Capability == metricIngestCapability && b.MetricSource == hostMetricSource {
					u.Method += hostMetricAllowance
				}
			}
		}
		out = append(out, u)
	}
	return out
}

// billedUsageLine is the scan's one line on what the billing usage events
// hold.
func billedUsageLine(usage []graph.BilledUsage, days int, card *cost.PriceCard) string {
	if len(usage) == 0 {
		return fmt.Sprintf("no billing usage event in the last %d days, so nothing tvt attributes can be checked against the bill", days)
	}
	caps := map[string]bool{}
	var total float64
	unpriced := 0
	for _, u := range usage {
		caps[u.Capability] = true
		total += u.Cost
		if u.Cost == 0 {
			unpriced++
		}
	}
	s := fmt.Sprintf("%s billed in the last %d days, in %s", plural(len(caps), "capability", "capabilities"), days,
		plural(len(usage), "row by bucket, metric source and host", "rows by bucket, metric source and host"))
	if card != nil && card.Dynatrace != nil {
		s += fmt.Sprintf(": %.6f %s at %s", total, card.Currency, card.Name)
		if unpriced > 0 {
			s += fmt.Sprintf(" (%s not priced)", plural(unpriced, "row", "rows"))
		}
	}
	return s + ". " + billingEstimate
}

// builtInPriced is added to how a built-in key was priced. Dynatrace's
// rate card has one price per metric data point, so tvt prices a dt.* key
// like a custom one. A contract that includes some with host or
// application monitoring makes that figure too high.
const builtInPriced = "; a Dynatrace built-in metric, priced like a custom one: if host or application monitoring includes it in your contract, this is too high"

// builtInNotBilled is how a built-in key is priced when the billing
// events of the same days hold the custom keys' data points and no more.
const builtInNotBilled = "; a Dynatrace built-in metric, not billed: the billing events of the same days hold the custom keys' data points and no more"

// builtInHostBilled is how a built-in key is priced when the custom keys
// match the bill once the data points host monitoring sent are set apart.
// Those points are on the bill, and no billing event names their keys.
const builtInHostBilled = "; a Dynatrace built-in metric, not priced: the custom keys' data points match the bill without the %d from host monitoring, and no billing event says which keys those are of"

// hostMetricSource is the monitoring_source of metric ingest from a host
// in Full-Stack mode, as recorded. No other host mode was, so a source
// tvt does not know stays in the total the keys are compared with.
const hostMetricSource = "fullstack"

// hostMetricCapability names the reconciliation of those data points,
// apart from the rest of metric ingest.
const hostMetricCapability = metricIngestCapability + " (" + hostMetricSource + ")"

// hostMetricAllowance is added to how host-sourced metric ingest was
// priced. Full-Stack Monitoring includes an allowance of data points, and
// the billing events do not say how many of these it covered.
const hostMetricAllowance = ". Sent by Full-Stack hosts: Full-Stack Monitoring includes an allowance of data points, so this can be too high"

// metricIngest is the billing event type, and rate card key, of metric
// ingest.
const (
	metricIngestCapability = "Metrics - Ingest & Process"
	metricIngestKey        = "METRICS_INGEST"
)

// metricPoints is what tvt counted for the tenant's metric keys.
type metricPoints struct {
	customKeys, builtInKeys     int
	customPoints, builtInPoints int64
}

// billingLag is said of every comparison with billing events.
const billingLag = "Billing events arrive hours late, so tvt's count holds the newest hours and the billed one does not yet"

// reconcileDynatrace compares what tvt attributes per capability with
// the billing usage events of the same days, and says whether built-in
// metric keys are billed. The last result is the data points host
// monitoring sent, when they had to be set apart for the keys to match.
//
// Dynatrace bills metric ingest as one total: no event names a key. tvt
// counts data points per key, so the totals show which keys the bill
// holds. When the custom keys' data points alone reconcile, the built-in
// (dt.*) keys were not billed. When all keys' do, they were. When the
// custom keys' match only without the data points a Full-Stack host sent,
// those are reported apart and built-in keys are not priced: some may be
// on the bill, and no event says which. When nothing matches, tvt cannot
// tell: every key stays priced by its own data points and the difference
// is reported, never spread over the keys. Of several that match, the
// closest wins.
//
// Log ingest and retention are billed per bucket and attributed to
// buckets as billed. Log queries are billed per query and attributed to
// the queries the query log holds under the same ID.
func reconcileDynatrace(billed []dynatrace.BilledUsage, spend []graph.QuerySpend, m metricPoints, days int, tolerance float64, card *cost.PriceCard) ([]graph.Reconciliation, bool, int64) {
	if len(billed) == 0 {
		// Nothing to check against: built-in keys stay priced, and say so.
		return nil, true, 0
	}
	type sum struct {
		key, unit string
		quantity  float64
	}
	sums := map[string]*sum{}
	bucketed := map[string]float64{}
	var hostPoints, setApart int64
	for _, b := range billed {
		if b.Capability == metricIngestCapability && b.MetricSource == hostMetricSource {
			hostPoints += b.DataPoints
		}
		key, q, unit, ok := b.Quantity()
		if !ok {
			continue // listed unpriced in billed_usage: no unit to compare in
		}
		if sums[b.Capability] == nil {
			sums[b.Capability] = &sum{key: key, unit: unit}
		}
		sums[b.Capability].quantity += q
		if b.Bucket != "" {
			bucketed[b.Capability] += q
		}
	}
	// What the query log accounts for of each query capability: the
	// billed queries it holds under the same ID.
	logged := map[string]float64{}
	querySpend := map[string]bool{}
	for _, s := range spend {
		querySpend[s.Capability] = true
		if s.Digest != "" || s.Table != "" {
			logged[s.Capability] += s.GiB
		}
	}
	if sums[metricIngestCapability] == nil && m.customPoints+m.builtInPoints > 0 {
		sums[metricIngestCapability] = &sum{key: metricIngestKey, unit: "data points"}
	}
	price := func(key string) float64 {
		if card == nil || card.Dynatrace == nil {
			return 0
		}
		return card.Dynatrace.Capabilities[key]
	}
	tolerance = scan.ReconcileTolerance(tolerance)
	builtInBilled := true
	var out []graph.Reconciliation
	for capability, s := range sums {
		r := graph.Reconciliation{Capability: capability, Key: s.key, Unit: s.unit, Days: days, Billed: s.quantity, Tolerance: tolerance}
		if capability != metricIngestCapability {
			switch {
			case querySpend[capability]:
				r.Attributed = min(logged[capability], s.quantity)
				r.Note = "Attributed to the queries the query log holds under a billed query's ID. A billed query the log does not hold is unattributed"
			case bucketed[capability] > 0:
				r.Attributed = bucketed[capability]
				r.Note = "Attributed to buckets, as the billing events name them. What a service or a log source inside a bucket costs is not billed apart, so it is not attributed further"
			default:
				r.Note = "No billing event of this capability names a bucket or a query, so all of it is unattributed"
			}
			out = append(out, scan.Reconcile(r, price(s.key)))
			continue
		}
		customOnly, all := float64(m.customPoints), float64(m.customPoints+m.builtInPoints)
		counted := fmt.Sprintf("tvt counted %d data points on %s and %d on %s", m.customPoints, plural(m.customKeys, "custom metric key", "custom metric keys"),
			m.builtInPoints, plural(m.builtInKeys, "built-in (dt.*) key", "built-in (dt.*) keys"))
		rest := s.quantity - float64(hostPoints)
		// The reading closest to the bill, of those within tolerance. On a
		// tie the earlier one: setting points apart explains the least.
		const (
			none = iota
			customKeys
			allKeys
			customAndHost
		)
		reading, off := none, math.Inf(1)
		try := func(as int, billed, counted float64) {
			if d := math.Abs(billed - counted); d < off && scan.Reconciles(billed, counted, tolerance) {
				reading, off = as, d
			}
		}
		try(customKeys, s.quantity, customOnly)
		try(allKeys, s.quantity, all)
		if hostPoints > 0 {
			try(customAndHost, rest, customOnly)
		}
		switch reading {
		case customKeys:
			r.Attributed, builtInBilled = customOnly, false
			r.Note = counted + ". The custom keys' count matches the bill, so the built-in keys were not billed and cost nothing here"
		case allKeys:
			r.Attributed = all
			r.Note = counted + ". All keys together match the bill, so built-in keys are billed like custom ones"
		case customAndHost:
			r.Billed, r.Attributed, builtInBilled, setApart = rest, customOnly, false, hostPoints
			r.Note = counted + fmt.Sprintf(". The custom keys' count matches the bill without the %d data points from host monitoring, which are compared apart. No billing event says which keys those are of, so the built-in keys are not priced", hostPoints)
			host := float64(hostPoints)
			out = append(out, scan.Reconcile(graph.Reconciliation{Capability: hostMetricCapability, Key: s.key, Unit: s.unit, Days: days, Billed: host, Attributed: host, Tolerance: tolerance,
				Note: "Attributed to host monitoring, as the billing events name the source. They name no metric key, so it is not attributed further. Full-Stack Monitoring includes an allowance of data points, and the events do not say how many of these it covered"}, price(s.key)))
		default:
			r.Attributed = all
			r.Note = counted + ". Neither the custom keys alone nor all keys together match the bill, so tvt cannot tell which built-in keys were billed: every key stays priced by its own data points, and the difference is unattributed"
		}
		r.Note += ". " + billingLag
		out = append(out, scan.Reconcile(r, price(s.key)))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Capability < out[j].Capability })
	return out, builtInBilled, setApart
}

// reconciliationLine is the scan's line on one capability.
func reconciliationLine(r graph.Reconciliation) string {
	s := fmt.Sprintf("%s: billed %.6g %s in the last %d days, tvt attributes %.6g", r.Capability, r.Billed, r.Unit, r.Days, r.Attributed)
	tol := fmt.Sprintf("%.3g%%", r.Tolerance*100)
	switch {
	case r.Capability == hostMetricCapability:
		return fmt.Sprintf("%s: billed %.6g %s in the last %d days, from host monitoring and of no named metric key", r.Capability, r.Billed, r.Unit, r.Days)
	case r.Unattributed == 0:
		return s + ": they match"
	case r.Billed <= 0:
		return s + ": nothing was billed, so none of it reconciles"
	}
	share := math.Abs(r.Unattributed) / r.Billed * 100
	side := "more than was billed"
	if r.Unattributed > 0 {
		side = "of the bill unattributed"
	}
	if r.Within {
		return fmt.Sprintf("%s: %.1f%% %s, within %s", s, share, side, tol)
	}
	return fmt.Sprintf("%s: %.1f%% %s, outside %s (reconcile_tolerance): %.6g %s unattributed", s, share, side, tol, r.Unattributed, r.Unit)
}

// dataPointInterval turns a metric's ingested data points into the
// interval its series would be written at to produce them, which is what
// the cost math counts samples from. No data point, no cost.
func dataPointInterval(series, points int64, days int) scan.MetricInterval {
	how := fmt.Sprintf("%d data points ingested in the last %d days, as an effective interval", points, days)
	if series <= 0 || points <= 0 {
		return scan.MetricInterval{How: how}
	}
	window := time.Duration(days) * 24 * time.Hour
	return scan.MetricInterval{Interval: time.Duration(float64(window) * float64(series) / float64(points)), How: how}
}

// dynatraceUsageDays is how far back tvt usage reads the query log.
const dynatraceUsageDays = 30

// runDynatraceUsage writes when each Dynatrace dashboard was last opened
// as the usage CSV. Like the Datadog one it writes no tvt.db.
func runDynatraceUsage(ctx context.Context, o usageOptions, getenv func(string) string, stdout, stderr io.Writer) error {
	c, err := newDynatraceClient(dynatrace.Options{Environment: getenv("DT_ENVIRONMENT"), PlatformToken: getenv("DT_PLATFORM_TOKEN")})
	if err != nil {
		return fmt.Errorf("%w (set DT_ENVIRONMENT and DT_PLATFORM_TOKEN)", err)
	}
	r, err := c.Usage(ctx, dynatraceUsageDays)
	if err != nil {
		return err
	}
	rows := make([]datadog.Usage, 0, len(r.Usage))
	for _, u := range r.Usage {
		rows = append(rows, datadog.Usage{Kind: u.Kind, ID: u.ID, Title: u.Name, LastUsed: u.LastUsed, Source: u.Source})
	}
	summary := stdout
	if o.Out == "-" {
		summary = stderr // keep standard output for the CSV
		if err := writeUsageCSV(stdout, "dynatrace", rows); err != nil {
			return err
		}
	} else if err := writeUsageFile(o.Out, "dynatrace", rows); err != nil {
		return err
	}
	fmt.Fprintf(summary, "Read %d anomaly detectors, %d SLOs, %d dashboards and %d notebooks.\n", r.Detectors, r.SLOs, r.Dashboards, r.Notebooks)
	fmt.Fprintf(summary, "Wrote %d rows to %s: dashboards the query log shows opened.\n", len(rows), o.Out)
	if r.LogFrom.IsZero() {
		fmt.Fprintf(summary, "The query log holds no query in the last %d days, so it shows no view.\n", dynatraceUsageDays)
	} else {
		fmt.Fprintf(summary, "Views from the query log since %s. A view before that is not seen.\n", r.LogFrom.Format(time.RFC3339))
	}
	if len(r.Gaps) > 0 {
		fmt.Fprintf(summary, "No evidence for %d assets (no row, so never retired). Detectors, SLOs and notebooks never get a row: the log shows no use of them.\n", len(r.Gaps))
		if o.Gaps {
			for _, g := range r.Gaps {
				fmt.Fprintf(summary, "  %s %s (%s): %s\n", g.Kind, g.ID, g.Name, g.Reason)
			}
		} else {
			fmt.Fprintln(summary, "Run with --gaps to list them.")
		}
	}
	return nil
}
