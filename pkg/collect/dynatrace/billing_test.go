package dynatrace

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// recordedQuery is the query a fixture was captured with.
func recordedQuery(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(fixtures, name))
	if err != nil {
		t.Fatal(err)
	}
	var r struct{ Query string }
	if err := json.Unmarshal(b, &r); err != nil || r.Query == "" {
		t.Fatalf("%s holds no query: %v", name, err)
	}
	return r.Query
}

func TestBillingUsage(t *testing.T) {
	m, c := newMock(t)
	usage, scanned, err := c.BillingUsage(context.Background(), 35)
	if err != nil {
		t.Fatal(err)
	}
	if scanned != 0 {
		t.Errorf("scanned %d bytes: the fixture's read scanned none", scanned)
	}
	// The reader must send the query the fixture answers, word for word.
	if got, want := m.bodies[0]["query"], recordedQuery(t, "query/billing_usage_summary_request.json"); got != want {
		t.Errorf("query sent:\n%s\nrecorded with the fixture:\n%s", got, want)
	}
	if m.contexts[0] != ClientContext {
		t.Errorf("client context = %q", m.contexts[0])
	}
	type row struct {
		capability, bucket, source string
		events, bytes, points      int64
		key, unit                  string
		quantity                   float64
	}
	// Quantities are the account's own usage for the same days
	// (testdata/dynatrace/account/usage.json), summed over both days.
	want := []row{
		{"Log Management & Analytics - Ingest & Process", "default_logs", "", 5, 835610, 0, "LOG_MANAGEMENT_INGEST", "GiB", 0.000732448 + 0.000045775},
		{"Log Management & Analytics - Query", "", "", 2, 5154, 0, "LOG_MANAGEMENT_ANALYZE", "GiB scanned", 0.000004801},
		{"Log Management & Analytics - Retain", "default_logs", "", 22, 40399810, 0, "LOG_MANAGEMENT_RETAIN", "GiB-days", 0.001567719},
		{"Metrics - Ingest & Process", "default_metrics", "other", 5, 0, 7855, "METRICS_INGEST", "data points", 7617 + 238},
	}
	if len(usage) != len(want) {
		t.Fatalf("%d rows, want %d: %+v", len(usage), len(want), usage)
	}
	for i, w := range want {
		u := usage[i]
		if u.Capability != w.capability || u.Bucket != w.bucket || u.MetricSource != w.source || u.Host != "" ||
			u.Events != w.events || u.Bytes != w.bytes || u.DataPoints != w.points || u.GiBHours != 0 {
			t.Errorf("row %d = %+v, want %+v", i, u, w)
		}
		if u.First.IsZero() || u.Last.Before(u.First) {
			t.Errorf("row %d: first %s, last %s", i, u.First, u.Last)
		}
		key, q, unit, ok := u.Quantity()
		if !ok || key != w.key || unit != w.unit || math.Abs(q-w.quantity) > 1e-9 {
			t.Errorf("%s: quantity %v %s as %s (ok %v), want %v %s as %s", u.Capability, q, unit, key, ok, w.quantity, w.unit, w.key)
		}
	}
}

// The billing usage of the tenant with a OneAgent host, as recorded on
// Dec 28, 2026: the Full-Stack row names the host and carries GiB-hours,
// and the capabilities tvt has no unit for are listed and not priced.
func TestBillingUsageOneAgent(t *testing.T) {
	m, c := newMock(t)
	m.oneagent = true
	usage, scanned, err := c.BillingUsage(context.Background(), 35)
	if err != nil {
		t.Fatal(err)
	}
	if scanned != 0 {
		t.Errorf("scanned %d bytes: the fixture's read scanned none", scanned)
	}
	if got, want := m.bodies[0]["query"], recordedQuery(t, "query/oneagent_billing_usage_summary_request.json"); got != want {
		t.Errorf("query sent:\n%s\nrecorded with the fixture:\n%s", got, want)
	}
	type row struct {
		capability, bucket, source, host string
		events, bytes, points            int64
		gibHours                         float64
		priced                           bool
	}
	want := []row{
		{"Events - Ingest & Process", "default_davis_custom_events", "", "", 1, 3388, 0, 0, false},
		{"Events - Query", "default_davis_custom_events", "", "", 3, 16349, 0, 0, false},
		{"Events - Retain", "default_davis_custom_events", "", "", 11, 83616, 0, 0, false},
		{"Full-Stack Monitoring", "", "", "HOST-0000000000000001", 52, 0, 0, 52, false},
		{"Log Management & Analytics - Ingest & Process", "default_logs", "", "", 56, 2170710, 0, 0, true},
		{"Log Management & Analytics - Query", "", "", "", 8, 5668691, 0, 0, true},
		{"Log Management & Analytics - Retain", "default_logs", "", "", 202, 442174105, 0, 0, true},
		{"Metrics - Ingest & Process", "default_metrics", "fullstack", "", 72, 0, 1482, 0, true},
		{"Metrics - Ingest & Process", "default_metrics", "other", "", 7, 0, 7866, 0, true},
		{"Traces - Ingest & Process", "default_spans", "", "", 52, 0, 0, 0, false},
	}
	if len(usage) != len(want) {
		t.Fatalf("%d rows, want %d: %+v", len(usage), len(want), usage)
	}
	for i, w := range want {
		u := usage[i]
		if u.Capability != w.capability || u.Bucket != w.bucket || u.MetricSource != w.source || u.Host != w.host ||
			u.Events != w.events || u.Bytes != w.bytes || u.DataPoints != w.points || u.GiBHours != w.gibHours {
			t.Errorf("row %d = %+v, want %+v", i, u, w)
		}
		if u.First.IsZero() || u.Last.Before(u.First) {
			t.Errorf("row %d: first %s, last %s", i, u.First, u.Last)
		}
		if _, _, _, ok := u.Quantity(); ok != w.priced {
			t.Errorf("%s: priced = %v, want %v", u.Capability, ok, w.priced)
		}
	}
}

func TestBillingUsageUnknownCapability(t *testing.T) {
	u := BilledUsage{Capability: "Full-Stack Monitoring", Events: 4, GiBHours: 64}
	if key, q, _, ok := u.Quantity(); ok {
		t.Errorf("a capability with no recorded billing event was priced as %s, %v", key, q)
	}
}

func TestBillingUsageRefusesBadAnswers(t *testing.T) {
	record := func(fields string) string {
		return `{"state":"SUCCEEDED","result":{"records":[{` + fields + `}],"metadata":{"grail":{"scannedBytes":0,"notifications":[]}}}}`
	}
	ok := `"event.type":"X","events":"1","billed_bytes":1.0,"data_points":0.0,"first":"2026-12-19T22:15:00.000000000Z","last":"2026-12-19T22:15:00.000000000Z"`
	for name, body := range map[string]string{
		"no event type":  record(strings.Replace(ok, `"event.type":"X"`, `"event.type":null`, 1)),
		"no events":      record(strings.Replace(ok, `"events":"1"`, `"events":"0"`, 1)),
		"negative bytes": record(strings.Replace(ok, `"billed_bytes":1.0`, `"billed_bytes":-5.0`, 1)),
		"half a byte":    record(strings.Replace(ok, `"billed_bytes":1.0`, `"billed_bytes":1.5`, 1)),
		"no time":        record(strings.Replace(ok, `"first":"2026-12-19T22:15:00.000000000Z"`, `"first":null`, 1)),
		"partial": `{"state":"SUCCEEDED","result":{"records":[{` + ok + `}],"metadata":{"grail":{"scannedBytes":0,` +
			`"notifications":[{"severity":"WARNING","notificationType":"SCAN_LIMIT_GBYTES","message":"Your result has been limited"}]}}}}`,
	} {
		m, c := newMock(t)
		m.override = map[string]func(http.ResponseWriter, *http.Request){QueryExecutePath: answer(200, body)}
		if got, _, err := c.BillingUsage(context.Background(), 30); err == nil {
			t.Errorf("%s: read as %+v, want an error", name, got)
		}
	}
	_, c := newMock(t)
	if _, _, err := c.BillingUsage(context.Background(), 0); err == nil {
		t.Error("a window of no days was read")
	}
}
