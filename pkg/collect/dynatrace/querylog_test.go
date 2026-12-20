package dynatrace

import (
	"context"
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
