package dynatrace

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestQueryLog(t *testing.T) {
	m, c := newMock(t)
	got, scanned, err := c.QueryLog(context.Background(), 7)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 21 || scanned != 0 {
		t.Fatalf("got %d logged queries and %d bytes scanned, want the fixture's 21 and 0", len(got), scanned)
	}
	classes := map[string]int{}
	for i, l := range got {
		classes[l.Class]++
		if i > 0 && got[i-1].Query > l.Query {
			t.Errorf("not sorted by query text at %d", i)
		}
		if l.Runs < 1 || l.First.IsZero() || l.Last.Before(l.First) || l.First.Location() != time.UTC {
			t.Errorf("record %d: runs=%d first=%v last=%v", i, l.Runs, l.First, l.Last)
		}
	}
	if classes[ClassOwn] != 5 || classes[ClassSystem] != 6 || classes[ClassApp] != 1 || classes[ClassAPI] != 9 {
		t.Errorf("classes = %v", classes)
	}
	b := m.bodies[0]
	q, _ := b["query"].(string)
	for _, want := range []string{"now()-7d", "scanLimitGBytes: 1", `"tvt"`, "countDistinct(user)"} {
		if !strings.Contains(q, want) {
			t.Errorf("query lacks %s: %s", want, q)
		}
	}
	// The read asks for counts, never for who ran a query.
	for _, bad := range []string{"user.email", "by: {user", ", user,", ", user}"} {
		if strings.Contains(q, bad) {
			t.Errorf("query groups by or returns a user: %s", q)
		}
	}
	if b["defaultScanLimitGbytes"] != float64(1) || b["maxResultRecords"] != float64(QueryLogLimits.Records) {
		t.Errorf("limits not sent: %v", b)
	}
	if _, _, err := c.QueryLog(context.Background(), 0); err == nil {
		t.Error("a zero-day window was accepted")
	}
}

// The seed's ground truth for the query log: which metrics were read ad
// hoc, which only by the alert's own evaluation, and that tvt's own
// queries count for nothing.
func TestObservedReadsMatchGroundTruth(t *testing.T) {
	_, c := newMock(t)
	logged, _, err := c.QueryLog(context.Background(), 7)
	if err != nil {
		t.Fatal(err)
	}
	o := ObservedReads(logged)
	got := map[string][]string{}
	for _, r := range o.Metrics {
		if r.Class == ClassOwn {
			t.Fatalf("an own read was kept: %+v", r)
		}
		if strings.HasPrefix(r.Metric, "tvt.seed.") {
			got[r.Metric] = append(got[r.Metric], r.Class)
		}
	}
	want := map[string]string{
		"tvt.seed.checkout.cart_value":     ClassAPI,
		"tvt.seed.checkout.requests":       ClassAPI,
		"tvt.seed.queried_only.cache_hits": ClassAPI,
		"tvt.seed.probe":                   ClassAPI,
		// Read only by the anomaly detector's evaluation: not a person.
		"tvt.seed.checkout.errors": ClassSystem,
	}
	if len(got) != len(want) {
		t.Errorf("seed metrics read = %v, want %v", got, want)
	}
	for k, class := range want {
		if len(got[k]) != 1 || got[k][0] != class {
			t.Errorf("%s read by %v, want [%s]", k, got[k], class)
		}
	}
	// Never queried by anyone.
	for _, k := range []string{"tvt.seed.unused.legacy_gauge", "tvt.seed.unused.debug_counter",
		"tvt.seed.notebook_only.latency_ms", "tvt.seed.classic_only.queue_depth"} {
		if got[k] != nil {
			t.Errorf("%s shows a read: %v", k, got[k])
		}
	}
	for _, r := range o.Metrics {
		switch r.Metric {
		case "tvt.seed.checkout.errors":
			if r.Runs != 87 {
				t.Errorf("detector evaluations = %d, want 87", r.Runs)
			}
		case "tvt.seed.checkout.cart_value":
			// Logged twice (with and without a table): two runs, by region.
			if r.Runs != 2 || len(r.By) != 1 || r.By[0] != "region" || r.AllDims {
				t.Errorf("cart_value read = %+v", r)
			}
		}
	}
	if o.OwnRuns != 11 {
		t.Errorf("own runs dropped = %d, want 11", o.OwnRuns)
	}
	// tvt's own metric inventory query must not make the metrics table,
	// or any metric, look read. The person-sent "metrics | filter" does.
	var metricsTable []string
	for _, tr := range o.Tables {
		if tr.Table == "metrics" {
			metricsTable = append(metricsTable, tr.Class)
		}
	}
	if len(metricsTable) != 1 || metricsTable[0] != ClassAPI {
		t.Errorf("metrics table read by %v, want [api] only", metricsTable)
	}
}

func TestObservedReadsGaps(t *testing.T) {
	now := time.Date(2026, 12, 19, 22, 0, 0, 0, time.UTC)
	o := ObservedReads([]LoggedQuery{
		{Query: "", Class: ClassAPI, Runs: 3, First: now, Last: now},
		{Query: "", Class: ClassOwn, Runs: 2, First: now, Last: now},
		{Query: `timeseries sum(a.b), by: {"unterminated`, Class: ClassApp, Runs: 4, First: now, Last: now},
		{Query: "timeseries sum(a.b), by: {host}", Class: ClassApp, Runs: 1, First: now.Add(-time.Hour), Last: now.Add(time.Hour)},
		{Query: "fetch logs | filter loglevel == \"*\"", Class: ClassApp, Runs: 5, First: now, Last: now},
	})
	if len(o.Gaps) != 2 {
		t.Fatalf("gaps = %+v, want one for no text and one for unread", o.Gaps)
	}
	if !strings.Contains(o.Gaps[0].Reason, "3 query run(s)") || !strings.Contains(o.Gaps[1].Reason, "4 query run(s)") {
		t.Errorf("gap counts wrong (own queries with no text are not a gap): %+v", o.Gaps)
	}
	if o.OwnRuns != 2 {
		t.Errorf("own runs = %d", o.OwnRuns)
	}
	if len(o.Metrics) != 1 {
		t.Fatalf("metrics = %+v", o.Metrics)
	}
	r := o.Metrics[0]
	if r.Metric != "a.b" || r.Runs != 5 || !r.Assumed || !r.AllDims ||
		!r.First.Equal(now.Add(-time.Hour)) || !r.Last.Equal(now.Add(time.Hour)) {
		t.Errorf("a.b read = %+v: an unreadable query must make it assumed, read in full", r)
	}
	if len(o.Tables) != 1 || o.Tables[0].Table != "logs" || o.Tables[0].Runs != 5 {
		t.Errorf("tables = %+v", o.Tables)
	}
}

// A dashboard someone opened: the Dashboards app ran its tiles' queries,
// and the event names the dashboard in client.source (a real capture,
// Dec 20). It has a client.source like a system query does, but it is a
// person looking: an app read, and a view of that dashboard.
func TestQueryLogDashboardViews(t *testing.T) {
	m, c := newMock(t)
	m.override[QueryExecutePath] = func(w http.ResponseWriter, r *http.Request) {
		m.file(w, "query/query_log_summary_apps_result.json")
	}
	logged, _, err := c.QueryLog(context.Background(), 7)
	if err != nil {
		t.Fatal(err)
	}
	if len(logged) != 3 {
		t.Fatalf("%d logged queries, want the fixture's 3", len(logged))
	}
	const dash = "00000000-0000-4000-8000-000000000002" // the seed dashboard in platform/documents.json
	var fromDash int
	for _, l := range logged {
		if l.Class != ClassApp {
			t.Errorf("%q from %s is %s, want app", l.Query, l.App, l.Class)
		}
		if l.Dashboard != "" {
			fromDash++
			if l.Dashboard != dash || l.App != "dynatrace.dashboards" {
				t.Errorf("dashboard = %q from %s", l.Dashboard, l.App)
			}
		}
	}
	if fromDash != 2 {
		t.Errorf("%d queries from the dashboard, want its 2 tiles", fromDash)
	}
	o := ObservedReads(logged)
	if len(o.Views) != 1 || o.Views[0].ID != dash || o.Views[0].Runs != 2 || o.Views[0].Last.Before(o.Views[0].First) || o.Views[0].First.IsZero() {
		t.Errorf("views = %+v, want one view of the seed dashboard with 2 tile runs", o.Views)
	}
	got := map[string]string{}
	for _, r := range o.Metrics {
		got[r.Metric] = r.Class
	}
	if len(got) != 2 || got["tvt.seed.checkout.cart_value"] != ClassApp || got["tvt.seed.checkout.requests"] != ClassApp {
		t.Errorf("metric reads = %v, want the two tiles' metrics as app reads", got)
	}
}

func TestDashboardID(t *testing.T) {
	for _, tc := range []struct{ app, source, want string }{
		{"dynatrace.dashboards", "https://x--abc12345.apps.dynatrace.com/ui/dashboard/11111111-2222-4333-8444-555555555555", "11111111-2222-4333-8444-555555555555"},
		{"dynatrace.notebooks", "https://x--abc12345.apps.dynatrace.com/ui/dashboard/11111111", ""},
		{"dynatrace.dashboards", "https://x--abc12345.apps.dynatrace.com/ui/dashboard/", ""},
		{"dynatrace.dashboards", "https://x--abc12345.apps.dynatrace.com/ui/dashboard/1/edit", ""},
		{"dynatrace.dashboards", "", ""},
		{"dynatrace.dashboards", "dt.statistics.ui.anomaly_detection.StaticThresholdAnomalyDetectionAnalyzer", ""},
	} {
		if got := dashboardID(tc.app, tc.source); got != tc.want {
			t.Errorf("dashboardID(%q, %q) = %q, want %q", tc.app, tc.source, got, tc.want)
		}
	}
}

func TestUsage(t *testing.T) {
	// No dashboard opened: every asset is a gap, none gets a row.
	_, c := newMock(t)
	res, err := c.Usage(context.Background(), 30)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Usage) != 0 || len(res.Gaps) != 4 || res.Detectors != 1 || res.SLOs != 1 || res.Dashboards != 1 || res.Notebooks != 1 {
		t.Errorf("no view logged: %+v", res)
	}
	if res.LogFrom.IsZero() {
		t.Error("no start of the query log")
	}

	// The seed dashboard opened once (the Dec 20 capture).
	m, c := newMock(t)
	m.override[QueryExecutePath] = func(w http.ResponseWriter, r *http.Request) {
		m.file(w, "query/query_log_summary_apps_result.json")
	}
	res, err = c.Usage(context.Background(), 30)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Usage) != 1 || len(res.Gaps) != 3 {
		t.Fatalf("usage = %+v, gaps = %+v", res.Usage, res.Gaps)
	}
	u := res.Usage[0]
	if u.Kind != KindDashboard || u.ID != "00000000-0000-4000-8000-000000000002" || u.Source != SourceQueryLogView ||
		u.LastUsed.Format("2006-01-02") != "2026-12-20" || u.Name != "tvt seed dashboard" {
		t.Errorf("usage row = %+v", u)
	}
	for _, g := range res.Gaps {
		if g.Kind == KindDashboard || g.Reason == "" {
			t.Errorf("gap = %+v", g)
		}
	}
	for _, h := range m.hit {
		if !strings.HasPrefix(h, "GET ") && h != "POST "+QueryExecutePath {
			t.Errorf("usage sent %s", h)
		}
	}
}
