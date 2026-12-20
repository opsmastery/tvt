package scan

import (
	"testing"
	"time"

	"github.com/opsmastery/tvt/pkg/collect"
	"github.com/opsmastery/tvt/pkg/graph"
	"github.com/opsmastery/tvt/pkg/score"
)

// Readers a collector resolved itself classify like any others: a view
// in the window is keep_high, a declared dependency a hard keep, an ad
// hoc read weak evidence, and a read of a metric the scan did not collect
// creates no signal.
func TestBuildDirectReaders(t *testing.T) {
	start := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	seen := start.Add(-2 * time.Hour)
	in := Inputs{
		Start: start, Window: 30 * 24 * time.Hour, MetricsSource: MetricsSourceDynatrace,
		Metrics: []collect.MetricCardinality{{Metric: "shop.viewed", ActiveSeries: 3}, {Metric: "shop.system", ActiveSeries: 3},
			{Metric: "shop.adhoc", ActiveSeries: 3}, {Metric: "shop.stored_chart", ActiveSeries: 3}, {Metric: "shop.nothing", ActiveSeries: 3}},
		Direct: []DirectReader{
			{Consumer: graph.Consumer{ID: "qlog:dt:app", Kind: graph.ConsumerDashboardPanel, Name: "app queries", LastViewed: seen},
				Reads: []DirectRead{{Metric: "shop.viewed", LastSeen: seen, Labels: []graph.LabelRef{{Name: "region", Use: graph.LabelGroup}}}}},
			{Consumer: graph.Consumer{ID: "dt:system", Kind: graph.ConsumerExternal, Name: "system queries"},
				Reads: []DirectRead{{Metric: "shop.system"}, {Metric: "shop.not_collected"}}},
			{Consumer: graph.Consumer{ID: "qlog:dt:api", Kind: graph.ConsumerAdhocQuery, Name: "token queries"},
				Reads: []DirectRead{{Metric: "shop.adhoc", LastSeen: seen}}},
			{Consumer: graph.Consumer{ID: "dt:dashboard:1", Kind: graph.ConsumerDashboardPanel, Name: "dashboard: never opened"},
				Reads: []DirectRead{{Metric: "shop.stored_chart", AllLabels: true, Assumed: true, Reasons: []string{"not read in full"}}}},
		},
		Sources: []graph.SourceCoverage{
			{Source: SourceDynatraceQueryLog, Configured: true, Coverage: 1},
			{Source: SourceDynatraceReaders, Configured: true, Coverage: 0.5, Gap: "notebook \"x\": could not be read"},
		},
	}
	g, err := Build(in)
	if err != nil {
		t.Fatal(err)
	}
	class := map[string]string{}
	for _, s := range g.Signals {
		class[s.ID] = s.Class
	}
	want := map[string]score.Class{
		"dt:metric:shop.viewed":       score.ClassKeepHigh,
		"dt:metric:shop.system":       score.ClassHardKeep,
		"dt:metric:shop.adhoc":        score.ClassCandidate,
		"dt:metric:shop.stored_chart": score.ClassCandidate,
		"dt:metric:shop.nothing":      score.ClassCandidate,
	}
	if len(class) != len(want) {
		t.Errorf("signals = %v", class)
	}
	for id, c := range want {
		if class[id] != string(c) {
			t.Errorf("%s is %q, want %q", id, class[id], c)
		}
	}
	if len(g.References) != 4 {
		t.Errorf("%d references, want 4 (none for the metric that was not collected)", len(g.References))
	}
	for _, r := range g.References {
		if r.SignalID == "dt:metric:shop.stored_chart" && (!r.Assumed || !r.AllLabels || len(r.Reasons) != 1) {
			t.Errorf("stored chart reference = %+v", r)
		}
		if r.SignalID == "dt:metric:shop.adhoc" && (r.Evidence != graph.EvidenceObserved || !r.LastSeen.Equal(seen)) {
			t.Errorf("ad hoc reference = %+v", r)
		}
	}
	// The readers source is a definition source: its 0.5 must not pull
	// the usage log coverage down. And with a full query log, which is
	// Dynatrace's view log too, the candidates are not held for coverage.
	if g.LogCoverage != 1 {
		t.Errorf("log coverage = %v, want the query log's 1", g.LogCoverage)
	}
	for _, s := range g.Scores {
		if s.Held == string(score.HeldCoverage) {
			t.Errorf("%s is held for coverage with a full query log", s.SignalID)
		}
	}
	if len(g.Scores) != 3 {
		t.Errorf("%d scores, want the 3 candidates", len(g.Scores))
	}
}
