package dynatrace

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

const fixtures = "../../../testdata/dynatrace"

// mock serves the scrubbed tenant fixtures (ADR 0015) on the paths the
// client reads. Any other path, or any content path not listed, is a 404
// and is recorded, so a test can prove what was and was not requested.
type mock struct {
	t   *testing.T
	mu  sync.Mutex
	hit []string
	// override replaces the answer for a path: status and body.
	override map[string]func(w http.ResponseWriter, r *http.Request)
	// bodies are the DQL request bodies received.
	bodies []map[string]any
	// contexts are the dt-client-context values received with queries.
	contexts []string
	// deep is the fixture a query over the logs is answered with. Empty:
	// there is none, as for any query a default scan must not send.
	deep string
	// spans is the fixture a query over the spans is answered with.
	// Empty: there is none.
	spans string
	// oneagent answers the billing reads as the tenant did on Dec 28,
	// 2026, with one OneAgent host in Full-Stack mode (S26). Unset, they
	// are answered as on Dec 20 to 24, with no host.
	oneagent bool
}

func (m *mock) file(w http.ResponseWriter, name string) {
	b, err := os.ReadFile(filepath.Join(fixtures, name))
	if err != nil {
		m.t.Errorf("fixture %s: %v", name, err)
		http.Error(w, "no fixture", 500)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(b)
}

func (m *mock) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	m.hit = append(m.hit, r.Method+" "+r.URL.Path)
	h := m.override[r.URL.Path]
	m.mu.Unlock()
	if h != nil {
		h(w, r)
		return
	}
	switch {
	case r.URL.Path == QueryExecutePath:
		var body map[string]any
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &body); err != nil {
			http.Error(w, "bad body", 400)
			return
		}
		m.mu.Lock()
		m.bodies = append(m.bodies, body)
		m.contexts = append(m.contexts, r.Header.Get(ClientContextHeader))
		m.mu.Unlock()
		q, _ := body["query"].(string)
		if strings.HasPrefix(q, "fetch logs,") && m.deep != "" {
			m.file(w, m.deep)
			return
		}
		if strings.HasPrefix(q, "fetch spans,") && m.spans != "" {
			m.file(w, m.spans)
			return
		}
		if strings.HasPrefix(q, "fetch dt.system.events") && strings.Contains(q, `event.type == "Full-Stack Monitoring" | dedup event.id | summarize`) {
			// The Full-Stack billing events per host. A tenant with no
			// host is never asked: no such answer was recorded.
			if m.oneagent {
				m.file(w, "query/oneagent_host_billing_events_result.json")
				return
			}
			http.Error(w, `{"error":{"code":400,"message":"no fixture for this query"}}`, 400)
			return
		}
		if strings.HasPrefix(q, "fetch dt.system.events") && strings.Contains(q, `event.kind == "BILLING_USAGE_EVENT" | dedup event.id | summarize`) {
			if m.oneagent {
				m.file(w, "query/oneagent_billing_usage_summary_result.json")
				return
			}
			m.file(w, "query/billing_usage_summary_result.json")
			return
		}
		if strings.HasPrefix(q, "fetch dt.system.events") && strings.Contains(q, "isNotNull(query_id)") {
			m.file(w, "query/query_spend_summary_result.json")
			return
		}
		if strings.HasPrefix(q, "timeseries records = sum(dt.log.status_per_entity_count)") {
			m.file(w, "query/log_records_by_service_result.json")
			return
		}
		if strings.HasPrefix(q, "timeseries {full_stack = sum(dt.billing.full_stack_monitoring.usage)") {
			if m.oneagent {
				m.file(w, "query/oneagent_host_billing_result.json")
				return
			}
			m.file(w, "query/host_billing_result.json")
			return
		}
		if strings.HasPrefix(q, "fetch dt.system.events") {
			m.file(w, "query/query_log_summary_result.json")
			return
		}
		if strings.HasPrefix(q, "timeseries {p0 = sum(") {
			m.file(w, "query/metric_data_points_result.json")
			return
		}
		if strings.HasPrefix(q, "metrics ") {
			m.file(w, "query/metric_series_result.json")
			return
		}
		http.Error(w, `{"error":{"code":400,"message":"no fixture for this query"}}`, 400)
	case r.URL.Path == settingsObjectsPath && r.URL.Query().Get("schemaIds") == anomalyDetectorsSchema:
		m.file(w, "platform/settings_builtin_davis_anomaly-detectors.json")
	case r.URL.Path == settingsObjectsPath && r.URL.Query().Get("schemaIds") == metricEventsSchema:
		m.file(w, "platform/settings_builtin_anomaly-detection_metric-events.json")
	case r.URL.Path == bucketDefinitionsPath:
		m.file(w, "platform/bucket_definitions.json")
	case strings.HasPrefix(r.URL.Path, settingsSchemasPath):
		m.file(w, "platform/schema_"+strings.NewReplacer(":", "_", ".", "_").Replace(strings.TrimPrefix(r.URL.Path, settingsSchemasPath))+".json")
	case r.URL.Path == workflowsPath:
		// As recorded: the trial's token may not list workflows.
		w.WriteHeader(403)
		m.file(w, "platform/workflows.json")
	case r.URL.Path == slosPath:
		m.file(w, "platform/slos.json")
	case r.URL.Path == documentsPath:
		m.file(w, "platform/documents.json")
	case r.URL.Path == documentsPath+"/00000000-0000-4000-8000-000000000002/content":
		m.file(w, "platform/document_1_content.json")
	case r.URL.Path == documentsPath+"/00000000-0000-4000-8000-000000000003/content":
		m.file(w, "platform/document_2_content.json")
	default:
		http.Error(w, `{"error":{"code":404,"message":"not found"}}`, 404)
	}
}

func newMock(t *testing.T) (*mock, *Client) {
	t.Helper()
	m := &mock{t: t, override: map[string]func(http.ResponseWriter, *http.Request){}}
	srv := httptest.NewTLSServer(m)
	t.Cleanup(srv.Close)
	return m, testClient(t, srv)
}

func answer(status int, body string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		io.WriteString(w, body)
	}
}

func TestMetricInventory(t *testing.T) {
	m, c := newMock(t)
	got, scanned, err := c.MetricInventory(context.Background(), 7)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 52 {
		t.Fatalf("got %d metric keys, want the fixture's 52", len(got))
	}
	if scanned != 0 {
		t.Errorf("scanned %d bytes, the fixture scanned 0", scanned)
	}
	want := map[string]int64{
		"tvt.seed.checkout.cart_value":      20,
		"tvt.seed.checkout.errors":          3,
		"tvt.seed.checkout.requests":        3,
		"tvt.seed.classic_only.queue_depth": 3,
		"tvt.seed.notebook_only.latency_ms": 3,
		"tvt.seed.queried_only.cache_hits":  3,
		"tvt.seed.unused.debug_counter":     200,
		"tvt.seed.unused.legacy_gauge":      3,
	}
	seen := map[string]int64{}
	for i, s := range got {
		if i > 0 && got[i-1].Key >= s.Key {
			t.Errorf("not sorted: %s before %s", got[i-1].Key, s.Key)
		}
		seen[s.Key] = s.Series
	}
	for k, n := range want {
		if seen[k] != n {
			t.Errorf("%s: %d series, want %d", k, seen[k], n)
		}
	}
	if len(m.bodies) != 1 {
		t.Fatalf("sent %d queries, want 1", len(m.bodies))
	}
	b := m.bodies[0]
	if b["defaultScanLimitGbytes"] != float64(InventoryLimits.ScanGiB) || b["maxResultRecords"] != float64(InventoryLimits.Records) {
		t.Errorf("query sent without its limits: %v", b)
	}
	if q, _ := b["query"].(string); !strings.Contains(q, "now()-7d") {
		t.Errorf("query does not carry the window: %q", q)
	}
	if m.contexts[0] != ClientContext {
		t.Errorf("%s = %q, want %q so tvt's own queries can be dropped", ClientContextHeader, m.contexts[0], ClientContext)
	}
	if _, _, err := c.MetricInventory(context.Background(), 0); err == nil {
		t.Error("a zero-day window was accepted")
	}
}

// Every way an answer can be less than whole is an error, never a short
// list.
func TestQueryRefusesPartialAnswers(t *testing.T) {
	ok := Limits{ScanGiB: 1, Records: 10}
	for _, tc := range []struct {
		name, body string
		status     int
		want       string
	}{
		{"failed", `{"state":"FAILED"}`, 200, "did not succeed"},
		{"cancelled", `{"state":"CANCELLED"}`, 200, "did not succeed"},
		{"no result", `{"state":"SUCCEEDED"}`, 200, "did not succeed"},
		{"scan limit notification", `{"state":"SUCCEEDED","result":{"records":[{"a":"1"}],"metadata":{"grail":{"notifications":[{"severity":"WARNING","notificationType":"SCAN_LIMIT_GBYTES","message":"scan limit reached"}]}}}}`, 200, "not complete"},
		{"sampled", `{"state":"SUCCEEDED","result":{"records":[],"metadata":{"grail":{"sampled":true}}}}`, 200, "sampled"},
		{"record limit reached", `{"state":"SUCCEEDED","result":{"records":[{},{},{},{},{},{},{},{},{},{}],"metadata":{"grail":{}}}}`, 200, "cut short"},
		{"forbidden", `{"error":{"code":403,"message":"missing scope storage:metrics:read"}}`, 403, "storage:metrics:read"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, c := newMock(t)
			m.override[QueryExecutePath] = answer(tc.status, tc.body)
			res, err := c.Query(context.Background(), "metrics | limit 5", ok)
			if err == nil || res != nil {
				t.Fatalf("got %v, %v: want an error and no result", res, err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not say %q", err, tc.want)
			}
		})
	}
	_, c := newMock(t)
	for _, lim := range []Limits{{}, {ScanGiB: 1}, {Records: 10}} {
		if _, err := c.Query(context.Background(), "metrics", lim); err == nil {
			t.Errorf("limits %+v were accepted", lim)
		}
	}
}

func TestQueryPolls(t *testing.T) {
	old := pollWait
	pollWait = time.Millisecond
	defer func() { pollWait = old }()
	m, c := newMock(t)
	polls := 0
	m.override[QueryExecutePath] = answer(200, `{"state":"RUNNING","requestToken":"tok-1"}`)
	m.override[QueryPollPath] = func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Query().Get("request-token") != "tok-1" {
			t.Errorf("poll was %s with token %q", r.Method, r.URL.Query().Get("request-token"))
		}
		polls++
		if polls < 3 {
			io.WriteString(w, `{"state":"RUNNING"}`)
			return
		}
		io.WriteString(w, `{"state":"SUCCEEDED","result":{"records":[{"metric.key":"a","series":"2"}],"metadata":{"grail":{"scannedBytes":7,"queryId":"q1"}}}}`)
	}
	res, err := c.Query(context.Background(), "metrics", Limits{ScanGiB: 1, Records: 10})
	if err != nil {
		t.Fatal(err)
	}
	if polls != 3 || len(res.Records) != 1 || res.ScannedBytes != 7 || res.QueryID != "q1" {
		t.Errorf("polls=%d result=%+v", polls, res)
	}

	m.override[QueryExecutePath] = answer(200, `{"state":"RUNNING"}`)
	if _, err := c.Query(context.Background(), "metrics", Limits{ScanGiB: 1, Records: 10}); err == nil {
		t.Error("a running query with no request token was accepted")
	}
}

func TestAnomalyDetectors(t *testing.T) {
	_, c := newMock(t)
	got, err := c.AnomalyDetectors(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d detectors, want 1", len(got))
	}
	d := got[0]
	if d.Kind != KindAnomalyDetector || d.Name != "tvt seed: checkout errors high" || d.Disabled || d.ID == "" ||
		!reflect.DeepEqual(d.Queries, []string{"timeseries sum(tvt.seed.checkout.errors), by: {region}"}) {
		t.Errorf("detector = %+v", d)
	}
}

func TestAnomalyDetectorUnknownShape(t *testing.T) {
	m, c := newMock(t)
	m.override[settingsObjectsPath] = answer(200, `{"items":[{"objectId":"x","value":{"enabled":true,"title":"new kind","analyzer":{"input":[{"key":"threshold","value":"1"}]}}}],"totalCount":1}`)
	if _, err := c.AnomalyDetectors(context.Background()); err == nil || !strings.Contains(err.Error(), "new kind") {
		t.Errorf("a detector with no query must fail the read by name, got %v", err)
	}
	m.override[settingsObjectsPath] = answer(403, `{"error":{"code":403,"message":"missing scope settings:objects:read"}}`)
	if _, err := c.AnomalyDetectors(context.Background()); !Forbidden(err) {
		t.Errorf("a 403 must be a Forbidden error, got %v", err)
	}
}

func TestSLOs(t *testing.T) {
	m, c := newMock(t)
	got, err := c.SLOs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Kind != KindSLO || got[0].Name != "tvt seed checkout success" ||
		len(got[0].Queries) != 1 || !strings.Contains(got[0].Queries[0], "tvt.seed.checkout.requests") {
		t.Fatalf("SLOs = %+v", got)
	}
	m.override[slosPath] = answer(200, `{"slos":[{"id":"a","name":"n","customSli":{"indicator":"timeseries sum(x)"}}],"totalCount":2}`)
	if _, err := c.SLOs(context.Background()); err == nil || !strings.Contains(err.Error(), "1 of 2") {
		t.Errorf("a short list must fail, got %v", err)
	}
	m.override[slosPath] = answer(200, `{"slos":[{"id":"a","name":"odd"}],"totalCount":1}`)
	if _, err := c.SLOs(context.Background()); err == nil || !strings.Contains(err.Error(), "odd") {
		t.Errorf("an SLO with no indicator must fail by name, got %v", err)
	}
}

func TestPlatformListPages(t *testing.T) {
	m, c := newMock(t)
	m.override[slosPath] = func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get(platformPageKeyParam) {
		case "":
			io.WriteString(w, `{"slos":[{"id":"a","name":"A","customSli":{"indicator":"timeseries sum(x)"}}],"totalCount":2,"nextPageKey":"k2"}`)
		case "k2":
			if r.URL.Query().Get(platformPageSizeParam) != "" {
				t.Error("the page size was sent next to a page key")
			}
			io.WriteString(w, `{"slos":[{"id":"b","name":"B","customSli":{"indicator":"timeseries sum(y)"}}],"totalCount":2,"nextPageKey":null}`)
		default:
			http.Error(w, "bad key", 400)
		}
	}
	got, err := c.SLOs(context.Background())
	if err != nil || len(got) != 2 || got[0].Name != "A" || got[1].Name != "B" {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestDocuments(t *testing.T) {
	m, c := newMock(t)
	got, gaps, err := c.Documents(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(gaps) != 0 {
		t.Errorf("gaps = %+v, want none", gaps)
	}
	var own, ready []Reader
	for _, r := range got {
		if r.ReadyMade {
			ready = append(ready, r)
		} else {
			own = append(own, r)
		}
	}
	if len(own) != 2 || len(ready) != 4 {
		t.Fatalf("own=%d ready-made=%d, want 2 and 4", len(own), len(ready))
	}
	for _, r := range ready {
		if r.OriginApp == "" || len(r.Queries) != 0 {
			t.Errorf("ready-made %q: app=%q queries=%d", r.Name, r.OriginApp, len(r.Queries))
		}
	}
	wantQ := map[string][]string{
		"tvt seed dashboard": {
			"timeseries sum(tvt.seed.checkout.requests), by: {region}",
			"timeseries avg(tvt.seed.checkout.cart_value), by: {region}",
		},
		"tvt seed notebook": {"timeseries avg(tvt.seed.notebook_only.latency_ms), by: {region}"},
	}
	for _, r := range own {
		if !reflect.DeepEqual(r.Queries, wantQ[r.Name]) {
			t.Errorf("%s queries = %q", r.Name, r.Queries)
		}
	}
	// Only the two own documents' contents were fetched.
	n := 0
	for _, h := range m.hit {
		if strings.HasSuffix(h, "/content") {
			n++
		}
	}
	if n != 2 {
		t.Errorf("fetched %d contents, want 2: ready-made documents are not read", n)
	}
}

func TestDocumentGaps(t *testing.T) {
	m, c := newMock(t)
	dash := documentsPath + "/00000000-0000-4000-8000-000000000002/content"
	note := documentsPath + "/00000000-0000-4000-8000-000000000003/content"
	m.override[dash] = answer(403, `{"error":{"code":403,"message":"no access"}}`)
	m.override[note] = answer(200, `{"version":"99","cells":[]}`)
	got, gaps, err := c.Documents(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(gaps) != 2 {
		t.Fatalf("gaps = %+v, want one per unreadable document", gaps)
	}
	for _, g := range gaps {
		if !strings.Contains(g.Source, "tvt seed") || g.Reason == "" {
			t.Errorf("gap %+v does not name its document and reason", g)
		}
	}
	for _, r := range got {
		if !r.ReadyMade && len(r.Queries) != 0 {
			t.Errorf("%s has queries though its content was unreadable", r.Name)
		}
	}
	// A server error is not a gap: the scan fails.
	m.override[dash] = answer(500, `oops`)
	if _, _, err := c.Documents(context.Background()); err == nil {
		t.Error("a 500 on a document's content was swallowed")
	}
	// Nor is a list that cannot be read.
	m.override[documentsPath] = answer(403, `{"error":{"code":403,"message":"missing scope document:documents:read"}}`)
	if _, _, err := c.Documents(context.Background()); !Forbidden(err) {
		t.Errorf("a 403 on the list must be a Forbidden error, got %v", err)
	}
}

// The seed's ground truth (tvt-lab dynatrace/ground-truth.yaml): which
// declared reader keeps which metric on the fixture tenant.
func TestMetricRefsMatchGroundTruth(t *testing.T) {
	_, c := newMock(t)
	ctx := context.Background()
	det, err := c.AnomalyDetectors(ctx)
	if err != nil {
		t.Fatal(err)
	}
	slos, err := c.SLOs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	docs, gaps, err := c.Documents(ctx)
	if err != nil || len(gaps) != 0 {
		t.Fatal(err, gaps)
	}
	refs, unread := MetricRefs(append(append(det, slos...), docs...))
	if len(unread) != 0 {
		t.Fatalf("unread queries: %+v", unread)
	}
	got := map[string][]string{}
	for _, r := range refs {
		if r.Assumed {
			t.Errorf("%s by %s: assumed, though the seed queries are plain", r.Metric, r.Kind)
		}
		got[r.Metric] = append(got[r.Metric], r.Kind)
	}
	want := map[string][]string{
		"tvt.seed.checkout.requests":        {KindDashboard, KindSLO},
		"tvt.seed.checkout.errors":          {KindAnomalyDetector, KindSLO},
		"tvt.seed.checkout.cart_value":      {KindDashboard},
		"tvt.seed.notebook_only.latency_ms": {KindNotebook},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("declared readers = %v\nwant %v", got, want)
	}
	// The metrics with no declared reader, straight from the inventory.
	inv, _, err := c.MetricInventory(ctx, 7)
	if err != nil {
		t.Fatal(err)
	}
	var none []string
	for _, s := range inv {
		if strings.HasPrefix(s.Key, "tvt.seed.") && got[s.Key] == nil {
			none = append(none, s.Key)
		}
	}
	wantNone := []string{"tvt.seed.classic_only.queue_depth", "tvt.seed.probe", "tvt.seed.queried_only.cache_hits",
		"tvt.seed.unused.debug_counter", "tvt.seed.unused.legacy_gauge"}
	if !reflect.DeepEqual(none, wantNone) {
		t.Errorf("no declared reader: %v\nwant %v", none, wantNone)
	}
	// build is read by nobody: every reader of cart_value groups by region.
	for _, r := range refs {
		if r.Metric == "tvt.seed.checkout.cart_value" && (r.AllDims || !reflect.DeepEqual(r.By, []string{"region"})) {
			t.Errorf("cart_value ref = %+v, want by region only", r)
		}
	}
}

func TestMetricRefsUnreadableQuery(t *testing.T) {
	refs, unread := MetricRefs([]Reader{
		{Kind: KindDashboard, Name: "broken", Queries: []string{`timeseries sum(a.b), by: {"unterminated`}},
		{Kind: KindDashboard, Name: "shipped", ReadyMade: true, Queries: []string{"timeseries sum(c.d)"}},
	})
	if len(unread) != 1 || !strings.Contains(unread[0].Source, "broken") {
		t.Errorf("unread = %+v, want the broken dashboard", unread)
	}
	for _, r := range refs {
		if r.Metric == "c.d" {
			t.Error("a ready-made document kept a metric")
		}
		if r.Metric == "a.b" && (!r.Assumed || !r.AllDims) {
			t.Errorf("a metric from an unreadable query must be assumed read in full: %+v", r)
		}
	}
}

// Grail answers the metrics command for the last 10 days only. A scan's
// 30-day window must not be sent as the inventory's timeframe, and a
// refusal must carry Grail's sentence, not only its code.
func TestMetricInventoryWindow(t *testing.T) {
	m, c := newMock(t)
	if _, _, err := c.MetricInventory(context.Background(), 30); err != nil {
		t.Fatal(err)
	}
	if q, _ := m.bodies[0]["query"].(string); !strings.HasPrefix(q, "metrics from: now()-9d ") {
		t.Errorf("a 30-day window was sent as %q", q)
	}
	if InventoryDays(3) != 3 || InventoryDays(30) != MaxInventoryDays {
		t.Errorf("InventoryDays: 3 -> %d, 30 -> %d", InventoryDays(3), InventoryDays(30))
	}
	m.override[QueryExecutePath] = answer(400, `{"error":{"code":400,"message":"INVALID_METRICS_TIMEFRAME","details":{"errorMessage":"only last 10 days data is allowed."}}}`)
	_, _, err := c.MetricInventory(context.Background(), 7)
	if err == nil || !strings.Contains(err.Error(), "INVALID_METRICS_TIMEFRAME: only last 10 days data is allowed.") {
		t.Errorf("err = %v, want the code and the sentence", err)
	}
}
