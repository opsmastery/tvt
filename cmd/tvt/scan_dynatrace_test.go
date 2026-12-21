package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/opsmastery/tvt/pkg/collect/dynatrace"
	"github.com/opsmastery/tvt/pkg/config"
	"github.com/opsmastery/tvt/pkg/cost"
	"github.com/opsmastery/tvt/pkg/graph"
	"github.com/opsmastery/tvt/pkg/scan"
	"github.com/opsmastery/tvt/pkg/score"
	"github.com/opsmastery/tvt/pkg/store"
)

// fakeDynatrace serves the scrubbed tenant fixtures (testdata/dynatrace,
// ADR 0015) and records every request.
type fakeDynatrace struct {
	t      *testing.T
	mu     sync.Mutex
	hits   []string
	refuse map[string]string // path -> 403 body
	// queryLog is the fixture answering the query log read, and billing
	// the one answering the billing usage read (none: no billing event).
	queryLog, billing string
}

func (f *fakeDynatrace) file(w http.ResponseWriter, name string) {
	b, err := os.ReadFile(filepath.Join("../../testdata/dynatrace", name))
	if err != nil {
		f.t.Errorf("fixture %s: %v", name, err)
		http.Error(w, "no fixture", 500)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(b)
}

func (f *fakeDynatrace) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.hits = append(f.hits, r.Method+" "+r.URL.Path)
	body := f.refuse[r.URL.Path]
	f.mu.Unlock()
	if body != "" {
		w.WriteHeader(403)
		io.WriteString(w, body)
		return
	}
	const docs = "/platform/document/v1/documents"
	switch p := r.URL.Path; {
	case p == dynatrace.QueryExecutePath:
		if r.Header.Get(dynatrace.ClientContextHeader) != dynatrace.ClientContext {
			f.t.Errorf("a query was sent without tvt's client context")
		}
		var b struct{ Query string }
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &b)
		switch {
		case strings.HasSuffix(b.Query, "| limit 1"): // a preflight probe
			io.WriteString(w, `{"state":"SUCCEEDED","result":{"records":[{"a":"1"}],"metadata":{"grail":{"scannedBytes":0,"notifications":[]}}}}`)
		case strings.HasPrefix(b.Query, "fetch dt.system.events, from: now()-30d, scanLimitGBytes: 1 | filter event.kind == \"BILLING_USAGE_EVENT\" | dedup event.id | summarize "):
			if f.billing == "" {
				io.WriteString(w, `{"state":"SUCCEEDED","result":{"records":[],"metadata":{"grail":{"scannedBytes":0,"notifications":[]}}}}`)
				return
			}
			f.file(w, f.billing)
		case strings.HasPrefix(b.Query, "fetch dt.system.events"):
			f.file(w, f.queryLog)
		case strings.HasPrefix(b.Query, "timeseries {p0 = sum(`tvt.seed.checkout.cart_value`, rollup: count), ") &&
			strings.Contains(b.Query, "union: true, from: now()-9d, interval: 24h"):
			f.file(w, "query/metric_data_points_result.json")
		case strings.HasPrefix(b.Query, "timeseries {p0 = sum(`dt.") &&
			strings.Contains(b.Query, "union: true, from: now()-9d, interval: 24h"):
			// The built-in keys, ten to a query: Grail refuses more.
			if strings.Contains(b.Query, "p10 = ") {
				w.WriteHeader(400)
				io.WriteString(w, `{"error":{"code":400,"message":"TOO_MANY_METRIC_KEYS_IN_TIMESERIES","details":{"errorMessage":"You can only use up to 10 different metric keys."}}}`)
				return
			}
			n, ok := builtInBatches[strings.SplitN(strings.TrimPrefix(b.Query, "timeseries {p0 = sum(`"), "`", 2)[0]]
			if !ok {
				f.t.Errorf("unexpected built-in batch: %s", b.Query)
				http.Error(w, "no fixture", 400)
				return
			}
			f.file(w, "query/metric_data_points_builtin_"+strconv.Itoa(n)+"_result.json")
		case strings.HasPrefix(b.Query, "metrics "):
			// Grail refuses a metrics timeframe over 10 days. The body is
			// the live tenant's answer to a 30-day one.
			if !strings.HasPrefix(b.Query, "metrics from: now()-9d ") {
				w.WriteHeader(400)
				io.WriteString(w, `{"error":{"code":400,"message":"INVALID_METRICS_TIMEFRAME","details":{"errorMessage":"isn't a valid timeframe: only last 10 days data is allowed."}}}`)
				return
			}
			f.file(w, "query/metric_series_result.json")
		default:
			f.t.Errorf("unexpected query: %s", b.Query)
			http.Error(w, "no fixture", 400)
		}
	case p == "/platform/classic/environment-api/v2/settings/objects":
		f.file(w, "platform/settings_builtin_davis_anomaly-detectors.json")
	case p == "/platform/slo/v1/slos":
		f.file(w, "platform/slos.json")
	case p == docs:
		f.file(w, "platform/documents.json")
	case p == docs+"/00000000-0000-4000-8000-000000000002/content":
		f.file(w, "platform/document_1_content.json")
	case p == docs+"/00000000-0000-4000-8000-000000000003/content":
		f.file(w, "platform/document_2_content.json")
	default:
		f.t.Errorf("unexpected request: %s %s", r.Method, p)
		http.Error(w, "not found", 404)
	}
}

func newFakeDynatrace(t *testing.T) *fakeDynatrace {
	t.Helper()
	f := &fakeDynatrace{t: t, refuse: map[string]string{}, queryLog: "query/query_log_summary_result.json",
		billing: "query/billing_usage_summary_result.json"}
	srv := httptest.NewTLSServer(f)
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	old := newDynatraceClient
	newDynatraceClient = func(o dynatrace.Options) (*dynatrace.Client, error) {
		if o.Environment != "abc12345" || o.PlatformToken == "" {
			t.Errorf("client options = %q and a token of %d bytes, want the environment's values", o.Environment, len(o.PlatformToken))
		}
		return &dynatrace.Client{PlatformURL: srv.URL, PlatformToken: o.PlatformToken, ExtraHosts: []string{u.Host}, Transport: srv.Client().Transport}, nil
	}
	t.Cleanup(func() { newDynatraceClient = old })
	return f
}

func dynatraceEnv(k string) string {
	return map[string]string{"DT_ENVIRONMENT": "abc12345", "DT_PLATFORM_TOKEN": "a-platform-token"}[k]
}

// The fixtures were captured on Dec 19, 2026, a few hours after the seed.
var dynatraceScanTime = time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)

// A Dynatrace scan of the seeded tenant gives the seed's ground truth
// (tvt-lab dynatrace/ground-truth.yaml), and holds every candidate: the
// query log is hours old, far short of the window.
func TestScanDynatrace(t *testing.T) {
	setNowAt(t, dynatraceScanTime)
	f := newFakeDynatrace(t)
	db := filepath.Join(t.TempDir(), "tvt.db")
	o := scanOptions{Source: "dynatrace", DB: db, Window: 30}
	if err := o.validate(); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := runScan(context.Background(), o, dynatraceEnv, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	for _, want := range []string{
		"preflight    the token can read all 5 sources",
		"metrics      52 metric keys, 371 series written in the last 9 days",
		"readers      1 anomaly detector, 1 SLO, 2 dashboards and notebooks (4 ready-made ones are not readers)",
		"0 dashboards opened; 11 of tvt's own runs dropped",
		"grail        0 bytes scanned",
		"cost         not priced",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "a-platform-token") {
		t.Error("the token is in the output")
	}
	// Read-only: GET, and POST only to the query endpoint.
	for _, h := range f.hits {
		if !strings.HasPrefix(h, "GET ") && h != "POST "+dynatrace.QueryExecutePath {
			t.Errorf("the scan sent %s", h)
		}
	}

	g := readGraph(t, db)
	if len(g.signals) != 52 {
		t.Errorf("%d signals, want the 52 metric keys", len(g.signals))
	}
	class := func(metric string) string {
		s, ok := g.signals["dt:metric:"+metric]
		if !ok {
			t.Fatalf("no signal for %s", metric)
		}
		if s.Kind != graph.KindMetric || s.Source != scan.MetricsSourceDynatrace {
			t.Errorf("%s: kind %q source %q", metric, s.Kind, s.Source)
		}
		return s.Class
	}
	for metric, want := range map[string]score.Class{
		// The anomaly detector and the SLO read these.
		"tvt.seed.checkout.errors":   score.ClassHardKeep,
		"tvt.seed.checkout.requests": score.ClassHardKeep,
		// Charted and queried, but no app query shows the dashboard or
		// the notebook opened: weak evidence, never protection.
		"tvt.seed.checkout.cart_value":     score.ClassCandidate,
		"tvt.seed.queried_only.cache_hits": score.ClassCandidate,
		// Only an unopened notebook reads it.
		"tvt.seed.notebook_only.latency_ms": score.ClassCandidate,
		// Nothing reads it and its name says queue depth, so tvt asks
		// the owner instead of proposing a drop.
		"tvt.seed.classic_only.queue_depth": score.ClassDormant,
		"tvt.seed.unused.legacy_gauge":      score.ClassCandidate,
		"tvt.seed.unused.debug_counter":     score.ClassCandidate,
	} {
		if got := class(metric); got != string(want) {
			t.Errorf("%s is %q, want %q", metric, got, want)
		}
	}

	readers := map[string][]string{}
	for _, r := range g.refs {
		c := g.consumers[r.ConsumerID]
		readers[r.SignalID] = append(readers[r.SignalID], string(c.Kind)+" "+r.ConsumerID)
		if r.ConsumerID == "qlog:dt:api" && (r.Evidence != graph.EvidenceObserved || r.LastSeen.IsZero()) {
			t.Errorf("logged read of %s: evidence %q, last seen %v", r.SignalID, r.Evidence, r.LastSeen)
		}
	}
	has := func(metric, reader string) bool {
		for _, r := range readers["dt:metric:"+metric] {
			if strings.HasPrefix(r, reader) {
				return true
			}
		}
		return false
	}
	if !has("tvt.seed.checkout.errors", "alert_rule dt:anomaly_detector:") || !has("tvt.seed.checkout.errors", "slo dt:slo:") {
		t.Errorf("checkout.errors readers = %v, want the detector and the SLO", readers["dt:metric:tvt.seed.checkout.errors"])
	}
	// The detector's own evaluations are in the query log. They add a
	// dependency, never an observed read by a person.
	if !has("tvt.seed.checkout.errors", "external dt:system") || has("tvt.seed.checkout.errors", "adhoc_query") {
		t.Errorf("checkout.errors readers = %v", readers["dt:metric:tvt.seed.checkout.errors"])
	}
	if !has("tvt.seed.queried_only.cache_hits", "adhoc_query qlog:dt:api") || len(readers["dt:metric:tvt.seed.queried_only.cache_hits"]) != 1 {
		t.Errorf("cache_hits readers = %v, want only the logged API query", readers["dt:metric:tvt.seed.queried_only.cache_hits"])
	}
	if !has("tvt.seed.notebook_only.latency_ms", "dashboard_panel dt:notebook:") {
		t.Errorf("latency_ms readers = %v, want the notebook", readers["dt:metric:tvt.seed.notebook_only.latency_ms"])
	}
	for _, m := range []string{"tvt.seed.unused.legacy_gauge", "tvt.seed.unused.debug_counter", "tvt.seed.classic_only.queue_depth"} {
		if len(readers["dt:metric:"+m]) != 0 {
			t.Errorf("%s has readers %v", m, readers["dt:metric:"+m])
		}
	}
	// tvt's own inventory query reads every metric. It must show as a
	// reader of none: only the seed's metrics and whatever the tenant's
	// own queries name have a reader.
	if n := len(readers); n > 12 {
		t.Errorf("%d of 52 metrics have a reader: tvt's own queries are being counted", n)
	}

	ctx := context.Background()
	st, err := store.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	info, err := st.LatestScan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sources, err := st.Sources(ctx, info.ID)
	if err != nil {
		t.Fatal(err)
	}
	cov := map[string]graph.SourceCoverage{}
	for _, s := range sources {
		cov[s.Source] = s
	}
	if ql := cov[scan.SourceDynatraceQueryLog]; !ql.Configured || ql.Coverage <= 0 || ql.Coverage > 0.01 {
		t.Errorf("query log coverage = %+v, want a few hours of 30 days", ql)
	}
	// The one query logged with no text was tvt's own capture: no gap.
	if gap := cov[scan.SourceDynatraceQueryLog].Gap; gap != "" {
		t.Errorf("query log gap = %q", gap)
	}
	if rd := cov[scan.SourceDynatraceReaders]; !rd.Configured || rd.Coverage != 1 || rd.Gap != "" {
		t.Errorf("readers source = %+v", rd)
	}
	scores, err := st.Scores(ctx, info.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(scores) == 0 {
		t.Fatal("no candidate was scored")
	}
	for _, s := range scores {
		if s.Held != string(score.HeldCoverage) || s.MonthlyCost != 0 {
			t.Errorf("%s: held %q, cost %v: every candidate must be held for coverage and unpriced", s.SignalID, s.Held, s.MonthlyCost)
		}
	}
}

// A token that cannot list one kind of reader stops the scan, with
// Dynatrace's own message: a metric that reader protects would otherwise
// look unread.
func TestScanDynatraceRefusesAPartialToken(t *testing.T) {
	setNowAt(t, dynatraceScanTime)
	f := newFakeDynatrace(t)
	f.refuse["/platform/slo/v1/slos"] = `{"error":{"code":403,"message":"Missing scope slo:slos:read"}}`
	db := filepath.Join(t.TempDir(), "tvt.db")
	var out bytes.Buffer
	err := runScan(context.Background(), scanOptions{Source: "dynatrace", DB: db, Window: 30}, dynatraceEnv, &out)
	if err == nil || !strings.Contains(err.Error(), "slo:slos:read") || !strings.Contains(err.Error(), "nothing was written") {
		t.Fatalf("err = %v, want the missing scope", err)
	}
	if _, serr := os.Stat(db); serr == nil {
		t.Error("a database was written")
	}
}

func TestScanDynatraceFlags(t *testing.T) {
	for name, o := range map[string]scanOptions{
		"a Grafana URL":     {Source: "dynatrace", DB: "tvt.db", Window: 30, Grafana: "https://g.example"},
		"a query log file":  {Source: "dynatrace", DB: "tvt.db", Window: 30, PromQueryLogs: stringList{"q.log"}},
		"an unknown source": {Source: "datadog", DB: "tvt.db", Window: 30},
		"no window":         {Source: "dynatrace", DB: "tvt.db"},
	} {
		if err := o.validate(); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	err := runScan(context.Background(), scanOptions{Source: "dynatrace", DB: filepath.Join(t.TempDir(), "tvt.db"), Window: 30},
		func(string) string { return "" }, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "DT_ENVIRONMENT") {
		t.Errorf("err = %v, want the variables to set", err)
	}
}

// report and why read a Dynatrace scan like any other. Nothing is
// recommended from a query log that covers hours of the window, the
// detector is named as the reader of what it reads, and no gap names
// Grafana.
func TestReportAndWhyOnADynatraceScan(t *testing.T) {
	setNowAt(t, dynatraceScanTime)
	newFakeDynatrace(t)
	dir := t.TempDir()
	db := filepath.Join(dir, "tvt.db")
	if err := runScan(context.Background(), scanOptions{Source: "dynatrace", DB: db, Window: 30}, dynatraceEnv, io.Discard); err != nil {
		t.Fatal(err)
	}
	jsonPath := filepath.Join(dir, "report.json")
	var out bytes.Buffer
	if err := runReport(context.Background(), reportOptions{DB: db, JSON: jsonPath, HTML: filepath.Join(dir, "report.html"), Top: 50}, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	raw, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatal(err)
	}
	var rep struct {
		Recommendations []struct {
			Signal string `json:"signal"`
			Action string `json:"action"`
		} `json:"recommendations"`
	}
	if err := json.Unmarshal(raw, &rep); err != nil {
		t.Fatal(err)
	}
	for _, r := range rep.Recommendations {
		if strings.HasPrefix(r.Action, "drop") {
			t.Errorf("%s is recommended as %s from a query log that covers hours", r.Signal, r.Action)
		}
	}
	if !bytes.Contains(raw, []byte("dynatrace query log")) {
		t.Error("the report does not name the Dynatrace query log")
	}

	out.Reset()
	if err := runWhy(context.Background(), whyOptions{DB: db, Signal: "dt:metric:tvt.seed.checkout.errors"}, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "tvt seed: checkout errors high") {
		t.Errorf("why does not name the detector:\n%s", out.String())
	}
	out.Reset()
	if err := runWhy(context.Background(), whyOptions{DB: db, Signal: "dt:metric:tvt.seed.unused.legacy_gauge"}, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "dynatrace query log") || strings.Contains(strings.ToLower(out.String()), "grafana") {
		t.Errorf("why on an unread Dynatrace metric should name the Dynatrace query log's gap and nothing of Grafana's:\n%s", out.String())
	}
}

// Someone opened the seed dashboard (the Dec 20 capture): what it charts
// becomes keep_high, through the dashboard itself and through the app
// queries, and tvt usage writes the dashboard's last view.
func TestDynatraceDashboardView(t *testing.T) {
	setNowAt(t, time.Date(2026, 12, 20, 4, 0, 0, 0, time.UTC))
	f := newFakeDynatrace(t)
	f.queryLog = "query/query_log_summary_apps_result.json"
	dir := t.TempDir()
	db := filepath.Join(dir, "tvt.db")
	var out bytes.Buffer
	if err := runScan(context.Background(), scanOptions{Source: "dynatrace", DB: db, Window: 30}, dynatraceEnv, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "1 dashboard opened") {
		t.Errorf("output:\n%s", out.String())
	}
	g := readGraph(t, db)
	// cart_value is read only by the dashboard: viewed, so keep_high.
	// requests is also the SLO's, which outranks a view.
	if c := g.signals["dt:metric:tvt.seed.checkout.cart_value"].Class; c != string(score.ClassKeepHigh) {
		t.Errorf("cart_value is %q, want keep_high", c)
	}
	if c := g.signals["dt:metric:tvt.seed.checkout.requests"].Class; c != string(score.ClassHardKeep) {
		t.Errorf("requests is %q, want hard_keep", c)
	}
	if v := g.consumers["dt:dashboard:00000000-0000-4000-8000-000000000002"].LastViewed; v.Format("2006-01-02T15:04") != "2026-12-20T03:46" {
		t.Errorf("dashboard last viewed %v", v)
	}
	// An opened dashboard is never a system dependency.
	for _, r := range g.refs {
		if r.ConsumerID == "dt:system" {
			t.Errorf("a dashboard query was read as a system query: %+v", r)
		}
	}

	csvPath := filepath.Join(dir, "usage.csv")
	out.Reset()
	if err := runDynatraceUsage(context.Background(), usageOptions{Source: "dynatrace", Out: csvPath, Gaps: true}, dynatraceEnv, &out, io.Discard); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	raw, err := os.ReadFile(csvPath)
	if err != nil {
		t.Fatal(err)
	}
	want := "kind,id,last_used,source\ndashboard,00000000-0000-4000-8000-000000000002,2026-12-20T03:46:09Z,dynatrace:query-log-view\n"
	if string(raw) != want {
		t.Errorf("usage CSV =\n%s\nwant\n%s", raw, want)
	}
	for _, s := range []string{"Read 1 anomaly detectors, 1 SLOs, 1 dashboards and 1 notebooks.", "Wrote 1 rows", "No evidence for 3 assets", "notebook 00000000-0000-4000-8000-000000000003"} {
		if !strings.Contains(out.String(), s) {
			t.Errorf("summary lacks %q:\n%s", s, out.String())
		}
	}
}

func TestInitDynatrace(t *testing.T) {
	f := newFakeDynatrace(t)
	out := filepath.Join(t.TempDir(), "tvt.yaml")
	var stdout, stderr bytes.Buffer
	o := initOptions{scanOptions: scanOptions{Source: "dynatrace"}, Out: out}
	if code := initDynatrace(o, dynatraceEnv, &stdout, &stderr); code != exitOK {
		t.Fatalf("exit %d\n%s%s", code, stdout.String(), stderr.String())
	}
	if n := strings.Count(stdout.String(), "ok    dynatrace   reads "); n != 5 {
		t.Errorf("%d ok lines, want 5:\n%s", n, stdout.String())
	}
	if !strings.Contains(stdout.String(), "Next: tvt scan --config "+out+" --source dynatrace") {
		t.Errorf("output:\n%s", stdout.String())
	}
	if _, err := config.Load(out); err != nil {
		t.Fatalf("the written tvt.yaml doesn't load: %v", err)
	}
	b, _ := os.ReadFile(out)
	if !strings.Contains(string(b), `environment: "abc12345"`) || strings.Contains(string(b), "a-platform-token") {
		t.Errorf("config:\n%s", b)
	}
	// It does not overwrite.
	if code := initDynatrace(o, dynatraceEnv, &stdout, &stderr); code != exitUsage {
		t.Errorf("overwrite without --force: exit %d", code)
	}

	// A token short of one scope: the line names it, nothing is written.
	f.refuse["/platform/slo/v1/slos"] = `{"error":{"code":403,"message":"Missing scope slo:slos:read"}}`
	out2 := filepath.Join(t.TempDir(), "tvt.yaml")
	stdout.Reset()
	if code := initDynatrace(initOptions{scanOptions: scanOptions{Source: "dynatrace"}, Out: out2}, dynatraceEnv, &stdout, &stderr); code != exitError {
		t.Errorf("a partial token: exit %d", code)
	}
	if !strings.Contains(stdout.String(), "fail  dynatrace") || !strings.Contains(stdout.String(), "slo:slos:read") || !strings.Contains(stdout.String(), "not written") {
		t.Errorf("output:\n%s", stdout.String())
	}
	if _, err := os.Stat(out2); err == nil {
		t.Error("tvt.yaml was written")
	}

	// A Grafana URL does not apply.
	if code := initDynatrace(initOptions{scanOptions: scanOptions{Source: "dynatrace", Grafana: "https://g.example"}, Out: out2}, dynatraceEnv, &stdout, &stderr); code != exitUsage {
		t.Errorf("--grafana with dynatrace: exit %d", code)
	}
}

// With a card that has Dynatrace prices, custom metric keys are priced by
// the data points they ingested, Dynatrace's own keys included.
func TestScanDynatraceCost(t *testing.T) {
	setNowAt(t, dynatraceScanTime)
	newFakeDynatrace(t)
	dir := t.TempDir()
	cfg := filepath.Join(dir, "tvt.yaml")
	if err := os.WriteFile(cfg, []byte("pricecard: dynatrace-dps\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(dir, "tvt.db")
	var out bytes.Buffer
	if err := runScan(context.Background(), scanOptions{Source: "dynatrace", DB: db, Window: 30, Config: cfg}, dynatraceEnv, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "52 metric keys priced by the data points ingested in the last 9 days, at dynatrace-dps: 9 custom, 43 built-in (dt.*)") {
		t.Errorf("output:\n%s", out.String())
	}
	g := struct{ costs map[string]graph.Cost }{map[string]graph.Cost{}}
	{
		st, err := store.Open(context.Background(), db)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		info, err := st.LatestScan(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		cs, err := st.Costs(context.Background(), info.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range cs {
			g.costs[c.SignalID] = c
		}
	}
	// 6,800 data points in 9 days at $0.15 per 100k, as tvt's 30-day month.
	const perMonth = 30.0 / 9 * 0.0000015
	for metric, points := range map[string]float64{
		"tvt.seed.unused.debug_counter": 6800, "tvt.seed.checkout.requests": 102, "tvt.seed.checkout.cart_value": 680, "tvt.seed.probe": 1,
	} {
		got, want := g.costs["dt:metric:"+metric].MonthlyCost, points*perMonth
		if got <= 0 || got < want*0.999 || got > want*1.001 {
			t.Errorf("%s costs %g a month, want %g", metric, got, want)
		}
	}
	// A built-in key is priced the same way, and says what that assumes.
	for metric, points := range map[string]float64{
		"dt.billing.code_monitoring.usage": 86, "dt.sfm.server.monitored_entities.attribute_change_update_queue_size": 185159,
	} {
		c := g.costs["dt:metric:"+metric]
		if want := points * perMonth; c.MonthlyCost < want*0.999 || c.MonthlyCost > want*1.001 {
			t.Errorf("%s costs %g a month, want %g", metric, c.MonthlyCost, want)
		}
	}
	custom, builtIn := 0, 0
	for id, c := range g.costs {
		if c.MonthlyCost <= 0 {
			t.Errorf("%s is not priced", id)
		}
		if !strings.Contains(c.IntervalAssumed, "data points ingested") {
			t.Errorf("%s: how = %q", id, c.IntervalAssumed)
		}
		if strings.HasPrefix(id, "dt:metric:dt.") {
			builtIn++
			if !strings.Contains(c.IntervalAssumed, "built-in metric, priced like a custom one") {
				t.Errorf("%s: how = %q: a built-in key must say what its price assumes", id, c.IntervalAssumed)
			}
		} else {
			custom++
			if strings.Contains(c.IntervalAssumed, "built-in") {
				t.Errorf("%s: how = %q", id, c.IntervalAssumed)
			}
		}
	}
	if custom != 9 || builtIn != 43 {
		t.Errorf("%d custom and %d built-in keys priced, want 9 and 43", custom, builtIn)
	}
}

// builtInBatches is the first key of each built-in data point query the
// fixture inventory makes, and the recorded answer it gets.
var builtInBatches = map[string]int{
	"dt.billing.code_monitoring.usage":                                0,
	"dt.billing.traces.maximum_included_adaptive_volume_per_minute":   1,
	"dt.sfm.ingest.api.request_size":                                  2,
	"dt.sfm.server.configured_data_retention.rum_non_aggregated_data": 3,
	"dt.sfm.server.monitored_entities.overall_generic_entity_count":   4,
}

// billedUsageOf scans the fixtures with cfg ("" for none) and returns the
// scan's output and its stored billed usage.
func billedUsageOf(t *testing.T, cfg string) (string, []graph.BilledUsage) {
	t.Helper()
	dir := t.TempDir()
	o := scanOptions{Source: "dynatrace", DB: filepath.Join(dir, "tvt.db"), Window: 30}
	if cfg != "" {
		o.Config = filepath.Join(dir, "tvt.yaml")
		if err := os.WriteFile(o.Config, []byte(cfg), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	if err := runScan(context.Background(), o, dynatraceEnv, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	st, err := store.Open(context.Background(), o.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	info, err := st.LatestScan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	usage, err := st.BilledUsage(context.Background(), info.ID)
	if err != nil {
		t.Fatal(err)
	}
	return out.String(), usage
}

// The billing usage events are stored per capability in the rate card's
// unit, priced at the card, each with how the figure was arrived at.
func TestScanDynatraceBilledUsage(t *testing.T) {
	setNowAt(t, dynatraceScanTime)
	newFakeDynatrace(t)
	out, usage := billedUsageOf(t, "pricecard: dynatrace-dps\n")
	if want := "billing      4 capabilities billed in the last 30 days, in 4 rows by bucket, metric source and host: 0.011939 USD at dynatrace-dps. Dynatrace's estimate of the bill, not the invoice"; !strings.Contains(out, want) {
		t.Errorf("output lacks %q:\n%s", want, out)
	}
	// Each cost is the account's own booked cost for the same usage
	// (testdata/dynatrace/account/environments_cost.json, both days).
	want := []struct {
		capability, key, bucket, source, unit string
		quantity, cost                        float64
	}{
		{"Log Management & Analytics - Ingest & Process", "LOG_MANAGEMENT_INGEST", "default_logs", "", "GiB", 0.000778223, 0.0001464898 + 0.000009155},
		{"Log Management & Analytics - Query", "LOG_MANAGEMENT_ANALYZE", "", "", "GiB scanned", 0.000004801, 1.68e-8},
		{"Log Management & Analytics - Retain", "LOG_MANAGEMENT_RETAIN", "default_logs", "", "GiB-days", 0.001567719, 0.0000010979},
		{"Metrics - Ingest & Process", "METRICS_INGEST", "default_metrics", "other", "data points", 7855, 0.0114255 + 0.000357},
	}
	if len(usage) != len(want) {
		t.Fatalf("%d rows stored, want %d: %+v", len(usage), len(want), usage)
	}
	near := func(got, want float64) bool { return got > want*0.999 && got < want*1.001 }
	var total float64
	for i, w := range want {
		u := usage[i]
		if u.Capability != w.capability || u.Key != w.key || u.Bucket != w.bucket || u.MetricSource != w.source || u.Unit != w.unit || u.Host != "" {
			t.Errorf("row %d = %+v, want %+v", i, u, w)
		}
		if !near(u.Quantity, w.quantity) || !near(u.Cost, w.cost) {
			t.Errorf("%s: %g %s costing %g, want %g costing %g", u.Capability, u.Quantity, u.Unit, u.Cost, w.quantity, w.cost)
		}
		if !strings.Contains(u.Method, "billing usage event") || !strings.Contains(u.Method, "not the invoice") || !strings.Contains(u.Method, "at dynatrace-dps's "+w.key+" price") {
			t.Errorf("%s: method = %q", u.Capability, u.Method)
		}
		if u.Events <= 0 || u.First.IsZero() || u.Last.Before(u.First) {
			t.Errorf("%s: %d events from %s to %s", u.Capability, u.Events, u.First, u.Last)
		}
		total += u.Cost
	}
	// The subscription's budget shows 0.0119392595 used for these two days
	// (account/subscription.json).
	if !near(total, 0.0119392595) {
		t.Errorf("billed usage costs %g in all, the account booked 0.0119392595", total)
	}
}

// Without Dynatrace prices the usage is stored all the same, unpriced,
// and says why.
func TestScanDynatraceBilledUsageUnpriced(t *testing.T) {
	setNowAt(t, dynatraceScanTime)
	newFakeDynatrace(t)
	out, usage := billedUsageOf(t, "")
	if !strings.Contains(out, "billing      4 capabilities billed in the last 30 days, in 4 rows by bucket, metric source and host. Dynatrace's estimate") {
		t.Errorf("output:\n%s", out)
	}
	if len(usage) != 4 {
		t.Fatalf("%d rows stored, want 4", len(usage))
	}
	for _, u := range usage {
		if u.Cost != 0 || u.Quantity <= 0 || !strings.Contains(u.Method, "Not priced: the scan has no price card with Dynatrace rates") {
			t.Errorf("%s: cost %g, quantity %g, method %q", u.Capability, u.Cost, u.Quantity, u.Method)
		}
	}
}

// A tenant with no billing event yet (the trial on its first day) scans,
// and says nothing can be checked against the bill.
func TestScanDynatraceNoBillingEvents(t *testing.T) {
	setNowAt(t, dynatraceScanTime)
	f := newFakeDynatrace(t)
	f.billing = ""
	out, usage := billedUsageOf(t, "pricecard: dynatrace-dps\n")
	if len(usage) != 0 {
		t.Errorf("stored %+v from no billing event", usage)
	}
	if !strings.Contains(out, "billing      no billing usage event in the last 30 days, so nothing tvt attributes can be checked against the bill") {
		t.Errorf("output:\n%s", out)
	}
}

func TestDynatraceBilledUsageUnknownCapability(t *testing.T) {
	card, err := cost.Load("dynatrace-dps")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	got := dynatraceBilledUsage([]dynatrace.BilledUsage{
		{Capability: "Full-Stack Monitoring", Host: "HOST-1", Events: 4, GiBHours: 64, First: at, Last: at},
		{Capability: "Log Management & Analytics - Query", Events: 1, Bytes: 1 << 30, First: at, Last: at},
	}, &card)
	if u := got[0]; u.Key != "" || u.Quantity != 0 || u.Cost != 0 || u.Host != "HOST-1" || !strings.Contains(u.Method, "no recorded billing event of this capability") {
		t.Errorf("a capability tvt has no recorded event for = %+v", u)
	}
	if u := got[1]; u.Cost != 0.0035 || u.Unit != "GiB scanned" {
		t.Errorf("1 GiB scanned = %+v, want 0.0035", u)
	}
	delete(card.Dynatrace.Capabilities, "LOG_MANAGEMENT_ANALYZE")
	if u := dynatraceBilledUsage([]dynatrace.BilledUsage{{Capability: "Log Management & Analytics - Query", Events: 1, Bytes: 1 << 30, First: at, Last: at}}, &card)[0]; u.Cost != 0 || !strings.Contains(u.Method, "dynatrace-dps has no LOG_MANAGEMENT_ANALYZE price") {
		t.Errorf("a capability the card lacks = %+v", u)
	}
}
