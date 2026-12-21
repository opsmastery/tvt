package report

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/opsmastery/tvt/pkg/graph"
)

// TestDetectionUnknownTerms: a term tvt couldn't measure is named, never
// counted as zero, and the delay is a lower bound.
func TestDetectionUnknownTerms(t *testing.T) {
	m := func(n string) string { return "prom:metric:" + n }
	alert := func(id, expr string, every time.Duration) graph.Consumer {
		return graph.Consumer{ID: "rule:prometheus:" + id, Kind: graph.ConsumerAlertRule, Name: id, Expr: expr, Interval: every, For: 5 * time.Minute, Severity: "critical"}
	}
	in := Input{
		Scan:    Scan{StartedAt: at, WindowDays: 30},
		Signals: []graph.Signal{{ID: m("known"), Kind: graph.KindMetric, Name: "known", Source: "prom"}, {ID: m("pushed"), Kind: graph.KindMetric, Name: "pushed", Source: "prom"}},
		Consumers: []graph.Consumer{
			alert("Known", "known > 1", time.Minute), alert("Pushed", "pushed > 1", time.Minute),
			alert("Both", "known > pushed", time.Minute), alert("Missing", "gone > 1", time.Minute), alert("NoInterval", "known > 2", 0),
		},
		References: []graph.Reference{
			{SignalID: m("known"), ConsumerID: "rule:prometheus:Known"}, {SignalID: m("pushed"), ConsumerID: "rule:prometheus:Pushed"},
			{SignalID: m("known"), ConsumerID: "rule:prometheus:Both"}, {SignalID: m("pushed"), ConsumerID: "rule:prometheus:Both"},
			{SignalID: m("known"), ConsumerID: "rule:prometheus:NoInterval"},
		},
		Costs: []graph.Cost{
			{SignalID: m("known"), Interval: 15 * time.Second},
			{SignalID: m("pushed"), Interval: time.Minute, IntervalAssumed: "no scrape metadata"},
		},
		Objectives: map[string]time.Duration{"critical": 5 * time.Minute},
	}
	for _, c := range in.Consumers {
		in.RuleCosts = append(in.RuleCosts, graph.RuleCost{ConsumerID: c.ID})
	}
	r := Build(in, 0)
	want := map[string]string{
		"Known":      "15s scrape + 0 range + 1m interval + 5m for + 30s group_wait",
		"Pushed":     "unknown scrape + 0 range + 1m interval + 5m for + 30s group_wait",
		"Both":       "at least 15s scrape + 0 range + 1m interval + 5m for + 30s group_wait",
		"Missing":    "unknown scrape + 0 range + 1m interval + 5m for + 30s group_wait",
		"NoInterval": "15s scrape + 0 range + unknown interval + 5m for + 30s group_wait",
	}
	if len(r.Rules) != len(want) {
		t.Fatalf("%d rules, want %d", len(r.Rules), len(want))
	}
	for _, x := range r.Rules {
		if x.DetectionTerms != want[x.Name] {
			t.Errorf("%s: %s\nwant %s", x.Name, x.DetectionTerms, want[x.Name])
		}
		if x.DetectionAtLeast != (x.Name != "Known") {
			t.Errorf("%s: at least %v", x.Name, x.DetectionAtLeast)
		}
		if len(x.Findings) != 1 || strings.Contains(x.Findings[0].Detail, "delay at least ") != x.DetectionAtLeast {
			t.Errorf("%s: findings %+v", x.Name, x.Findings)
		}
	}
	var b bytes.Buffer
	if err := RenderHTML(&b, r); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"Worst-case time to page", "<strong>6m45s</strong>", "at least <strong>6m30s</strong>", "unknown interval"} {
		if !strings.Contains(b.String(), s) {
			t.Errorf("page has no %q", s)
		}
	}
}
