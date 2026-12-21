package report

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/opsmastery/tvt/pkg/graph"
)

func TestBillingAndFootprint(t *testing.T) {
	at := time.Date(2026, 12, 20, 15, 0, 0, 0, time.UTC)
	usage := []graph.BilledUsage{
		{Capability: "Log Retain", Key: "LOG_MANAGEMENT_RETAIN", Bucket: "default_logs", Events: 22, Quantity: 0.0015, Unit: "GiB-days", First: at, Last: at, Cost: 0.000001, Method: "22 events summed"},
		{Capability: "Metrics Ingest", Key: "METRICS_INGEST", Bucket: "default_metrics", MetricSource: "other", Events: 5, Quantity: 7855, Unit: "data points", First: at, Last: at, Cost: 0.0117825, Method: "5 events summed"},
		{Capability: "Full-Stack <Monitoring>", Host: "HOST-1", Events: 4, First: at, Last: at, Method: "not priced"},
	}
	recs := []graph.Reconciliation{
		{Capability: "Log Retain", Unit: "GiB-days", Days: 9, Billed: 0.0015, Unattributed: 0.0015, Tolerance: 0.05, Note: "nothing attributed"},
		{Capability: "Metrics Ingest", Unit: "data points", Days: 9, Billed: 7855, Attributed: 8093, Unattributed: -238, Tolerance: 0.05, Within: true, Note: "custom keys match"},
	}
	b := billing(usage, recs)
	if b.Note != BillingEstimate || len(b.Usage) != 3 || b.Usage[0].Capability != "Metrics Ingest" || !b.Usage[0].Priced || b.Usage[2].Priced {
		t.Errorf("usage = %+v", b)
	}
	if got := b.Cost; got < 0.0117834 || got > 0.0117836 {
		t.Errorf("cost = %v", got)
	}
	if b.Unreconciled != 1 || b.Reconciliation[0].Share != 1 || b.Reconciliation[1].Share < 0.0302 || b.Reconciliation[1].Share > 0.0304 {
		t.Errorf("reconciliation = %+v", b.Reconciliation)
	}
	if e := billing(nil, nil); e.Note != "" || e.Usage == nil || e.Reconciliation == nil {
		t.Errorf("empty billing = %+v", e)
	}

	fp := footprint([]graph.Footprint{
		{API: "Documents", Requests: 4},
		{API: "Grail query", Requests: 15, ScannedBytes: 2048, LimitBytes: 1 << 30, Cost: 0.0000000067},
		{API: "Workflows", Requests: 1, Skipped: "skipped: the token may not list them (HTTP 403: Forbidden)"},
	})
	if fp.Requests != 20 || fp.Writes != 0 || fp.ScannedBytes != 2048 || fp.LimitBytes != 1<<30 || len(fp.APIs) != 3 || len(fp.Skipped) != 1 || fp.Skipped[0].Source != "Workflows" {
		t.Errorf("footprint = %+v", fp)
	}
	if footprint(nil) != nil {
		t.Error("a scan that counted no request has a footprint")
	}

	var out bytes.Buffer
	r := Report{Version: Version, Scan: Scan{ID: 1, Currency: "USD"}, Billing: b, Footprint: fp,
		Recommendations: []Recommendation{}, Confirm: []Confirm{}, Sources: []Source{}, Gaps: []Gap{}}
	if err := RenderHTML(&out, r); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, want := range []string{
		"<h2>Billed usage</h2>", "not the invoice", "7855 data points", "0.01 USD", "0.000001 USD", "not priced", "Full-Stack &lt;Monitoring&gt;",
		"<strong>Outside 5%</strong>", "Within 5%", "-238",
		"<h2>Footprint</h2>", "This scan sent 20 requests and 0 writes", "Grail query 15", "Skipped: Workflows (skipped: the token may not list them (HTTP 403: Forbidden))",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("HTML lacks %q", want)
		}
	}
	// A scan of another backend shows neither section.
	out.Reset()
	if err := RenderHTML(&out, Report{Version: Version, Billing: billing(nil, nil), Recommendations: []Recommendation{}, Confirm: []Confirm{}, Sources: []Source{}, Gaps: []Gap{}}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "Billed usage") || strings.Contains(out.String(), "<h2>Footprint</h2>") {
		t.Error("a report with no billing or footprint shows the sections")
	}
}
