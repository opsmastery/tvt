package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/opsmastery/tvt/pkg/collect/dynatrace"
	"github.com/opsmastery/tvt/pkg/config"
	"github.com/opsmastery/tvt/pkg/cost"
	"github.com/opsmastery/tvt/pkg/graph"
	"github.com/opsmastery/tvt/pkg/report"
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
	// queryLogMore, when set, is a second cut of the same query log read
	// whose records are served after queryLog's: the tenant's one answer
	// held both, and each recorded file is a cut of it.
	queryLogMore string
	// hosts, when set, is the records array the host billing read is
	// answered with: a made-up answer in which the metric names the host,
	// which no tenant gave.
	hosts string
	// oneagent answers the host billing read as the tenant did with one
	// OneAgent host (Dec 28, 2026, S26): a metric row that names no host,
	// and the Full-Stack billing events that do. Without it the events
	// read fails the test: a tenant with no host is not asked.
	oneagent bool
	// billingDays are the windows the billing usage read was asked for.
	billingDays []string
	// skew multiplies the custom keys' recorded data points (0: as
	// recorded), to stand in for an attribution that is off.
	skew float64
	// queries are the DQL queries received, in order. deep is the
	// fixture a query over the logs is answered with, and deepRaw a
	// whole answer to give in its place. With neither, a query over the
	// logs fails the test: only a deep scan may send one.
	queries       []string
	deep, deepRaw string
	deepStatus    int
	// spans, spansRaw and spansStatus do the same for a query over the
	// spans: without one, such a query fails the test.
	spans, spansRaw string
	spansStatus     int
	// buckets is the bucket definitions fixture (empty: the Dec 20 one,
	// whose spans bucket holds no record).
	buckets string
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

// joined serves the first recorded answer with the second one's records
// after its own.
func (f *fakeDynatrace) joined(w http.ResponseWriter, first, second string) {
	read := func(name string) map[string]any {
		b, err := os.ReadFile(filepath.Join("../../testdata/dynatrace", name))
		var v map[string]any
		if err == nil {
			err = json.Unmarshal(b, &v)
		}
		if err != nil {
			f.t.Errorf("fixture %s: %v", name, err)
		}
		return v
	}
	a, b := read(first), read(second)
	ra, _ := a["result"].(map[string]any)
	rb, _ := b["result"].(map[string]any)
	if ra == nil || rb == nil {
		http.Error(w, "no fixture", 500)
		return
	}
	recs, _ := ra["records"].([]any)
	more, _ := rb["records"].([]any)
	ra["records"] = append(recs, more...)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(a)
}

// billingQuery is the billing usage read, whatever its window.
var billingQuery = regexp.MustCompile(`^fetch dt\.system\.events, from: now\(\)-(\d+)d, scanLimitGBytes: 1 \| filter event\.kind == "BILLING_USAGE_EVENT" \| dedup event\.id \| summarize `)

// hostEventsQuery is the read of the Full-Stack billing events per host,
// over the days the host billing metric is read for.
const hostEventsQuery = `fetch dt.system.events, from: now()-9d, scanLimitGBytes: 1 | filter event.kind == "BILLING_USAGE_EVENT" and event.type == "Full-Stack Monitoring" | dedup event.id | summarize `

// skewed serves a recorded data point answer with every count multiplied
// by f.skew.
func (f *fakeDynatrace) skewed(w http.ResponseWriter, name string) {
	b, err := os.ReadFile(filepath.Join("../../testdata/dynatrace", name))
	if err != nil {
		f.t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		f.t.Fatal(err)
	}
	rec := doc["result"].(map[string]any)["records"].([]any)[0].(map[string]any)
	for k, v := range rec {
		if n, ok := v.(float64); ok {
			rec[k] = math.Round(n * f.skew)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(doc)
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
		f.mu.Lock()
		f.queries = append(f.queries, b.Query)
		f.mu.Unlock()
		switch {
		case strings.HasPrefix(b.Query, "fetch logs"):
			switch {
			case f.deepStatus != 0:
				w.WriteHeader(f.deepStatus)
				io.WriteString(w, `{"error":{"code":403,"message":"Missing scope storage:logs:read"}}`)
			case f.deepRaw != "":
				io.WriteString(w, f.deepRaw)
			case f.deep != "":
				f.file(w, f.deep)
			default:
				f.t.Errorf("a billed query over the logs was sent by a scan that is not deep: %s", b.Query)
				http.Error(w, "no fixture", 400)
			}
		case strings.HasPrefix(b.Query, "fetch spans"):
			switch {
			case f.spansStatus != 0:
				w.WriteHeader(f.spansStatus)
				io.WriteString(w, `{"error":{"code":403,"message":"Missing scope storage:spans:read"}}`)
			case f.spansRaw != "":
				io.WriteString(w, f.spansRaw)
			case f.spans != "":
				f.file(w, f.spans)
			default:
				f.t.Errorf("a billed query over the spans was sent by a scan that may not send one: %s", b.Query)
				http.Error(w, "no fixture", 400)
			}
		case strings.HasSuffix(b.Query, "| limit 1"): // a preflight probe
			io.WriteString(w, `{"state":"SUCCEEDED","result":{"records":[{"a":"1"}],"metadata":{"grail":{"scannedBytes":0,"notifications":[]}}}}`)
		case strings.HasPrefix(b.Query, hostEventsQuery):
			if !f.oneagent {
				f.t.Errorf("the Full-Stack billing events were read on a tenant whose metric bills no unnamed host: %s", b.Query)
				http.Error(w, "no fixture", 400)
				return
			}
			f.file(w, "query/oneagent_host_billing_events_result.json")
		case billingQuery.MatchString(b.Query):
			f.mu.Lock()
			f.billingDays = append(f.billingDays, billingQuery.FindStringSubmatch(b.Query)[1])
			f.mu.Unlock()
			if f.billing == "" {
				io.WriteString(w, `{"state":"SUCCEEDED","result":{"records":[],"metadata":{"grail":{"scannedBytes":0,"notifications":[]}}}}`)
				return
			}
			f.file(w, f.billing)
		case strings.HasPrefix(b.Query, "fetch dt.system.events") && strings.Contains(b.Query, "isNotNull(query_id)"):
			// The query spend read: billing events joined to the query log.
			f.file(w, "query/query_spend_summary_result.json")
		case strings.HasPrefix(b.Query, "timeseries records = sum(dt.log.status_per_entity_count), by: {service.name, status, orig.dt.system.bucket, dt.openpipeline.source}, from: now()-9d, interval: 24h"):
			f.file(w, "query/log_records_by_service_result.json")
		case strings.HasPrefix(b.Query, "timeseries {full_stack = sum(dt.billing.full_stack_monitoring.usage), ") &&
			strings.Contains(b.Query, "by: {dt.entity.host}, union: true, from: now()-9d, interval: 24h"):
			if f.hosts != "" {
				io.WriteString(w, `{"state":"SUCCEEDED","result":{"records":`+f.hosts+`,"metadata":{"grail":{"scannedBytes":0,"notifications":[]}}}}`)
				return
			}
			if f.oneagent {
				f.file(w, "query/oneagent_host_billing_result.json")
				return
			}
			f.file(w, "query/host_billing_result.json")
		case strings.HasPrefix(b.Query, "fetch dt.system.events"):
			if f.queryLogMore != "" {
				f.joined(w, f.queryLog, f.queryLogMore)
				return
			}
			f.file(w, f.queryLog)
		case strings.HasPrefix(b.Query, "timeseries {p0 = sum(`tvt.seed.checkout.cart_value`, rollup: count), ") &&
			strings.Contains(b.Query, "union: true, from: now()-9d, interval: 24h"):
			if f.skew > 0 {
				f.skewed(w, "query/metric_data_points_result.json")
				return
			}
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
	case p == "/platform/classic/environment-api/v2/settings/objects" && r.URL.Query().Get("schemaIds") == "builtin:anomaly-detection.metric-events":
		f.file(w, "platform/settings_builtin_anomaly-detection_metric-events.json")
	case p == "/platform/classic/environment-api/v2/settings/objects":
		f.file(w, "platform/settings_builtin_davis_anomaly-detectors.json")
	case p == "/platform/storage/management/v1/bucket-definitions":
		if got := r.URL.Query().Get("add-fields"); got != "estimatedUncompressedBytes,records" {
			f.t.Errorf("bucket definitions asked with add-fields=%q", got)
		}
		if f.buckets != "" {
			f.file(w, f.buckets)
			return
		}
		f.file(w, "platform/bucket_definitions.json")
	case strings.HasPrefix(p, "/platform/classic/environment-api/v2/settings/schemas/"):
		id := strings.TrimPrefix(p, "/platform/classic/environment-api/v2/settings/schemas/")
		f.file(w, "platform/schema_"+strings.NewReplacer(":", "_", ".", "_").Replace(id)+".json")
	case p == "/platform/automation/v1/workflows":
		// As recorded: the trial's token may not list workflows.
		w.WriteHeader(403)
		f.file(w, "platform/workflows.json")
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
	// tvt read the three places it lists in full, and names three it did
	// not: documents private to other users, workflows (the token is
	// refused) and the classic reads no platform token can see. Three of
	// six.
	rd := cov[scan.SourceDynatraceReaders]
	if !rd.Configured || rd.Coverage != 0.5 {
		t.Errorf("readers source = %+v", rd)
	}
	for _, want := range []string{"private documents: a dashboard or notebook private to another user is not listed", "workflows: skipped: the token may not list them (HTTP 403: Forbidden)", "classic reads: reads through the classic Metrics API and classic dashboards are not in the query log"} {
		if !strings.Contains(rd.Gap, want) {
			t.Errorf("readers gap lacks %q: %s", want, rd.Gap)
		}
	}
	if strings.Contains(rd.Gap, "classic metric event") {
		t.Errorf("the tenant has no classic metric event: %s", rd.Gap)
	}
	if want := "footprint    19 requests (Buckets 1, Documents 4, Grail query 8, SLOs 2, Settings 3, Workflows 1), 0 writes; 0 bytes scanned by tvt's queries; each query capped at 1 GiB scanned, and none reads logs, spans or events; skipped: Workflows"; !strings.Contains(out.String(), want) {
		t.Errorf("output lacks %q:\n%s", want, out.String())
	}
	fp, err := st.Footprint(ctx, info.ID)
	if err != nil {
		t.Fatal(err)
	}
	var requests int64
	for _, f := range fp {
		requests += f.Requests
		if f.Writes != 0 {
			t.Errorf("%s: %d writes", f.API, f.Writes)
		}
		if (f.Skipped != "") != (f.API == dynatrace.APIWorkflows) || (f.LimitBytes != 0) != (f.API == dynatrace.APIGrailQuery) {
			t.Errorf("footprint row = %+v", f)
		}
	}
	// Every request the fake tenant got is in the footprint, and no more.
	f.mu.Lock()
	hits := int64(len(f.hits))
	f.mu.Unlock()
	if requests != hits || len(fp) != 6 {
		t.Errorf("footprint holds %d requests in %d APIs, the tenant got %d", requests, len(fp), hits)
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
	for _, want := range []string{
		"52 metric keys priced by the data points ingested in the last 9 days, at dynatrace-dps: 9 custom, 43 built-in (dt.*), in no billing event of those days, so they cost nothing here",
		"reconcile    Metrics - Ingest & Process: billed 7855 data points in the last 9 days, tvt attributes 8093: 3.0% more than was billed, within 5%",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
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
	// The bill of the same days holds the custom keys' data points and no
	// more (7,855 billed, 8,093 counted on custom keys, 255,928 on
	// built-in ones), so a built-in key costs nothing and says why.
	custom, builtIn := 0, 0
	for id, c := range g.costs {
		if !strings.Contains(c.IntervalAssumed, "data points ingested") {
			t.Errorf("%s: how = %q", id, c.IntervalAssumed)
		}
		if strings.HasPrefix(id, "dt:metric:dt.") {
			builtIn++
			if c.MonthlyCost != 0 || !strings.Contains(c.IntervalAssumed, "built-in metric, not billed: the billing events of the same days hold the custom keys' data points and no more") {
				t.Errorf("%s costs %g, how = %q: a built-in key the bill does not hold costs nothing and says why", id, c.MonthlyCost, c.IntervalAssumed)
			}
		} else {
			custom++
			if c.MonthlyCost <= 0 {
				t.Errorf("%s is not priced", id)
			}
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

// reconciled scans the fixtures with cfg and returns the output, the
// stored reconciliations by rate card key and the stored costs by signal.
func reconciled(t *testing.T, cfg string) (string, map[string]graph.Reconciliation, map[string]graph.Cost) {
	t.Helper()
	dir := t.TempDir()
	o := scanOptions{Source: "dynatrace", DB: filepath.Join(dir, "tvt.db"), Window: 30, Config: filepath.Join(dir, "tvt.yaml")}
	if err := os.WriteFile(o.Config, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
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
	recs, err := st.Reconciliations(context.Background(), info.ID)
	if err != nil {
		t.Fatal(err)
	}
	byKey := map[string]graph.Reconciliation{}
	for _, r := range recs {
		if r.Capability == hostMetricCapability {
			byKey[hostMetricCapability] = r // shares metric ingest's key
			continue
		}
		byKey[r.Key] = r
	}
	cs, err := st.Costs(context.Background(), info.ID)
	if err != nil {
		t.Fatal(err)
	}
	costs := map[string]graph.Cost{}
	for _, c := range cs {
		costs[c.SignalID] = c
	}
	return out.String(), byKey, costs
}

// builtInCost is what the fixtures' built-in keys cost a month in all.
func builtInCost(costs map[string]graph.Cost) (total float64) {
	for id, c := range costs {
		if strings.HasPrefix(id, "dt:metric:dt.") {
			total += c.MonthlyCost
		}
	}
	return total
}

// The fixtures reconcile: the custom keys' data points are within 5
// percent of the billed ones for the same days, and the difference is
// stored, not spread over the keys.
func TestScanDynatraceReconciliation(t *testing.T) {
	setNowAt(t, dynatraceScanTime)
	f := newFakeDynatrace(t)
	out, recs, costs := reconciled(t, "pricecard: dynatrace-dps\n")
	// The bill is read for the window, and again for the days data
	// points are counted over.
	if got := strings.Join(f.billingDays, ","); got != "30,9" {
		t.Errorf("billing read for %s days, want 30 and 9", got)
	}
	m := recs["METRICS_INGEST"]
	if m.Billed != 7855 || m.Attributed != 8093 || m.Unattributed != -238 || !m.Within || m.Tolerance != 0.05 || m.Days != 9 || m.Unit != "data points" {
		t.Errorf("metric ingest = %+v", m)
	}
	if want := -238 * 0.0000015; math.Abs(m.UnattributedCost-want) > 1e-12 {
		t.Errorf("the difference costs %g, want %g", m.UnattributedCost, want)
	}
	for _, want := range []string{"tvt counted 8093 data points on 9 custom metric keys and 255928 on 43 built-in (dt.*) keys", "the built-in keys were not billed", "Billing events arrive hours late"} {
		if !strings.Contains(m.Note, want) {
			t.Errorf("note lacks %q: %s", want, m.Note)
		}
	}
	if got := builtInCost(costs); got != 0 {
		t.Errorf("built-in keys cost %g a month: the bill does not hold them", got)
	}
	// Log ingest and retention are attributed to buckets as billed, and
	// log queries to the billed queries the query log holds.
	for key, note := range map[string]string{"LOG_MANAGEMENT_INGEST": "Attributed to buckets", "LOG_MANAGEMENT_RETAIN": "Attributed to buckets",
		"LOG_MANAGEMENT_ANALYZE": "Attributed to the queries the query log holds"} {
		r := recs[key]
		if r.Billed <= 0 || r.Attributed != r.Billed || r.Unattributed != 0 || !r.Within || r.UnattributedCost != 0 || !strings.Contains(r.Note, note) {
			t.Errorf("%s = %+v", key, r)
		}
	}
	if len(recs) != 4 {
		t.Errorf("%d reconciliations, want 4: %+v", len(recs), recs)
	}
	if !strings.Contains(out, "reconcile    Log Management & Analytics - Retain: billed 0.00156772 GiB-days in the last 9 days, tvt attributes 0.00156772: they match") {
		t.Errorf("output:\n%s", out)
	}
}

// With a Full-Stack host the bill also holds the data points the host
// sent, 1,482 on the recorded tenant, under no metric key. They are
// reconciled apart, so the custom keys still match and no built-in key is
// priced as if it were billed.
func TestScanDynatraceReconciliationHost(t *testing.T) {
	setNowAt(t, dynatraceScanTime)
	f := newFakeDynatrace(t)
	f.oneagent = true
	f.billing = "query/oneagent_billing_usage_summary_result.json"
	out, recs, costs := reconciled(t, "pricecard: dynatrace-dps\n")
	m := recs["METRICS_INGEST"]
	if m.Capability != metricIngestCapability || m.Billed != 7866 || m.Attributed != 8093 || !m.Within {
		t.Errorf("metric ingest = %+v", m)
	}
	if !strings.Contains(m.Note, "without the 1482 data points from host monitoring") {
		t.Errorf("note: %s", m.Note)
	}
	if h := recs[hostMetricCapability]; h.Billed != 1482 || h.Attributed != 1482 || !h.Within || !strings.Contains(h.Note, "name no metric key") {
		t.Errorf("host metric ingest = %+v", h)
	}
	if got := builtInCost(costs); got != 0 {
		t.Errorf("built-in keys cost %g a month: the bill does not say it holds them", got)
	}
	unpriced := 0
	for id, c := range costs {
		if strings.HasPrefix(id, "dt:metric:dt.") && strings.Contains(c.IntervalAssumed, "not priced: the custom keys' data points match the bill without the 1482 from host monitoring") {
			unpriced++
		}
	}
	if unpriced != 43 {
		t.Errorf("%d built-in keys say why they are not priced, want 43", unpriced)
	}
	if costs["dt:metric:tvt.seed.unused.debug_counter"].MonthlyCost <= 0 {
		t.Error("the custom keys lost their price")
	}
	for _, want := range []string{
		"reconcile    Metrics - Ingest & Process: billed 7866 data points in the last 9 days, tvt attributes 8093: 2.9% more than was billed, within 5%",
		"reconcile    Metrics - Ingest & Process (fullstack): billed 1482 data points in the last 9 days, from host monitoring and of no named metric key",
		"43 built-in (dt.*), not priced: the bill holds 1482 data points from host monitoring",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

// Which keys the bill holds, when some of it came from a Full-Stack host.
func TestReconcileDynatraceHost(t *testing.T) {
	card, err := cost.Load("dynatrace-dps")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	metric := func(source string, points int64) dynatrace.BilledUsage {
		return dynatrace.BilledUsage{Capability: metricIngestCapability, Bucket: "default_metrics", MetricSource: source, Events: 1, DataPoints: points, First: at, Last: at}
	}
	m := metricPoints{customKeys: 2, builtInKeys: 3, customPoints: 1000, builtInPoints: 9000}
	for _, c := range []struct {
		name               string
		source             string
		host, other        int64
		builtInBilled      bool
		within             bool
		billed, attributed float64
		setApart           int64
	}{
		{"custom keys and the host's points", "fullstack", 5000, 1010, false, true, 1010, 1000, 5000},
		{"the host's points are the built-in keys'", "fullstack", 9000, 1000, true, true, 10000, 10000, 0},
		{"the host sent the custom keys too", "fullstack", 600, 400, false, true, 1000, 1000, 0},
		{"nothing matches", "fullstack", 5000, 3000, true, false, 8000, 10000, 0},
		{"a source tvt does not know is not set apart", "infrastructure", 5000, 1000, true, false, 6000, 10000, 0},
	} {
		recs, builtInBilled, setApart := reconcileDynatrace([]dynatrace.BilledUsage{metric(c.source, c.host), metric("other", c.other)}, nil, m, 9, 0, &card)
		want := 1
		if c.setApart > 0 {
			want = 2
		}
		if len(recs) != want {
			t.Fatalf("%s: %d reconciliations, want %d: %+v", c.name, len(recs), want, recs)
		}
		if r := recs[0]; r.Capability != metricIngestCapability || builtInBilled != c.builtInBilled || setApart != c.setApart || r.Within != c.within || r.Billed != c.billed || r.Attributed != c.attributed {
			t.Errorf("%s: built-in billed %v, %d set apart, %+v", c.name, builtInBilled, setApart, r)
		}
	}
}

// An attribution that is off does not reconcile: with the custom keys'
// counts half again too high, neither they nor all keys match the bill.
// The difference is reported and no key's cost is bent to hide it.
func TestScanDynatraceReconciliationSkewed(t *testing.T) {
	setNowAt(t, dynatraceScanTime)
	f := newFakeDynatrace(t)
	f.skew = 1.5
	out, recs, costs := reconciled(t, "pricecard: dynatrace-dps\n")
	m := recs["METRICS_INGEST"]
	// 12,140 counted on custom keys (8,093 x 1.5, each key rounded) plus
	// 255,928 on built-in ones, against 7,855 billed.
	if m.Within || m.Billed != 7855 || m.Attributed != 12140+255928 || m.Unattributed != 7855-(12140+255928) {
		t.Errorf("skewed metric ingest = %+v", m)
	}
	if !strings.Contains(m.Note, "Neither the custom keys alone nor all keys together match the bill") {
		t.Errorf("note: %s", m.Note)
	}
	if !strings.Contains(out, "outside 5% (reconcile_tolerance): -260213 data points unattributed") {
		t.Errorf("output:\n%s", out)
	}
	// Every key keeps its own count's price: nothing is scaled to fit.
	const perMonth = 30.0 / 9 * 0.0000015
	if got, want := costs["dt:metric:tvt.seed.unused.debug_counter"].MonthlyCost, 10200*perMonth; got < want*0.999 || got > want*1.001 {
		t.Errorf("the skewed key costs %g a month, want its own count's %g", got, want)
	}
	if got := builtInCost(costs); got <= 0 {
		t.Error("built-in keys cost nothing, though the bill could not show they were not billed")
	}
}

// The tolerance comes from tvt.yaml: at 1 percent the fixtures' 3
// percent difference no longer reconciles.
func TestScanDynatraceReconciliationTolerance(t *testing.T) {
	setNowAt(t, dynatraceScanTime)
	newFakeDynatrace(t)
	_, recs, costs := reconciled(t, "pricecard: dynatrace-dps\nreconcile_tolerance: 0.01\n")
	if m := recs["METRICS_INGEST"]; m.Within || m.Tolerance != 0.01 {
		t.Errorf("at 1%%: %+v", m)
	}
	if got := builtInCost(costs); got <= 0 {
		t.Error("built-in keys cost nothing at a tolerance the custom keys do not meet")
	}
	_, recs, _ = reconciled(t, "pricecard: dynatrace-dps\nreconcile_tolerance: 0.04\n")
	if m := recs["METRICS_INGEST"]; !m.Within || m.Tolerance != 0.04 {
		t.Errorf("at 4%%: %+v", m)
	}
}

func TestReconcileDynatrace(t *testing.T) {
	card, err := cost.Load("dynatrace-dps")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	metric := func(points int64) []dynatrace.BilledUsage {
		return []dynatrace.BilledUsage{{Capability: metricIngestCapability, Bucket: "default_metrics", Events: 1, DataPoints: points, First: at, Last: at}}
	}
	m := metricPoints{customKeys: 2, builtInKeys: 3, customPoints: 1000, builtInPoints: 9000}
	for _, c := range []struct {
		name          string
		billed        []dynatrace.BilledUsage
		builtInBilled bool
		within        bool
		attributed    float64
	}{
		{"custom keys only", metric(1010), false, true, 1000},
		{"all keys", metric(9900), true, true, 10000},
		{"some built-in keys", metric(4000), true, false, 10000},
		{"more than tvt saw", metric(20000), true, false, 10000},
		{"less than the custom keys", metric(500), true, false, 10000},
	} {
		recs, builtInBilled, _ := reconcileDynatrace(c.billed, nil, m, 9, 0, &card)
		if len(recs) != 1 {
			t.Fatalf("%s: %+v", c.name, recs)
		}
		if r := recs[0]; builtInBilled != c.builtInBilled || r.Within != c.within || r.Attributed != c.attributed {
			t.Errorf("%s: built-in billed %v, %+v", c.name, builtInBilled, r)
		}
	}
	// No billing event at all: nothing to check against, nothing claimed.
	if recs, builtInBilled, _ := reconcileDynatrace(nil, nil, m, 9, 0, &card); len(recs) != 0 || !builtInBilled {
		t.Errorf("no billing events: %+v, built-in billed %v", recs, builtInBilled)
	}
	// Billing events, none for metrics: the counted points have no bill.
	logs := []dynatrace.BilledUsage{{Capability: "Log Management & Analytics - Query", Events: 1, Bytes: 1 << 30, First: at, Last: at}}
	recs, builtInBilled, _ := reconcileDynatrace(logs, nil, m, 9, 0, &card)
	if len(recs) != 2 || !builtInBilled || recs[1].Capability != metricIngestCapability || recs[1].Within || recs[1].Billed != 0 {
		t.Errorf("no metric billing event: %+v, built-in billed %v", recs, builtInBilled)
	}
	// With few built-in points both readings fit: the closer one wins.
	small := metricPoints{customKeys: 2, builtInKeys: 1, customPoints: 1000, builtInPoints: 20}
	if _, builtInBilled, _ := reconcileDynatrace(metric(1019), nil, small, 9, 0, &card); !builtInBilled {
		t.Error("1,019 billed is closer to all keys' 1,020 than to the custom keys' 1,000")
	}
	if _, builtInBilled, _ := reconcileDynatrace(metric(1001), nil, small, 9, 0, &card); builtInBilled {
		t.Error("1,001 billed is closer to the custom keys' 1,000")
	}
	// A capability with no recorded unit is not compared.
	if recs, _, _ := reconcileDynatrace([]dynatrace.BilledUsage{{Capability: "Full-Stack Monitoring", Events: 1, GiBHours: 4, First: at, Last: at}}, nil, metricPoints{}, 9, 0, &card); len(recs) != 0 {
		t.Errorf("an unpriced capability was reconciled: %+v", recs)
	}
}

// Reader coverage is the share of the places a reader can live that tvt
// read, each place counting the same.
func TestDynatraceReaderSource(t *testing.T) {
	readers := []dynatrace.Reader{
		{Kind: dynatrace.KindAnomalyDetector, ID: "d1", Name: "Errors"},
		{Kind: dynatrace.KindSLO, ID: "s1", Name: "Checkout"},
		{Kind: dynatrace.KindDashboard, ID: "b1", Name: "Shop"},
		{Kind: dynatrace.KindNotebook, ID: "n1", Name: "Latency"},
		{Kind: dynatrace.KindDashboard, ID: "r1", Name: "Ready-made", ReadyMade: true},
	}
	classic := dynatrace.Gap{Source: dynatrace.SurfaceClassicReads, Reason: "not in the query log"}
	for _, c := range []struct {
		name string
		gaps []dynatrace.Gap
		want float64
	}{
		{"everything read", nil, 1},
		{"one surface unread", []dynatrace.Gap{classic}, 3.0 / 4},
		{"two surfaces unread", []dynatrace.Gap{classic, {Source: dynatrace.SurfaceWorkflows, Reason: "skipped"}}, 3.0 / 5},
		{"private documents are a surface", []dynatrace.Gap{{Source: privateDocuments, Reason: "not listed"}}, 3.0 / 4},
		{"a notebook unread", []dynatrace.Gap{{Source: `notebook "Latency"`, Reason: "HTTP 403"}}, 2.5 / 3},
		{"the same notebook, two reasons", []dynatrace.Gap{{Source: `notebook "Latency"`, Reason: "a"}, {Source: `notebook "Latency"`, Reason: "b"}}, 2.5 / 3},
		{"the detector unread", []dynatrace.Gap{{Source: `anomaly_detector "Errors"`, Reason: "a query"}}, 2.0 / 3},
	} {
		got := dynatraceReaderSource(readers, c.gaps)
		if math.Abs(got.Coverage-c.want) > 1e-9 {
			t.Errorf("%s: coverage %v, want %v", c.name, got.Coverage, c.want)
		}
		if len(c.gaps) > 0 && !strings.Contains(got.Gap, c.gaps[0].Source+": "+c.gaps[0].Reason) {
			t.Errorf("%s: gap = %q", c.name, got.Gap)
		}
	}
	// A tenant with no reader of its own and nothing unread is covered.
	if got := dynatraceReaderSource(nil, nil); got.Coverage != 1 || got.Gap != "" {
		t.Errorf("empty tenant: %+v", got)
	}
}

// The report of a Dynatrace scan, end to end from the fixtures: billed
// usage, the reconciliation, the footprint, and every named gap, in the
// header and under `tvt why`.
func TestDynatraceReportSections(t *testing.T) {
	setNowAt(t, dynatraceScanTime)
	f := newFakeDynatrace(t)
	dir := t.TempDir()
	db, cfg := filepath.Join(dir, "tvt.db"), filepath.Join(dir, "tvt.yaml")
	if err := os.WriteFile(cfg, []byte("pricecard: dynatrace-dps\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runScan(context.Background(), scanOptions{Source: "dynatrace", DB: db, Window: 30, Config: cfg}, dynatraceEnv, io.Discard); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	sent := int64(len(f.hits))
	f.mu.Unlock()
	jsonPath, htmlPath := filepath.Join(dir, "report.json"), filepath.Join(dir, "report.html")
	var out bytes.Buffer
	if err := runReport(context.Background(), reportOptions{DB: db, Config: cfg, JSON: jsonPath, HTML: htmlPath, Top: 50}, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	f.mu.Lock()
	if int64(len(f.hits)) != sent {
		t.Errorf("the report sent %d requests: it reads the database only", int64(len(f.hits))-sent)
	}
	f.mu.Unlock()
	raw, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatal(err)
	}
	var rep report.Report
	if err := json.Unmarshal(raw, &rep); err != nil {
		t.Fatal(err)
	}
	if rep.Version != 13 {
		t.Errorf("report version %d", rep.Version)
	}
	// Billed usage: four rows, the dearest first, each an estimate.
	b := rep.Billing
	if len(b.Usage) != 4 || b.Usage[0].Key != "METRICS_INGEST" || b.Note != report.BillingEstimate || b.Cost < 0.01193 || b.Cost > 0.01195 {
		t.Errorf("billing = %+v", b)
	}
	// Reconciliation: every capability within tolerance.
	if len(b.Reconciliation) != 4 || b.Unreconciled != 0 {
		t.Errorf("reconciliation = %+v", b.Reconciliation)
	}
	// Storage, hosts and query spend, as the tenant holds them.
	u := rep.BackendUsage
	if u == nil || len(u.Buckets) != 4 || u.EmptyBuckets != 28 || len(u.LogVolume) != 3 || len(u.Hosts) != 0 || len(u.QuerySpend) != 1 {
		t.Fatalf("backend usage = %+v", u)
	}
	// The log bucket is the dearest: billed ingest, retention and the
	// two billed queries, which are reads of it.
	if l := u.Buckets[0]; l.Name != "default_logs" || l.RetentionDays != 35 || l.Records != 5441 || l.IngestCost <= 0 || l.RetainCost <= 0 || l.QueryCost <= 0 ||
		l.Reads != 2 || l.Finding != "" || len(l.Levers) != 0 {
		t.Errorf("log bucket = %+v", l)
	}
	if q := u.QuerySpend[0]; q.Key != "LOG_MANAGEMENT_ANALYZE" || q.Bucket != "default_logs" || q.Queries != 2 || q.Share != 1 || q.Own || len(q.Digest) != 12 || q.Sender != "sent with a token" {
		t.Errorf("query spend = %+v", q)
	}
	if bytes.Contains(raw, []byte("startsWith(log.source")) {
		t.Error("the report holds a query's text")
	}
	// Footprint: every request the tenant got, no write, no billed byte.
	fp := rep.Footprint
	if fp == nil || fp.Requests != sent || fp.Writes != 0 || fp.ScannedBytes != 0 || fp.LimitBytes != 1<<30 || len(fp.Skipped) != 1 || fp.Skipped[0].Source != "Workflows" {
		t.Errorf("footprint = %+v, the tenant got %d requests", fp, sent)
	}
	// The named gaps are in the header.
	gaps := map[string]bool{}
	for _, g := range rep.Gaps {
		for _, name := range []string{"workflows: skipped", "classic reads:", "private documents:"} {
			if g.Source == scan.SourceDynatraceReaders && strings.Contains(g.Text, name) {
				gaps[name] = true
			}
		}
	}
	if len(gaps) != 3 {
		t.Errorf("header gaps name %v, want the workflows, classic reads and private documents gaps: %+v", gaps, rep.Gaps)
	}
	html, err := os.ReadFile(htmlPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"<h2>Billed usage</h2>", "Attributed against billed", "<h2>Footprint</h2>", "0 writes", "Skipped: Workflows",
		"<h2>Storage, hosts and query spend</h2>", "<code>default_logs</code>", "Log volume by service", "tvt-seed-shop", "Query spend", "28 buckets with no record and no bill"} {
		if !bytes.Contains(html, []byte(want)) {
			t.Errorf("HTML lacks %q", want)
		}
	}
	// tvt why on an unread custom key: its cost, how it was worked out,
	// and the gaps that stand between it and a recommendation.
	out.Reset()
	if err := runWhy(context.Background(), whyOptions{DB: db, Config: cfg, Signal: "tvt.seed.unused.debug_counter"}, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	for _, want := range []string{"dt:metric:tvt.seed.unused.debug_counter", "workflows: skipped", "classic reads", "dynatrace query log"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("why lacks %q:\n%s", want, out.String())
		}
	}
	// And on a built-in key: it says why it costs nothing.
	out.Reset()
	if err := runWhy(context.Background(), whyOptions{DB: db, Config: cfg, Signal: "dt.billing.code_monitoring.usage"}, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "not billed") {
		t.Errorf("why on a built-in key does not say it was not billed:\n%s", out.String())
	}
}
