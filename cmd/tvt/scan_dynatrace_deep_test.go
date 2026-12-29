package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/opsmastery/tvt/pkg/collect/dynatrace"
	"github.com/opsmastery/tvt/pkg/cost"
	"github.com/opsmastery/tvt/pkg/graph"
	"github.com/opsmastery/tvt/pkg/report"
)

// billedTable says whether a DQL query reads a table Dynatrace bills by
// the bytes scanned: anything fetched but dt.system.events.
func billedTable(q string) bool {
	return strings.HasPrefix(q, "fetch ") && !strings.HasPrefix(q, "fetch dt.system.events")
}

// A scan that was not asked to go deep sends no billed query, priced or
// not: every query reads metrics or dt.system.events.
func TestScanDynatraceDefaultSendsNoBilledQuery(t *testing.T) {
	for _, cfgText := range []string{"", "pricecard: dynatrace-dps\nscan_budget_gib: 5\n"} {
		setNowAt(t, dynatraceScanTime)
		f := newFakeDynatrace(t)
		dir := t.TempDir()
		o := scanOptions{Source: "dynatrace", DB: filepath.Join(dir, "tvt.db"), Window: 30}
		if cfgText != "" {
			o.Config = filepath.Join(dir, "tvt.yaml")
			if err := os.WriteFile(o.Config, []byte(cfgText), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		var out bytes.Buffer
		if err := runScan(context.Background(), o, dynatraceEnv, &out); err != nil {
			t.Fatal(err)
		}
		if len(f.queries) == 0 {
			t.Fatal("the scan sent no query")
		}
		for _, q := range f.queries {
			if billedTable(q) {
				t.Errorf("config %q: a default scan sent a billed query: %s", cfgText, q)
			}
		}
		if !strings.Contains(out.String(), "none reads logs, spans or events") || strings.Contains(out.String(), "deep") {
			t.Errorf("config %q: output of a default scan:\n%s", cfgText, out.String())
		}
	}
}

// deepScanOf runs a deep scan of the fixtures and returns its output,
// its error and the stored report.
func deepScanOf(t *testing.T, f *fakeDynatrace, budget int) (string, error, *report.Report, []byte) {
	t.Helper()
	setNowAt(t, dynatraceScanTime)
	dir := t.TempDir()
	db, cfg := filepath.Join(dir, "tvt.db"), filepath.Join(dir, "tvt.yaml")
	if err := os.WriteFile(cfg, []byte("pricecard: dynatrace-dps\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err := runScan(context.Background(), scanOptions{Source: "dynatrace", DB: db, Window: 30, Config: cfg, Deep: true, ScanBudgetGiB: budget}, dynatraceEnv, &out)
	if err != nil {
		if _, serr := os.Stat(db); serr == nil {
			t.Error("a failed deep scan wrote a database")
		}
		return out.String(), err, nil, nil
	}
	jsonPath, htmlPath := filepath.Join(dir, "report.json"), filepath.Join(dir, "report.html")
	if err := runReport(context.Background(), reportOptions{DB: db, Config: cfg, JSON: jsonPath, HTML: htmlPath, Top: 50}, io.Discard); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatal(err)
	}
	var rep report.Report
	if err := json.Unmarshal(raw, &rep); err != nil {
		t.Fatal(err)
	}
	html, err := os.ReadFile(htmlPath)
	if err != nil {
		t.Fatal(err)
	}
	return out.String(), nil, &rep, html
}

// A deep scan of the seeded tenant: one billed query, for the one logs
// bucket with records, answered as the tenant did on Dec 24, 2026.
func TestScanDynatraceDeep(t *testing.T) {
	f := newFakeDynatrace(t)
	f.deep = "query/deep_log_sources_result.json"
	out, err, rep, html := deepScanOf(t, f, 1)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var billed []string
	for _, q := range f.queries {
		if billedTable(q) {
			billed = append(billed, q)
		}
	}
	// The bucket holds 1.9 MB: read whole, capped at the budget.
	if len(billed) != 1 || billed[0] != dynatrace.DeepLogSourcesQuery("default_logs", 30, 1, 1) {
		t.Fatalf("billed queries = %q", billed)
	}
	for _, want := range []string{
		"deep         1 billed query over logs scanned 1744233 bytes of a 1 GiB budget: 3 log sources in 1 bucket, 0 buckets not read",
		"1744233 bytes scanned by tvt's queries",
		"1 billed query over logs (--deep) scanned 1744233 of those bytes under a 1 GiB budget",
		"none reads spans or events",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	d := rep.BackendUsage.Deep
	if d == nil || d.Days != 30 || d.Queries != 1 || d.ScannedBytes != 1744233 || d.BudgetBytes != 1<<30 || d.QueryLimitBytes != 1<<30 || len(d.Gaps) != 0 || len(d.LogSources) != 3 {
		t.Fatalf("deep scan = %+v", d)
	}
	if d.Cost <= 0 || rep.Footprint.ScannedBytes != 1744233 || rep.Footprint.Writes != 0 || rep.Footprint.Cost < d.Cost {
		t.Errorf("deep cost %g, footprint %+v", d.Cost, rep.Footprint)
	}
	var bucket graph.StorageBucket
	for _, b := range rep.BackendUsage.Buckets {
		if b.Name == "default_logs" {
			bucket = b
		}
	}
	var share, cost float64
	for i, s := range d.LogSources {
		share += s.Share
		cost += s.Cost
		if s.Bucket != "default_logs" || s.SamplingRatio != 1 || (i > 0 && d.LogSources[i-1].ContentBytes < s.ContentBytes) {
			t.Errorf("source %d = %+v", i, s)
		}
	}
	if top := d.LogSources[0]; top.Source != "tvt-seed-debug" || top.Records != 5100 || top.ContentBytes != 118728 || math.Abs(top.Share-118728.0/128636) > 1e-12 {
		t.Errorf("largest source = %+v", top)
	}
	if math.Abs(share-1) > 1e-9 || bucket.IngestCost <= 0 || math.Abs(cost-bucket.IngestCost) > 1e-12 {
		t.Errorf("shares add up to %g and costs to %g, the bucket's billed ingest is %g", share, cost, bucket.IngestCost)
	}
	// The bucket was read by tvt alone in this scan: that is not a reader.
	if bucket.Reads != 2 {
		t.Errorf("the bucket has %d reads: the deep query must add none to the query log's 2", bucket.Reads)
	}
	for _, want := range []string{"Log sources, from billed queries", "tvt-seed-debug", "tvt-seed-audit", "every record", "1 billed queries over the logs of the last 30 days"} {
		if !bytes.Contains(html, []byte(want)) {
			t.Errorf("HTML lacks %q", want)
		}
	}

	// The same tenant answers give the same report.
	f2 := newFakeDynatrace(t)
	f2.deep = "query/deep_log_sources_result.json"
	_, err, rep2, _ := deepScanOf(t, f2, 1)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(rep.BackendUsage)
	b, _ := json.Marshal(rep2.BackendUsage)
	if !bytes.Equal(a, b) {
		t.Errorf("two deep scans of the same answers differ:\n%s\n%s", a, b)
	}
}

// A read that stops at its scan limit is a gap with the bytes it cost,
// never a short list of sources.
func TestScanDynatraceDeepAtTheBudget(t *testing.T) {
	f := newFakeDynatrace(t)
	f.deepRaw = `{"state":"SUCCEEDED","result":{"records":[{"log.source":"a","records":"5","content_bytes":50.0}],"metadata":{"grail":{"scannedBytes":1073741824,"sampled":false,"notifications":[{"severity":"WARNING","notificationType":"SCAN_LIMIT_GBYTES","message":"Your result has been limited"}]}}}}`
	out, err, rep, html := deepScanOf(t, f, 1)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	d := rep.BackendUsage.Deep
	if d == nil || len(d.LogSources) != 0 || d.ScannedBytes != 1<<30 || len(d.Gaps) != 1 || !strings.Contains(d.Gaps[0], "default_logs: read stopped") || !strings.Contains(d.Gaps[0], "SCAN_LIMIT_GBYTES") {
		t.Fatalf("deep scan = %+v", d)
	}
	if !strings.Contains(out, "gap          deep scan, default_logs: read stopped") || !bytes.Contains(html, []byte("Not measured.")) {
		t.Errorf("the gap is not shown:\n%s", out)
	}
	if rep.Footprint.ScannedBytes != 1<<30 {
		t.Errorf("footprint = %+v: the bytes of the stopped read are billed and must be counted", rep.Footprint)
	}
}

// A deep scan the token may not run, or that Grail answers badly, fails
// whole: nothing is written.
func TestScanDynatraceDeepFails(t *testing.T) {
	f := newFakeDynatrace(t)
	f.deepStatus = 403
	if _, err, _, _ := deepScanOf(t, f, 1); err == nil || !strings.Contains(err.Error(), "storage:logs:read") {
		t.Errorf("err = %v, want the missing scope", err)
	}
	f = newFakeDynatrace(t)
	f.deepRaw = `{"state":"FAILED"}`
	if _, err, _, _ := deepScanOf(t, f, 1); err == nil {
		t.Error("a failed query did not fail the scan")
	}
}

func TestScanDynatraceDeepFlags(t *testing.T) {
	for name, o := range map[string]scanOptions{
		"a budget without --deep":  {Source: "dynatrace", DB: "tvt.db", Window: 30, ScanBudgetGiB: 1},
		"--deep on a Grafana scan": {Source: "grafana", DB: "tvt.db", Window: 30, Grafana: "https://g.example", Prom: "https://p.example", Deep: true},
	} {
		if err := o.validate(); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	// --deep with no budget, or a budget out of range, is refused before
	// any request.
	for _, budget := range []int{0, -1, maxScanBudgetGiB + 1} {
		setNowAt(t, dynatraceScanTime)
		f := newFakeDynatrace(t)
		err := runScan(context.Background(), scanOptions{Source: "dynatrace", DB: filepath.Join(t.TempDir(), "tvt.db"), Window: 30, Deep: true, ScanBudgetGiB: budget}, dynatraceEnv, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "scan-budget-gib") {
			t.Errorf("budget %d: err = %v", budget, err)
		}
		if len(f.hits) != 0 {
			t.Errorf("budget %d: %d requests were sent", budget, len(f.hits))
		}
	}
}

// deepScan holds its budget across buckets: a query is capped at what is
// left, a bucket too large for its share is sampled or not read, and no
// query goes out once less than a GiB is left.
func TestDeepScanBudget(t *testing.T) {
	f := newFakeDynatrace(t)
	c, err := newDynatraceClient(dynatrace.Options{Environment: "abc12345", PlatformToken: "a-platform-token"})
	if err != nil {
		t.Fatal(err)
	}
	half := `{"state":"SUCCEEDED","result":{"records":[{"log.source":"a","records":"2","content_bytes":30.0},{"log.source":null,"records":"1","content_bytes":10.0}],"metadata":{"grail":{"scannedBytes":536870912,"sampled":true,"notifications":[]}}}}`
	usage := func() *graph.BackendUsage {
		return &graph.BackendUsage{Buckets: []graph.StorageBucket{
			{Name: "c_small", Table: "logs", Records: 5, StoredBytes: 1 << 20, RetentionDays: 30},
			{Name: "a_big", Table: "logs", Records: 9, StoredBytes: 400 << 30, RetentionDays: 60, IngestGiB: 300, IngestCost: 60},
			{Name: "b_huge", Table: "logs", Records: 9, StoredBytes: 30000 << 30, RetentionDays: 30},
			{Name: "spans_x", Table: "spans", Records: 9, StoredBytes: 1 << 30},
			{Name: "d_empty", Table: "logs"},
		}}
	}

	// 2 GiB for two log buckets with records, read in name order.
	// a_big: 300 GiB in the window against a 1 GiB share, so 1 in 1000.
	// b_huge: 30,000 GiB against the 1.5 GiB left: no ratio fits.
	// The spans bucket gets what the logs left: 1 GiB against the 1.5 GiB
	// left, read whole, capped at 1 GiB.
	f.deepRaw = half
	f.spansRaw = `{"state":"SUCCEEDED","result":{"records":[{"dt.service.name":"checkout","service.name":null,"dt.smartscape.service":"SERVICE-0000000000000007","spans":"3","sized":"3","ingest_bytes":300.0}],"metadata":{"grail":{"scannedBytes":1048576,"sampled":false,"notifications":[]}}}}`
	u := usage()
	u.Buckets = u.Buckets[1:]
	var out bytes.Buffer
	n, err := deepScan(context.Background(), c, u, nil, 30, 2, nil, &out)
	if err != nil {
		t.Fatal(err)
	}
	var sent, overSpans []string
	for _, q := range f.queries {
		switch {
		case strings.HasPrefix(q, "fetch spans"):
			overSpans = append(overSpans, q)
		case billedTable(q):
			sent = append(sent, q)
		}
	}
	if len(sent) != 1 || sent[0] != dynatrace.DeepLogSourcesQuery("a_big", 30, 1000, 1) {
		t.Fatalf("billed queries = %q", sent)
	}
	d := u.Deep
	if n-d.SpanScannedBytes != 536870912 || d.ScannedBytes != n || d.Queries-d.SpanQueries != 1 || len(d.Gaps) != 1 || !strings.Contains(d.Gaps[0], "b_huge: not read, its share of the scan budget") {
		t.Fatalf("scanned %d, deep = %+v", n, d)
	}
	// The spans bucket is read after the logs, from what they left.
	if len(overSpans) != 1 || overSpans[0] != dynatrace.DeepSpanServicesQuery("spans_x", 30, 1, 1) || f.queries[len(f.queries)-1] != overSpans[0] ||
		d.SpanQueries != 1 || d.SpanScannedBytes != 1048576 {
		t.Fatalf("queries over spans = %q, deep = %+v", overSpans, d)
	}
	if len(d.SpanServices) != 1 || d.SpanServices[0] != (graph.SpanServiceVolume{Bucket: "spans_x", Service: "checkout", ServiceID: "SERVICE-0000000000000007", Spans: 3, IngestBytes: 300, SamplingRatio: 1, Share: 1}) {
		t.Errorf("span services = %+v", d.SpanServices)
	}
	if want := "deep         2 billed queries over logs and spans scanned 537919488 bytes of a 2 GiB budget: 2 log sources and 1 service with spans in 2 buckets, 1 bucket not read"; !strings.Contains(out.String(), want) {
		t.Errorf("output lacks %q:\n%s", want, out.String())
	}
	// The sample's counts times the ratio, and the share of its content.
	if len(d.LogSources) != 2 || d.LogSources[0] != (graph.LogSourceVolume{Bucket: "a_big", Source: "a", Records: 2000, ContentBytes: 30000, SamplingRatio: 1000, Share: 0.75, IngestGiB: 225, Cost: 45}) ||
		d.LogSources[1].Source != "" || d.LogSources[1].Share != 0.25 {
		t.Errorf("sources = %+v", d.LogSources)
	}

	// 1 GiB: after the first read took half, no query can be capped at
	// what is left, so the next bucket is not read.
	f.queries = nil
	u = usage()
	u.Buckets = []graph.StorageBucket{u.Buckets[1], {Name: "z_next", Table: "logs", Records: 1, StoredBytes: 20 << 30, RetentionDays: 30}}
	if _, err := deepScan(context.Background(), c, u, nil, 30, 1, nil, io.Discard); err != nil {
		t.Fatal(err)
	}
	if len(f.queries) != 1 || len(u.Deep.Gaps) != 1 || !strings.Contains(u.Deep.Gaps[0], "z_next: not read, less than 1 GiB of the scan budget was left") {
		t.Errorf("queries %q, gaps %q", f.queries, u.Deep.Gaps)
	}
	if u.Deep.ScannedBytes > u.Deep.BudgetBytes {
		t.Errorf("scanned %d bytes of a budget of %d", u.Deep.ScannedBytes, u.Deep.BudgetBytes)
	}

	// A sampled answer to a query that asked for every record fails.
	u = usage()
	u.Buckets = u.Buckets[:1]
	if _, err := deepScan(context.Background(), c, u, nil, 30, 1, nil, io.Discard); err == nil || !strings.Contains(err.Error(), "sampled") {
		t.Errorf("err = %v", err)
	}
}

// spanTenant is the fake tenant as the trial answered on Dec 28, 2026,
// with one OneAgent host: a spans bucket that holds records, that day's
// billing usage, and the recorded answers to the two deep reads.
func spanTenant(t *testing.T) *fakeDynatrace {
	f := newFakeDynatrace(t)
	f.oneagent = true
	f.billing = "query/oneagent_billing_usage_summary_result.json"
	f.buckets = "platform/deep_span_bucket_definitions.json"
	f.deep = "query/deep_log_sources_result.json"
	f.spans = "query/deep_span_services_result.json"
	return f
}

// A deep scan of the tenant once it held spans: one billed query for the
// logs bucket, then one for the spans bucket, under one budget.
func TestScanDynatraceDeepSpans(t *testing.T) {
	f := spanTenant(t)
	out, err, rep, html := deepScanOf(t, f, 2)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var billed []string
	for _, q := range f.queries {
		if billedTable(q) {
			billed = append(billed, q)
		}
	}
	// 2 GiB: the one logs bucket is capped at all of it, as on a tenant
	// with no spans, and the spans bucket at the whole GiB that is left.
	if len(billed) != 2 || billed[0] != dynatrace.DeepLogSourcesQuery("default_logs", 30, 1, 2) || billed[1] != dynatrace.DeepSpanServicesQuery("default_spans", 30, 1, 1) {
		t.Fatalf("billed queries = %q", billed)
	}
	const logs, spans = 1744233, 25907526
	for _, want := range []string{
		"deep         2 billed queries over logs and spans scanned 27651759 bytes of a 2 GiB budget: 3 log sources and 1 service with spans in 2 buckets, 0 buckets not read",
		"27651759 bytes scanned by tvt's queries",
		"the bytes scanned over spans at its trace query price; 2 billed queries over logs and spans (--deep) scanned 27651759 of those bytes, 25907526 of them over spans, under a 2 GiB budget, each capped at what was left of it; every other query capped at 1 GiB, and none reads events",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "gap          deep scan") {
		t.Errorf("a gap was printed:\n%s", out)
	}
	d := rep.BackendUsage.Deep
	if d == nil || d.Queries != 2 || d.SpanQueries != 1 || d.ScannedBytes != logs+spans || d.SpanScannedBytes != spans || d.BudgetBytes != 2<<30 ||
		d.QueryLimitBytes != 2<<30 || len(d.Gaps) != 0 || len(d.LogSources) != 3 || len(d.SpanServices) != 1 {
		t.Fatalf("deep scan = %+v", d)
	}
	// The whole bucket is one service, named by dt.service.name. The
	// tenant's trace ingest events bill no bytes: volume, and no cost.
	want := graph.SpanServiceVolume{Bucket: "default_spans", Service: "[::]:3000", ServiceID: "SERVICE-0000000000000001", Spans: 21419, IngestBytes: 22050905, SamplingRatio: 1, Share: 1}
	if d.SpanServices[0] != want {
		t.Errorf("span service = %+v, want %+v", d.SpanServices[0], want)
	}
	// Log bytes at the log query price, span bytes at the trace query
	// price of the list price card.
	if wantCost := float64(logs)/dynatrace.GiB*0.0035 + float64(spans)/dynatrace.GiB*0.0035; math.Abs(d.Cost-wantCost) > 1e-12 || math.Abs(rep.Footprint.Cost-wantCost) > 1e-12 {
		t.Errorf("deep cost %g, footprint cost %g, want %g", d.Cost, rep.Footprint.Cost, wantCost)
	}
	if rep.Footprint.ScannedBytes != logs+spans || rep.Footprint.Writes != 0 {
		t.Errorf("footprint = %+v", rep.Footprint)
	}
	var notes string
	for _, n := range rep.BackendUsage.Notes {
		notes += n + "\n"
	}
	for _, want := range []string{
		"Span volume per service comes from billed queries over the spans of the last 30 days",
		"default_spans: its services carry no cost. The bucket's 52 trace ingest billing events of the last 30 days bill no bytes, so there is no billed trace ingest to share out.",
	} {
		if !strings.Contains(notes, want) {
			t.Errorf("notes lack %q:\n%s", want, notes)
		}
	}
	// tvt's own span query is not a reader of the bucket.
	for _, b := range rep.BackendUsage.Buckets {
		if b.Name == "default_spans" && b.Reads != 0 {
			t.Errorf("default_spans has %d reads: the deep query must add none", b.Reads)
		}
	}
	for _, want := range []string{"Span volume by service, from billed queries", "[::]:3000", "SERVICE-0000000000000001", "every span", "not priced",
		"2 billed queries over the logs and the spans of the last 30 days", "bill no bytes"} {
		if !bytes.Contains(html, []byte(want)) {
			t.Errorf("HTML lacks %q", want)
		}
	}

	// The same tenant answers give the same report.
	_, err, rep2, _ := deepScanOf(t, spanTenant(t), 2)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(rep.BackendUsage)
	b, _ := json.Marshal(rep2.BackendUsage)
	if !bytes.Equal(a, b) {
		t.Errorf("two deep scans of the same answers differ:\n%s\n%s", a, b)
	}
}

// One GiB for a logs bucket and a spans bucket: logs are read first, and
// what is left cannot cap a second query, so the spans bucket is a named
// gap and no query over spans is sent.
func TestScanDynatraceDeepSpansBudgetOfOne(t *testing.T) {
	f := spanTenant(t)
	f.spans = "" // a query over the spans would fail the test
	out, err, rep, _ := deepScanOf(t, f, 1)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	d := rep.BackendUsage.Deep
	if d == nil || d.Queries != 1 || d.SpanQueries != 0 || d.SpanScannedBytes != 0 || len(d.SpanServices) != 0 || len(d.LogSources) != 3 ||
		len(d.Gaps) != 1 || d.Gaps[0] != "default_spans: not read, less than 1 GiB of the scan budget was left and a query cannot be capped lower" {
		t.Fatalf("deep scan = %+v", d)
	}
	for _, want := range []string{
		"deep         1 billed query over logs scanned 1744233 bytes of a 1 GiB budget: 3 log sources in 1 bucket, 1 bucket not read",
		"gap          deep scan, default_spans: not read",
		"none reads spans or events",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

// A span read that stops at its scan limit is a gap with the bytes it
// cost, and one the token may not run fails the scan whole.
func TestScanDynatraceDeepSpansGapAndFailure(t *testing.T) {
	f := spanTenant(t)
	f.spans = ""
	f.spansRaw = `{"state":"SUCCEEDED","result":{"records":[{"dt.service.name":"a","spans":"5","sized":"5","ingest_bytes":50.0}],"metadata":{"grail":{"scannedBytes":1073741824,"sampled":false,"notifications":[{"severity":"WARNING","notificationType":"SCAN_LIMIT_GBYTES","message":"Your result has been limited"}]}}}}`
	out, err, rep, html := deepScanOf(t, f, 2)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	d := rep.BackendUsage.Deep
	if d == nil || len(d.SpanServices) != 0 || d.SpanQueries != 1 || d.SpanScannedBytes != 1<<30 || d.ScannedBytes != 1744233+1<<30 ||
		len(d.Gaps) != 1 || !strings.Contains(d.Gaps[0], "default_spans: read stopped") || !strings.Contains(d.Gaps[0], "SCAN_LIMIT_GBYTES") {
		t.Fatalf("deep scan = %+v", d)
	}
	if !strings.Contains(out, "gap          deep scan, default_spans: read stopped") || !bytes.Contains(html, []byte("Not measured.")) {
		t.Errorf("the gap is not shown:\n%s", out)
	}
	if rep.Footprint.ScannedBytes != 1744233+1<<30 {
		t.Errorf("footprint = %+v: the bytes of the stopped read are billed and must be counted", rep.Footprint)
	}

	f = spanTenant(t)
	f.spansStatus = 403
	if _, err, _, _ := deepScanOf(t, f, 2); err == nil || !strings.Contains(err.Error(), "storage:spans:read") {
		t.Errorf("err = %v, want the missing scope", err)
	}
	f = spanTenant(t)
	f.spans = ""
	f.spansRaw = `{"state":"FAILED"}`
	if _, err, _, _ := deepScanOf(t, f, 2); err == nil {
		t.Error("a failed span query did not fail the scan")
	}
}

// A default scan of a tenant that holds spans sends no billed query.
func TestScanDynatraceDefaultReadsNoSpans(t *testing.T) {
	setNowAt(t, dynatraceScanTime)
	f := spanTenant(t)
	f.deep, f.spans = "", ""
	var out bytes.Buffer
	if err := runScan(context.Background(), scanOptions{Source: "dynatrace", DB: filepath.Join(t.TempDir(), "tvt.db"), Window: 30}, dynatraceEnv, &out); err != nil {
		t.Fatal(err)
	}
	for _, q := range f.queries {
		if billedTable(q) {
			t.Errorf("a default scan sent a billed query: %s", q)
		}
	}
	if !strings.Contains(out.String(), "none reads logs, spans or events") {
		t.Errorf("output of a default scan:\n%s", out.String())
	}
}

// A spans bucket too large for its share is read one span in N, and the
// counts are the sample's times N.
func TestDeepScanSpansSampled(t *testing.T) {
	f := newFakeDynatrace(t)
	c, err := newDynatraceClient(dynatrace.Options{Environment: "abc12345", PlatformToken: "a-platform-token"})
	if err != nil {
		t.Fatal(err)
	}
	f.spansRaw = `{"state":"SUCCEEDED","result":{"records":[` +
		`{"dt.service.name":"cart","service.name":null,"dt.smartscape.service":"SERVICE-0000000000000002","spans":"30","sized":"30","ingest_bytes":3000.0},` +
		`{"dt.service.name":null,"service.name":null,"dt.smartscape.service":null,"spans":"10","sized":"10","ingest_bytes":1000.0}` +
		`],"metadata":{"grail":{"scannedBytes":268435456,"sampled":true,"notifications":[]}}}}`
	u := &graph.BackendUsage{Buckets: []graph.StorageBucket{{Name: "big_spans", Table: "spans", Records: 9, StoredBytes: 50 << 30, RetentionDays: 10}}}
	n, err := deepScan(context.Background(), c, u, nil, 30, 1, nil, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	// 50 GiB against 1 GiB: one span in 100.
	if len(f.queries) != 1 || f.queries[0] != dynatrace.DeepSpanServicesQuery("big_spans", 30, 100, 1) {
		t.Fatalf("queries = %q", f.queries)
	}
	d := u.Deep
	if n != 268435456 || d.Queries != 1 || d.SpanQueries != 1 || len(d.Gaps) != 0 || len(d.SpanServices) != 2 {
		t.Fatalf("scanned %d, deep = %+v", n, d)
	}
	if d.SpanServices[0] != (graph.SpanServiceVolume{Bucket: "big_spans", Service: "cart", ServiceID: "SERVICE-0000000000000002", Spans: 3000, IngestBytes: 300000, SamplingRatio: 100, Share: 0.75}) {
		t.Errorf("largest service = %+v", d.SpanServices[0])
	}
	// The spans that name no service are a row of their own.
	if s := d.SpanServices[1]; s.Service != "" || s.ServiceID != "" || s.Spans != 1000 || s.Share != 0.25 {
		t.Errorf("spans with no service = %+v", s)
	}
	if got := deepLine(d); !strings.Contains(got, "1 billed query over spans scanned") {
		t.Errorf("line = %q", got)
	}
}

// What a service's spans cost: its share of the bucket's billed trace
// ingest, and nothing when no trace ingest was billed.
func TestSpanServiceRows(t *testing.T) {
	loaded, err := cost.Load("dynatrace-dps")
	if err != nil {
		t.Fatal(err)
	}
	card := &loaded
	b := graph.StorageBucket{Name: "default_spans", Table: "spans"}
	services := []dynatrace.SpanService{
		{Service: "cart", ServiceID: "SERVICE-0000000000000002", Spans: 30, Sized: 30, IngestBytes: 3000},
		{Spans: 10, Sized: 10, IngestBytes: 1000},
	}
	trace := func(bucket string, events, bytes int64) []dynatrace.BilledUsage {
		return []dynatrace.BilledUsage{
			{Capability: dynatrace.TraceIngest, Bucket: bucket, Events: events, Bytes: bytes},
			{Capability: "Log Management & Analytics - Ingest & Process", Bucket: "default_spans", Events: 9, Bytes: 9 << 30},
		}
	}

	// No trace billing event names the bucket.
	rows, notes := spanServiceRows(b, services, 1, trace("other_spans", 4, 2<<30), 30, card)
	if len(rows) != 2 || rows[0].Cost != 0 || rows[0].BilledGiB != 0 || rows[0].Share != 0.75 || rows[1].Cost != 0 ||
		len(notes) != 1 || notes[0] != "default_spans: its services carry no cost. No trace ingest billing event names the bucket in the last 30 days." {
		t.Errorf("no event: rows %+v, notes %q", rows, notes)
	}

	// Events that bill no bytes, as on the trial.
	rows, notes = spanServiceRows(b, services, 1, trace("default_spans", 52, 0), 30, card)
	if rows[0].Cost != 0 || rows[1].Cost != 0 || len(notes) != 1 || !strings.Contains(notes[0], "52 trace ingest billing events of the last 30 days bill no bytes") {
		t.Errorf("unbilled events: rows %+v, notes %q", rows, notes)
	}

	// Billed bytes, which no recorded answer holds: shared out by ingest
	// size and priced at the card's trace ingest price.
	rows, notes = spanServiceRows(b, services, 10, trace("default_spans", 8, 4<<30), 30, card)
	if rows[0].Spans != 300 || rows[0].IngestBytes != 30000 || rows[0].BilledGiB != 3 || math.Abs(rows[0].Cost-3*0.20) > 1e-12 ||
		rows[1].BilledGiB != 1 || math.Abs(rows[1].Cost-0.20) > 1e-12 || len(notes) != 1 || !strings.Contains(notes[0], "4.0000 GiB of trace ingest billed") {
		t.Errorf("billed: rows %+v, notes %q", rows, notes)
	}
	// The same without a price for trace ingest: the billed share, no cost.
	rows, notes = spanServiceRows(b, services, 1, trace("default_spans", 8, 4<<30), 30, nil)
	if rows[0].BilledGiB != 3 || rows[0].Cost != 0 || len(notes) != 1 || !strings.Contains(notes[0], "the price card has no TRACE_INGEST price") {
		t.Errorf("no price: rows %+v, notes %q", rows, notes)
	}

	// Not every span carries a size: the share is by span count, and the
	// report says so.
	services[1].Sized = 4
	rows, notes = spanServiceRows(b, services, 1, nil, 30, card)
	if rows[0].Share != 0.75 || rows[1].Share != 0.25 || len(notes) != 2 || notes[0] != "default_spans: 6 of the 40 spans read carry no ingest size, so a service's share is by span count." {
		t.Errorf("unsized: rows %+v, notes %q", rows, notes)
	}
	services[0].Spans, services[1].Spans = 10, 30
	if rows, _ = spanServiceRows(b, services, 1, nil, 30, card); rows[0].Share != 0.25 || rows[1].Share != 0.75 {
		t.Errorf("unsized shares = %+v", rows)
	}

	// A bucket that answered with no service gives no row and no note.
	if rows, notes = spanServiceRows(b, nil, 1, nil, 30, card); rows != nil || notes != nil {
		t.Errorf("empty: rows %+v, notes %q", rows, notes)
	}
}

// Spans never change what a deep scan does with the logs: on a tenant
// with logs and spans buckets, the queries over the logs, with their
// sampling ratios and scan limits, the log sources and the logs gaps are
// those of the same tenant without the spans buckets.
func TestDeepScanLogsUnchangedBySpans(t *testing.T) {
	logsAnswer := `{"state":"SUCCEEDED","result":{"records":[{"log.source":"a","records":"2","content_bytes":30.0}],"metadata":{"grail":{"scannedBytes":SCANNED,"sampled":SAMPLED,"notifications":[]}}}}`
	spansAnswer := `{"state":"SUCCEEDED","result":{"records":[{"dt.service.name":"cart","service.name":null,"dt.smartscape.service":"SERVICE-0000000000000002","spans":"3","sized":"3","ingest_bytes":300.0}],"metadata":{"grail":{"scannedBytes":4096,"sampled":false,"notifications":[]}}}}`
	spans := []graph.StorageBucket{
		{Name: "a_spans", Table: "spans", Records: 7, StoredBytes: 64 << 20, RetentionDays: 10},
		{Name: "z_spans", Table: "spans", Records: 7, StoredBytes: 64 << 20, RetentionDays: 10},
	}
	for name, tc := range map[string]struct {
		logs    []graph.StorageBucket
		sampled bool
		scanned int64
	}{
		// The case that was sampled when spans shared the split: 800 MiB
		// of logs fit a budget of 1 GiB whole.
		"one 800 MiB logs bucket": {logs: []graph.StorageBucket{{Name: "default_logs", Table: "logs", Records: 9, StoredBytes: 800 << 20, RetentionDays: 30}}, scanned: 800 << 20},
		"two small logs buckets": {logs: []graph.StorageBucket{
			{Name: "b_logs", Table: "logs", Records: 9, StoredBytes: 900 << 20, RetentionDays: 30},
			{Name: "a_logs", Table: "logs", Records: 9, StoredBytes: 100 << 20, RetentionDays: 30}}, scanned: 100 << 20},
		"a logs bucket that is sampled": {logs: []graph.StorageBucket{{Name: "big_logs", Table: "logs", Records: 9, StoredBytes: 5 << 30, RetentionDays: 30}}, sampled: true, scanned: 512 << 20},
	} {
		for _, budget := range []int{1, 2} {
			run := func(withSpans bool) (logQueries []string, spanQueries int, d *graph.DeepScan) {
				f := newFakeDynatrace(t)
				c, err := newDynatraceClient(dynatrace.Options{Environment: "abc12345", PlatformToken: "a-platform-token"})
				if err != nil {
					t.Fatal(err)
				}
				f.deepRaw = strings.NewReplacer("SCANNED", strconv.FormatInt(tc.scanned, 10), "SAMPLED", strconv.FormatBool(tc.sampled)).Replace(logsAnswer)
				f.spansRaw = spansAnswer
				u := &graph.BackendUsage{Buckets: append([]graph.StorageBucket(nil), tc.logs...)}
				if withSpans {
					// Spans buckets first in the list: the order they
					// are listed in must not matter either.
					u.Buckets = append(append([]graph.StorageBucket(nil), spans...), u.Buckets...)
				}
				if _, err := deepScan(context.Background(), c, u, nil, 30, budget, nil, io.Discard); err != nil {
					t.Fatalf("%s, budget %d: %v", name, budget, err)
				}
				for _, q := range f.queries {
					if strings.HasPrefix(q, "fetch spans") {
						spanQueries++
						continue
					}
					if spanQueries > 0 {
						t.Errorf("%s, budget %d: a query over the logs was sent after one over the spans", name, budget)
					}
					logQueries = append(logQueries, q)
				}
				return logQueries, spanQueries, u.Deep
			}
			alone, n, a := run(false)
			with, spanQueries, b := run(true)
			if n != 0 || len(alone) == 0 {
				t.Fatalf("%s, budget %d: without spans, %d log and %d span queries", name, budget, len(alone), n)
			}
			if strings.Join(alone, "\n") != strings.Join(with, "\n") {
				t.Errorf("%s, budget %d: queries over the logs differ.\nwithout spans: %q\nwith spans:    %q", name, budget, alone, with)
			}
			aj, _ := json.Marshal(a.LogSources)
			bj, _ := json.Marshal(b.LogSources)
			if !bytes.Equal(aj, bj) {
				t.Errorf("%s, budget %d: log sources differ:\n%s\n%s", name, budget, aj, bj)
			}
			var logGaps []string
			for _, g := range b.Gaps {
				if !strings.Contains(g, "_spans: ") {
					logGaps = append(logGaps, g)
				}
			}
			if strings.Join(a.Gaps, "\n") != strings.Join(logGaps, "\n") || b.Queries-b.SpanQueries != a.Queries || b.ScannedBytes-b.SpanScannedBytes != a.ScannedBytes {
				t.Errorf("%s, budget %d: the logs side differs: %+v against %+v", name, budget, a, b)
			}
			// Each spans bucket is read or is a named gap.
			if spanQueries != b.SpanQueries || b.SpanQueries+len(b.Gaps)-len(logGaps) != len(spans) {
				t.Errorf("%s, budget %d: %d span queries and gaps %q for %d spans buckets", name, budget, b.SpanQueries, b.Gaps, len(spans))
			}
		}
	}

	// The first case in figures: read whole under a 1 GiB limit, and the
	// spans bucket is a gap because 224 MiB cannot cap a query.
	f := newFakeDynatrace(t)
	c, err := newDynatraceClient(dynatrace.Options{Environment: "abc12345", PlatformToken: "a-platform-token"})
	if err != nil {
		t.Fatal(err)
	}
	f.deepRaw = strings.NewReplacer("SCANNED", "838860800", "SAMPLED", "false").Replace(logsAnswer)
	u := &graph.BackendUsage{Buckets: []graph.StorageBucket{spans[0], {Name: "default_logs", Table: "logs", Records: 9, StoredBytes: 800 << 20, RetentionDays: 30}}}
	if _, err := deepScan(context.Background(), c, u, nil, 30, 1, nil, io.Discard); err != nil {
		t.Fatal(err)
	}
	if len(f.queries) != 1 || f.queries[0] != dynatrace.DeepLogSourcesQuery("default_logs", 30, 1, 1) ||
		len(u.Deep.Gaps) != 1 || u.Deep.Gaps[0] != "a_spans: not read, less than 1 GiB of the scan budget was left and a query cannot be capped lower" {
		t.Errorf("queries %q, gaps %q", f.queries, u.Deep.Gaps)
	}
	// At 2 GiB the logs query is capped at 2, as without spans, and the
	// spans bucket is read from the whole GiB that is left.
	f.queries, f.spansRaw = nil, spansAnswer
	u.Deep = nil
	if _, err := deepScan(context.Background(), c, u, nil, 30, 2, nil, io.Discard); err != nil {
		t.Fatal(err)
	}
	if len(f.queries) != 2 || f.queries[0] != dynatrace.DeepLogSourcesQuery("default_logs", 30, 1, 2) || f.queries[1] != dynatrace.DeepSpanServicesQuery("a_spans", 30, 1, 1) || len(u.Deep.Gaps) != 0 {
		t.Errorf("queries %q, gaps %q", f.queries, u.Deep.Gaps)
	}
}

// The footprint line says the span bytes are at the trace query price
// only when the card has one.
func TestFootprintLineTraceQueryPrice(t *testing.T) {
	deep := &graph.DeepScan{Queries: 2, SpanQueries: 1, ScannedBytes: 3 << 30, SpanScannedBytes: 2 << 30, BudgetBytes: 4 << 30}
	card := func(prices map[string]float64) *cost.PriceCard {
		return &cost.PriceCard{Name: "mine", Currency: "USD", Dynatrace: &cost.DynatracePricing{Capabilities: prices}}
	}
	line := func(c *cost.PriceCard) string {
		fp := []graph.Footprint{{API: dynatrace.APIGrailQuery, Requests: 5, ScannedBytes: 3 << 30, LimitBytes: 1 << 30, Cost: queryCost(c, 3<<30, 2<<30)}}
		return footprintLine(fp, c, deep)
	}
	both := line(card(map[string]float64{queryPriceKey: 0.5, traceQueryPriceKey: 0.25}))
	if !strings.Contains(both, "at most 1.000000 USD at mine's query price, the bytes scanned over spans at its trace query price;") {
		t.Errorf("a card with both prices: %s", both)
	}
	// No TRACE_QUERY price: the span bytes add nothing, and the line
	// says they are not priced.
	logOnly := line(card(map[string]float64{queryPriceKey: 0.5}))
	if strings.Contains(logOnly, "trace query price") || !strings.Contains(logOnly, "at most 0.500000 USD at mine's query price, the bytes scanned over spans not priced (the card has no TRACE_QUERY price);") {
		t.Errorf("a card with no trace query price: %s", logOnly)
	}
	// No price at all: no word on price.
	if none := line(nil); strings.Contains(none, "price") {
		t.Errorf("no card: %s", none)
	}
}
