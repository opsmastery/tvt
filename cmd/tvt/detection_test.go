package main

import (
	"context"
	"testing"
	"time"

	"github.com/opsmastery/tvt/pkg/report"
	"github.com/prometheus/common/model"
)

// TestDetectionDelayLab (S13 item 1): every alert's worst-case
// time to page in the rule-efficiency state, with the parts that make it
// up, worked out by hand from the lab's rule files (shop job scraped every
// 10s, Alertmanager's default 30s group_wait).
func TestDetectionDelayLab(t *testing.T) {
	bm, dirs := loadBenchmark(t)
	for _, st := range bm.States {
		if st.Name != "rule-efficiency" {
			continue
		}
		in, _, err := loadReport(context.Background(), benchDB(t, st, dirs[st.Name]))
		if err != nil {
			t.Fatal(err)
		}
		type delay struct {
			page    string
			atLeast bool
			terms   string
		}
		want := map[string]delay{
			"ShopHighErrorRate":        {"11m10s", false, "10s scrape + 5m range + 30s interval + 5m for + 30s group_wait"},
			"ShopErrorRateHigh":        {"11m10s", false, "10s scrape + 5m range + 30s interval + 5m for + 30s group_wait"},
			"ShopPaymentQueueSpike":    {"45s", false, "10s scrape + 0 range + 5s interval + 0 for + 30s group_wait"},
			"ShopPaymentQueueBacklog":  {"6m10s", false, "10s scrape + 0 range + 30s interval + 5m for + 30s group_wait"},
			"ShopInventorySyncMissing": {"11m10s", false, "10s scrape + 0 range + 30s interval + 10m for + 30s group_wait"},
			"ShopHealthcheckSlow":      {"16m10s", false, "10s scrape + 5m range + 30s interval + 10m for + 30s group_wait"},
			"ShopDailyCheckoutsLow":    {"1d1m40s", false, "10s scrape + 1d range + 1m interval + 0 for + 30s group_wait"},
			"Shop order export lag":    {"6m40s", false, "10s scrape + 0 range + 1m interval + 5m for + 30s group_wait"},
			// Reads a recorded metric: the recording rule's range and interval count.
			"ShopHighLatency": {"16m40s", false, "10s scrape + 5m range + 30s recording rule + 30s interval + 10m for + 30s group_wait"},
			// Log lines are pushed, also under a Loki recording rule.
			"ShopCheckoutErrorsFromLogs":  {"12m", false, "0 scrape + 5m range + 1m recording rule + 30s interval + 5m for + 30s group_wait"},
			"Shop checkout errors (logs)": {"11m", false, "0 scrape + 5m range + 30s interval + 5m for + 30s group_wait"},
			"ShopAuditDenials":            {"11m30s", false, "0 scrape + 5m range + 1m interval + 5m for + 30s group_wait"},
			// Its metric has no series, so nothing says how often it's scraped.
			"ShopLegacyExportStalled": {"46m", true, "unknown scrape + 15m range + 30s interval + 30m for + 30s group_wait"},
		}
		seen := 0
		for _, r := range report.Build(in, 0).Rules {
			if r.Kind != "alert" {
				if r.DetectionTerms != "" {
					t.Errorf("%s is not an alert: delay %s", r.Name, r.DetectionTerms)
				}
				continue
			}
			seen++
			for _, f := range r.Findings {
				if f.Kind == report.RuleOverlapsSpecific {
					t.Errorf("%s: %s: no lab alert narrows another", r.Name, f.Detail)
				}
			}
			w, ok := want[r.Name]
			if !ok {
				t.Errorf("alert %s has no expected delay", r.Name)
				continue
			}
			got := delay{model.Duration(time.Duration(r.DetectionDelaySec * float64(time.Second))).String(), r.DetectionAtLeast, r.DetectionTerms}
			if got != w {
				t.Errorf("%s:\n got  %+v\n want %+v", r.Name, got, w)
			}
		}
		if seen != len(want) {
			t.Errorf("%d alerts, want %d", seen, len(want))
		}
		return
	}
	t.Fatal("no rule-efficiency state in benchmark.yaml")
}
