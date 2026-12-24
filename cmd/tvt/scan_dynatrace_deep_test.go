package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opsmastery/tvt/pkg/collect/dynatrace"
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
	f.deepRaw = half
	u := usage()
	u.Buckets = u.Buckets[1:]
	var out bytes.Buffer
	n, err := deepScan(context.Background(), c, u, 30, 2, nil, &out)
	if err != nil {
		t.Fatal(err)
	}
	var sent []string
	for _, q := range f.queries {
		if billedTable(q) {
			sent = append(sent, q)
		}
	}
	if len(sent) != 1 || sent[0] != dynatrace.DeepLogSourcesQuery("a_big", 30, 1000, 1) {
		t.Fatalf("billed queries = %q", sent)
	}
	d := u.Deep
	if n != 536870912 || d.ScannedBytes != n || d.Queries != 1 || len(d.Gaps) != 1 || !strings.Contains(d.Gaps[0], "b_huge: not read, its share of the scan budget") {
		t.Fatalf("scanned %d, deep = %+v", n, d)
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
	if _, err := deepScan(context.Background(), c, u, 30, 1, nil, io.Discard); err != nil {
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
	if _, err := deepScan(context.Background(), c, u, 30, 1, nil, io.Discard); err == nil || !strings.Contains(err.Error(), "sampled") {
		t.Errorf("err = %v", err)
	}
}
