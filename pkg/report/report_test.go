package report

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/opsmastery/tvt/pkg/graph"
	"github.com/opsmastery/tvt/pkg/scan"
)

var at = time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)

func fixture() Input {
	tier := 2
	sig := func(id string, kind graph.SignalKind, name, parent, src, class string) graph.Signal {
		return graph.Signal{ID: id, Kind: kind, Name: name, Parent: parent, Source: src, Class: class}
	}
	owned := sig("prom:metric:owned", graph.KindMetric, "owned", "", "prom", "candidate")
	owned.Owner, owned.Tier = "team-shop", &tier
	return Input{
		Scan: Scan{ID: 7, StartedAt: at, WindowDays: 30, LogCoverage: 0.5, PriceCard: "grafana-cloud-pro", Currency: "USD", Approximate: true},
		Signals: []graph.Signal{
			sig("prom:metric:unread", graph.KindMetric, "unread", "", "prom", "candidate"),
			owned,
			sig("prom:metric:swept", graph.KindMetric, "swept", "", "prom", "candidate"),
			sig("prom:metric:queried", graph.KindMetric, "queried", "", "prom", "candidate"),
			sig("prom:metric:stale", graph.KindMetric, "stale", "", "prom", "candidate"),
			sig("prom:label:unread:pod", graph.KindLabel, "pod", "unread", "prom", "candidate"),
			sig("prom:label:kept:pod", graph.KindLabel, "pod", "kept", "prom", "candidate"),
			sig("prom:metric:alerted", graph.KindMetric, "alerted", "", "prom", "hard_keep"),
			sig("prom:metric:viewed", graph.KindMetric, "viewed", "", "prom", "keep_high"),
			sig("prom:metric:node_errors", graph.KindMetric, "node_errors", "", "prom", "dormant"),
			sig("prom:metric:fresh", graph.KindMetric, "fresh", "", "prom", "candidate"),
			sig(`loki:stream:{app="shop"}`, graph.KindStream, `{app="shop"}`, "", "loki", "candidate"),
			sig("loki:stream:*", graph.KindStream, "*", "", "loki", "candidate"),
		},
		Consumers: []graph.Consumer{
			{ID: "qlog:prometheus:agent:sweep:1", Kind: graph.ConsumerAgentQuery, Name: "sweep", Expr: `count by (__name__) ({__name__=~".+"})`, Client: "agent"},
			{ID: "qlog:prometheus:abc", Kind: graph.ConsumerAdhocQuery, Name: "explore", Expr: "rate(queried[5m])", Client: "explore"},
			{ID: "panel:1:d:3:0", Kind: graph.ConsumerDashboardPanel, Name: "Old / panel", Team: "team-ops"},
			{ID: "rule:prom:a/g/HighErrors", Kind: graph.ConsumerAlertRule, Name: "HighErrors"},
		},
		References: []graph.Reference{
			{SignalID: "prom:metric:swept", ConsumerID: "qlog:prometheus:agent:sweep:1", Evidence: graph.EvidenceObserved, LastSeen: at.Add(-time.Hour), Sweep: true},
			{SignalID: "prom:metric:queried", ConsumerID: "qlog:prometheus:abc", Evidence: graph.EvidenceObserved, LastSeen: at.Add(-20 * 24 * time.Hour), Actor: "alice"},
			{SignalID: "prom:metric:stale", ConsumerID: "panel:1:d:3:0", Evidence: graph.EvidenceObserved, Assumed: true, Reasons: []string{"variable $metric"}},
			{SignalID: "prom:metric:alerted", ConsumerID: "rule:prom:a/g/HighErrors", Evidence: graph.EvidenceDeclared},
		},
		Costs: []graph.Cost{
			{SignalID: "prom:metric:unread", MonthlyCost: 100},
			{SignalID: "prom:metric:owned", MonthlyCost: 100},
			{SignalID: "prom:metric:swept", MonthlyCost: 40},
			{SignalID: "prom:metric:queried", MonthlyCost: 80},
			{SignalID: "prom:metric:stale", MonthlyCost: 30},
			{SignalID: "prom:label:unread:pod", MonthlyCost: 60},
			{SignalID: "prom:label:kept:pod", MonthlyCost: 20, Merges: 3, MergesKnown: true, Summable: true},
			{SignalID: "prom:metric:alerted", MonthlyCost: 999},
			{SignalID: `loki:stream:{app="shop"}`, MonthlyCost: 12},
		},
		Sources: []graph.SourceCoverage{
			{Source: scan.SourcePromQueryLog, Configured: true, Coverage: 1},
			{Source: scan.SourceGrafanaLog, Configured: true, Coverage: 0.4},
			{Source: scan.SourceLokiQueryLog},
			{Source: scan.SourceDatasources, Configured: true, Coverage: 1},
		},
		Scores: []graph.Score{
			{SignalID: "prom:metric:unread", MonthlyCost: 100, Strongest: "none", Confidence: 0.7, Priority: 70},
			{SignalID: "prom:metric:owned", MonthlyCost: 100, Strongest: "none", Confidence: 0.7, Priority: 70},
			{SignalID: "prom:metric:swept", MonthlyCost: 40, UsageWeight: 0.25, Strongest: "sweep", Confidence: 0.7, Priority: 22.4},
			{SignalID: "prom:metric:queried", MonthlyCost: 80, UsageWeight: 0.8, Strongest: "adhoc_query", Confidence: 0.7, Priority: 31.1},
			{SignalID: "prom:metric:stale", MonthlyCost: 30, UsageWeight: 0.5, Strongest: "stale_dashboard", Confidence: 0.7, Priority: 14},
			{SignalID: "prom:label:unread:pod", MonthlyCost: 60, Strongest: "none", Confidence: 0.7, Priority: 42},
			{SignalID: "prom:label:kept:pod", MonthlyCost: 20, Strongest: "none", Confidence: 0.7, Priority: 14},
			{SignalID: "prom:metric:fresh", Strongest: "none", Held: "new"},
			{SignalID: `loki:stream:{app="shop"}`, MonthlyCost: 12, Strongest: "none", Confidence: 0.2, Priority: 2.4},
			{SignalID: "loki:stream:*", Strongest: "none", Confidence: 0.2},
			// A protected signal with a stale score row must not leak in.
			{SignalID: "prom:metric:alerted", MonthlyCost: 999, Strongest: "none", Confidence: 1, Priority: 999},
		},
		LastReads: []LastReadOf{{SignalID: "prom:metric:queried", LastRead: LastRead{Consumer: "qlog:prometheus:abc", Actor: "alice", At: at.Add(-20 * 24 * time.Hour)}}},
	}
}

func byID(r Report) map[string]Recommendation {
	m := map[string]Recommendation{}
	for _, rec := range r.Recommendations {
		m[rec.ID] = rec
	}
	return m
}

func TestBuildRecommendsOnlyTrustedCandidates(t *testing.T) {
	in := fixture()
	in.LabelDrops = true
	r := Build(in, 0)
	got := byID(r)
	for _, id := range []string{"drop:prom:metric:alerted", "drop:prom:metric:viewed", "drop:prom:metric:node_errors", "drop:prom:metric:fresh", "reroute:loki:stream:*"} {
		if _, ok := got[id]; ok {
			t.Errorf("%s was recommended", id)
		}
	}
	if _, ok := got["label_removal:prom:label:unread:pod"]; ok {
		t.Error("a label of a dropped metric was recommended on its own")
	}
	if rec, ok := got["label_removal:prom:label:kept:pod"]; !ok {
		t.Error("a label of a kept metric wasn't recommended")
	} else if rec.Removal != "aggregate" || rec.Merges != 3 || !slices.ContainsFunc(rec.Assumptions, func(a string) bool { return strings.Contains(a, "never a plain labeldrop") }) {
		t.Errorf("label row assumptions = %v", rec.Assumptions)
	}
	if r.Held["new"] != 1 || len(r.Held) != 1 {
		t.Errorf("held = %v", r.Held)
	}
	if len(r.Recommendations) != 7 || r.Totals.Recommendations != 7 || r.Totals.Candidates != 10 {
		t.Errorf("recommendations %d, totals %+v", len(r.Recommendations), r.Totals)
	}
	if r.Totals.StreamSavings != 12 || r.Totals.MetricSavings != 100+100+40+80+30+20 {
		t.Errorf("totals %+v", r.Totals)
	}
}

func TestBuildRanksBySavingsPerMinute(t *testing.T) {
	r := Build(fixture(), 0)
	for i := 1; i < len(r.Recommendations); i++ {
		if r.Recommendations[i].SavingsPerMinute > r.Recommendations[i-1].SavingsPerMinute {
			t.Fatalf("out of order at %d: %+v", i, r.Recommendations)
		}
	}
	// The queried metric has a 2-minute check (ask alice): it outranks
	// the owned one (5 minutes) despite a lower priority.
	if r.Recommendations[0].ID != "drop:prom:metric:queried" {
		t.Errorf("first = %s", r.Recommendations[0].ID)
	}
	if top := Build(fixture(), 2); len(top.Recommendations) != 2 || top.Totals.Recommendations != 2 {
		t.Errorf("limit 2: %d", len(top.Recommendations))
	}
}

func TestBuildCheapestCheck(t *testing.T) {
	got := byID(Build(fixture(), 0))
	for id, want := range map[string]struct {
		has     string
		minutes int
	}{
		"drop:prom:metric:queried": {"Ask alice", 2},
		"drop:prom:metric:owned":   {"Ask team-shop", 5},
		"drop:prom:metric:stale":   {`Ask team-ops whether "Old / panel"`, 5},
		"drop:prom:metric:unread":  {"Search code", 15},
		"drop:prom:metric:swept":   {"Search code", 15},
	} {
		rec := got[id]
		if !strings.Contains(rec.CheapestCheck, want.has) || rec.CheckMinutes != want.minutes {
			t.Errorf("%s: %q (%d min), want %q (%d)", id, rec.CheapestCheck, rec.CheckMinutes, want.has, want.minutes)
		}
	}
}

func TestBuildEvidenceAndRisk(t *testing.T) {
	got := byID(Build(fixture(), 0))

	swept := got["drop:prom:metric:swept"]
	if !strings.Contains(swept.Claim, "only a sweep over every metric name touched metric swept") || !strings.Contains(swept.Claim, "40.00 USD") {
		t.Errorf("claim = %q", swept.Claim)
	}
	if swept.RiskIfWrong.Evidence != "none" || len(swept.Evidence.QueryLog) != 1 || !swept.Evidence.QueryLog[0].Sweep {
		t.Errorf("swept = %+v", swept)
	}

	q := got["drop:prom:metric:queried"]
	if q.Evidence.LastRead == nil || q.Evidence.LastRead.Actor != "alice" || q.RiskIfWrong.Evidence != "observed" {
		t.Errorf("queried = %+v", q)
	}
	if len(q.Downstream) != 1 || q.Downstream[0].Source != SourceQueryLog || !q.Downstream[0].Exact {
		t.Errorf("downstream = %+v", q.Downstream)
	}
	if !strings.Contains(q.Claim, "was only read ad hoc, last on 2026-10-25") {
		t.Errorf("claim = %q", q.Claim)
	}

	stale := got["drop:prom:metric:stale"]
	if stale.Downstream[0].Source != SourceAssumed || stale.Downstream[0].Exact {
		t.Errorf("stale downstream = %+v", stale.Downstream)
	}
	if !contains(stale.Assumptions, "Old / panel is assumed to read it (variable $metric)") {
		t.Errorf("assumptions = %v", stale.Assumptions)
	}

	owned := got["drop:prom:metric:owned"]
	if owned.Owner != "team-shop" || owned.RiskIfWrong.Tier == nil || *owned.RiskIfWrong.Tier != 2 || owned.Status != StatusOpen {
		t.Errorf("owned = %+v", owned)
	}
	// Gaps: the Grafana log covers 40%; the Prometheus log is full.
	if !contains(owned.Evidence.Gaps, "grafana router log covers 40% of the window") || len(owned.Evidence.Gaps) != 1 {
		t.Errorf("gaps = %v", owned.Evidence.Gaps)
	}

	stream := got[`reroute:loki:stream:{app="shop"}`]
	if !contains(stream.Evidence.Gaps, "loki query log not configured") || !stream.Savings.Approximate {
		t.Errorf("stream = %+v", stream)
	}
}

func TestReportGapsAndJSON(t *testing.T) {
	r := Build(fixture(), 0)
	if texts := gapTexts(r.Gaps); !contains(texts, "loki query log not configured") || !contains(texts, "grafana router log covers 40% of the window") ||
		!contains(texts, "Old / panel is assumed to read 1 signal (variable $metric)") {
		t.Errorf("gaps = %v", r.Gaps)
	}
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"version":12`, `"billing":{"cost":0,"usage":[],"reconciliation":[],"unreconciled":0}`, `"overflow":[]`, `"overflow":0`, `"pipelines":{"pipelines":[],"unmapped":{"name":"unmapped","recommendations":0,"savings":0},"unmapped_streams":[]}`, `"slo_coverage":{"services_without_slo":[],"paging_not_burn_rate":[],"slos_without_alert":[]}`, `"slo_findings":0`, `"line_findings":[]`, `"rules":[]`, `"query_load":{"queries":0,"samples":0,"bytes":0,"clients":[],"top":[]}`, `"rule_findings":0`, `"claim"`, `"evidence"`, `"cheapest_check"`, `"check_minutes"`, `"downstream"`,
		`"savings"`, `"risk_if_wrong"`, `"assumptions"`, `"status":"open"`, `"savings_per_minute"`} {
		if !strings.Contains(string(b), key) {
			t.Errorf("JSON has no %s", key)
		}
	}
	var back Report
	if err := json.Unmarshal(b, &back); err != nil || len(back.Recommendations) != len(r.Recommendations) {
		t.Fatalf("round trip: %v", err)
	}
	// An empty report still has arrays, not nulls, for every list.
	empty, _ := json.Marshal(Build(Input{Scan: Scan{StartedAt: at, WindowDays: 30}}, 0))
	if strings.Contains(string(empty), "null") {
		t.Errorf("empty report has a null: %s", empty)
	}
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

func TestPct(t *testing.T) {
	for v, want := range map[float64]string{0: "0%", 0.0004: "<0.1%", 0.0023: "0.2%", 0.4: "40%", 1: "100%"} {
		if got := pct(v); got != want {
			t.Errorf("pct(%v) = %q, want %q", v, got, want)
		}
	}
}

func TestConfirmRows(t *testing.T) {
	in := fixture()
	// A dormant metric with a dormant label: the metric's row covers it.
	in.Signals = append(in.Signals,
		graph.Signal{ID: "prom:label:node_errors:device", Kind: graph.KindLabel, Name: "device", Parent: "node_errors", Source: "prom", Class: "dormant", Dormant: "error signal"},
		graph.Signal{ID: "prom:metric:load15", Kind: graph.KindMetric, Name: "load15", Source: "prom", Class: "dormant", Dormant: "mentioned in runbook https://r/x", Owner: "team-infra"})
	for i := range in.Signals {
		if in.Signals[i].ID == "prom:metric:node_errors" {
			in.Signals[i].Dormant = "error signal"
		}
	}
	in.Costs = append(in.Costs, graph.Cost{SignalID: "prom:metric:node_errors", MonthlyCost: 9}, graph.Cost{SignalID: "prom:metric:load15", MonthlyCost: 3})
	r := Build(in, 0)
	if r.Totals.Dormant != 3 || len(r.Confirm) != 2 {
		t.Fatalf("dormant %d, confirm %+v", r.Totals.Dormant, r.Confirm)
	}
	first, second := r.Confirm[0], r.Confirm[1]
	if first.ID != "confirm:prom:metric:node_errors" || second.ID != "confirm:prom:metric:load15" {
		t.Errorf("order: %s, %s", first.ID, second.ID)
	}
	if !strings.HasPrefix(second.Question, "team-infra: nothing read metric load15 in the 30 days to 2026-11-14, but it looks incident-critical (mentioned in runbook https://r/x).") ||
		!strings.Contains(second.Question, "worth 3.00 USD a month") {
		t.Errorf("question = %q", second.Question)
	}
	if !strings.HasPrefix(first.Question, "Owner: ") || len(first.Gaps) == 0 {
		t.Errorf("first = %+v", first)
	}
	for _, rec := range r.Recommendations {
		if rec.Signal.ID == "prom:metric:load15" || rec.Signal.ID == "prom:metric:node_errors" {
			t.Errorf("dormant %s recommended", rec.Signal.ID)
		}
	}
	var b bytes.Buffer
	if err := RenderHTML(&b, r); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(b.String(), `<tr class="confirm"`); n != 2 || !strings.Contains(b.String(), "Dormant: confirm") {
		t.Errorf("HTML confirm rows %d", n)
	}
}

func gapTexts(gs []Gap) []string {
	var out []string
	for _, g := range gs {
		out = append(out, g.Text)
	}
	return out
}

// An acknowledged gap stays in the header with its reason and leaves the
// rows; an unacknowledged one shows on every row it affects; an
// acknowledgement that matches nothing is reported.
func TestAcknowledgedGaps(t *testing.T) {
	in := fixture()
	in.Acknowledged = []Acknowledgement{
		{Source: scan.SourceGrafanaLog, Reason: "views come from Usage Insights later"},
		{Source: SourceAssumedRefs, Match: "Old / panel", Reason: "the variable only ever picks shop metrics"},
		{Source: scan.SourceRunbooks, Reason: "stale entry"},
	}
	r := Build(in, 0)
	var grafana, assumed bool
	for _, g := range r.Gaps {
		switch {
		case g.Source == scan.SourceGrafanaLog:
			grafana = g.Acknowledged && g.Reason == "views come from Usage Insights later" && g.Kind == GapPartial
		case g.Source == SourceAssumedRefs:
			assumed = g.Acknowledged && g.Kind == GapAssumed
		case g.Source == scan.SourceLokiQueryLog:
			if g.Acknowledged || g.Kind != GapUnconfigured {
				t.Errorf("loki gap %+v", g)
			}
		}
	}
	if !grafana || !assumed {
		t.Errorf("header gaps %+v", r.Gaps)
	}
	if len(r.UnmatchedAcknowledgements) != 1 || r.UnmatchedAcknowledgements[0].Source != scan.SourceRunbooks {
		t.Errorf("unmatched = %+v", r.UnmatchedAcknowledgements)
	}
	got := byID(r)
	owned := got["drop:prom:metric:owned"]
	if len(owned.Evidence.Gaps) != 0 || !contains(owned.Evidence.Acknowledged, "grafana router log covers 40% of the window (acknowledged: views come from Usage Insights later)") {
		t.Errorf("owned gaps %v, acknowledged %v", owned.Evidence.Gaps, owned.Evidence.Acknowledged)
	}
	stale := got["drop:prom:metric:stale"]
	if contains(stale.Evidence.Gaps, "Old / panel is assumed to read it (variable $metric)") || len(stale.Evidence.Acknowledged) != 2 {
		t.Errorf("stale gaps %v, acknowledged %v", stale.Evidence.Gaps, stale.Evidence.Acknowledged)
	}
	// Without acknowledgements, the assumed reader is a gap on its row.
	plain := byID(Build(fixture(), 0))["drop:prom:metric:stale"]
	if !contains(plain.Evidence.Gaps, "Old / panel is assumed to read it (variable $metric)") {
		t.Errorf("unacknowledged assumed gap missing: %v", plain.Evidence.Gaps)
	}
	stream := got[`reroute:loki:stream:{app="shop"}`]
	if !contains(stream.Evidence.Gaps, "loki query log not configured") {
		t.Errorf("stream gaps %v", stream.Evidence.Gaps)
	}
}

func TestSourceGapKinds(t *testing.T) {
	for _, tc := range []struct {
		s    graph.SourceCoverage
		want []Gap
	}{
		{graph.SourceCoverage{Source: scan.SourceLokiQueryLog}, []Gap{{Source: scan.SourceLokiQueryLog, Kind: GapUnconfigured, Text: "loki query log not configured"}}},
		{graph.SourceCoverage{Source: scan.SourcePromQueryLog, Configured: true, Gap: "probe never appeared"},
			[]Gap{{Source: scan.SourcePromQueryLog, Kind: GapUnproven, Text: "prometheus query log: probe never appeared"}}},
		{graph.SourceCoverage{Source: scan.SourceRunbooks, Configured: true, Coverage: 0.5, Gap: "runbook a: 404\nrunbook b: timeout"},
			[]Gap{{Source: scan.SourceRunbooks, Kind: GapUnreadable, Text: "runbooks: runbook a: 404"}, {Source: scan.SourceRunbooks, Kind: GapUnreadable, Text: "runbooks: runbook b: timeout"}}},
		{graph.SourceCoverage{Source: scan.SourcePromQueryLog, Configured: true, Coverage: 1}, nil},
		{graph.SourceCoverage{Source: "season holiday peak", Configured: true, Gap: "runs in Nov, outside the window"},
			[]Gap{{Source: "season holiday peak", Kind: GapSeason, Text: "season holiday peak: runs in Nov, outside the window"}}},
		{graph.SourceCoverage{Source: scan.SourceStorage, Configured: true, Coverage: 1, Gap: "no retention.size"},
			[]Gap{{Source: scan.SourceStorage, Kind: GapStorage, Text: "prometheus storage: no retention.size"}}},
	} {
		if got := sourceGaps(tc.s); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%+v: %+v, want %+v", tc.s, got, tc.want)
		}
	}
}

// A storage warning (S5 item 6) is a header gap, never on a row and never
// a saving.
func TestStorageWarningIsHeaderOnly(t *testing.T) {
	in := fixture()
	before := Build(in, 0)
	in.Sources = append(in.Sources, graph.SourceCoverage{Source: scan.SourceStorage, Configured: true, Coverage: 1, Gap: "no retention.size: only the 45d time limit bounds the TSDB"})
	r := Build(in, 0)
	var header bool
	for _, g := range r.Gaps {
		header = header || g.Kind == GapStorage
	}
	if !header {
		t.Errorf("header gaps %+v: no storage warning", r.Gaps)
	}
	for _, rec := range r.Recommendations {
		for _, g := range rec.Evidence.Gaps {
			if strings.Contains(g, "retention.size") {
				t.Errorf("%s lists the storage warning", rec.ID)
			}
		}
	}
	if r.Totals != before.Totals || len(r.Recommendations) != len(before.Recommendations) {
		t.Errorf("totals %+v, want %+v unchanged", r.Totals, before.Totals)
	}
}

// One assumed reader reaching a signal directly and through a recording
// rule is one gap on the row.
func TestRowGapsUnique(t *testing.T) {
	in := fixture()
	in.References = append(in.References, graph.Reference{SignalID: "prom:metric:stale", ConsumerID: "panel:1:d:3:0", Via: "rule:prom:a/g/rec",
		Evidence: graph.EvidenceObserved, Assumed: true, Reasons: []string{"variable $metric"}})
	rec := byID(Build(in, 0))["drop:prom:metric:stale"]
	n := 0
	for _, g := range rec.Evidence.Gaps {
		if strings.Contains(g, "assumed to read it") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d assumed gaps on the row: %v", n, rec.Evidence.Gaps)
	}
}

// Behind Thanos, a Prometheus signal's row carries the Thanos log's gaps
// too: a read could have gone through either log. Loki rows don't.
func TestRowGapsThanos(t *testing.T) {
	in := fixture()
	in.Sources = append(in.Sources, graph.SourceCoverage{Source: scan.SourceThanosQueryLog, Configured: true, Coverage: 0.5})
	r := Build(in, 0)
	got := byID(r)
	if rec := got["drop:prom:metric:unread"]; !contains(rec.Evidence.Gaps, "thanos query log covers 50% of the window") {
		t.Errorf("prom row gaps %v, want the Thanos log's", rec.Evidence.Gaps)
	}
	for _, rec := range r.Recommendations {
		if rec.Signal.Source == "loki" && contains(rec.Evidence.Gaps, "thanos query log covers 50% of the window") {
			t.Errorf("%s carries the Thanos gap", rec.ID)
		}
	}
}

// TestRules (S6 item 1): rules with findings first, then by daily work,
// unknown costs last; the HTML lists each finding with its fix.
func TestRules(t *testing.T) {
	in := Input{
		Scan: Scan{ID: 1, StartedAt: time.Date(2026, 11, 15, 21, 0, 0, 0, time.UTC)},
		Consumers: []graph.Consumer{
			{ID: "rule:prometheus:/g/Cheap", Kind: graph.ConsumerAlertRule, Name: "Cheap", Expr: "up == 0", Interval: time.Minute},
			{ID: "rule:prometheus:/g/Costly", Kind: graph.ConsumerAlertRule, Name: "Costly", Expr: "sum(increase(x[24h]))", Interval: time.Minute},
			{ID: "rule:mimir:/m/Unknown", Kind: graph.ConsumerRecordingRule, Name: "job:x:rate5m", Expr: "rate(x[5m])", Interval: time.Minute},
			{ID: "rule:grafana:f/g/uid", Kind: graph.ConsumerAlertRule, Name: "Logs <alert>", Expr: "A: x", EvaluatedBy: "grafana", Interval: 30 * time.Second},
		},
		RuleCosts: []graph.RuleCost{
			{ConsumerID: "rule:prometheus:/g/Cheap", EvalsPerDay: 1440, SamplesPerEval: 3, Evaluations: 10},
			{ConsumerID: "rule:prometheus:/g/Costly", EvalsPerDay: 1440, SamplesPerEval: 8640, Evaluations: 10},
			{ConsumerID: "rule:mimir:/m/Unknown", EvalsPerDay: 1440, Unknown: "mimir doesn't log its ruler's evaluations with their cost"},
			{ConsumerID: "rule:grafana:f/g/uid", EvalsPerDay: 2880, BytesPerEval: 6900, Evaluations: 4},
		},
		RuleFindings: []graph.RuleFinding{
			{ConsumerID: "rule:grafana:f/g/uid", Kind: graph.RuleGrafanaManaged, Detail: "Grafana evaluates it", Fix: "move it to the Loki ruler"},
		},
	}
	r := Build(in, 0)
	var order []string
	for _, row := range r.Rules {
		order = append(order, row.Name)
	}
	want := []string{"Logs <alert>", "Costly", "Cheap", "job:x:rate5m"}
	if !slices.Equal(order, want) {
		t.Errorf("rule order %v, want %v", order, want)
	}
	if r.Totals.RuleFindings != 1 || r.Rules[0].Source != "grafana" || r.Rules[0].BytesPerDay != 2880*6900 || r.Rules[3].Kind != "record" {
		t.Errorf("rules %+v, totals %+v", r.Rules, r.Totals)
	}
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var page strings.Builder
	if err := RenderHTMLFromJSON(&page, b); err != nil {
		t.Fatal(err)
	}
	html := page.String()
	for _, s := range []string{"Logs &lt;alert&gt;", "grafana_managed_alert", "Fix: move it to the Loki ruler", "19.9 MB", "unknown: mimir doesn"} {
		if !strings.Contains(html, s) {
			t.Errorf("HTML lacks %q", s)
		}
	}
}

// TestQueryLoad (S6 item 2): load by client with shares, and the most
// expensive consumers ranked by samples and bytes on one scale.
func TestQueryLoad(t *testing.T) {
	in := Input{
		Scan: Scan{ID: 1, StartedAt: time.Date(2026, 11, 15, 21, 0, 0, 0, time.UTC)},
		Consumers: []graph.Consumer{
			{ID: "qlog:prometheus:match:panel:1:shop:1:0:a", Kind: graph.ConsumerDashboardPanel, Name: "Shop / <Requests>", Client: "dashboard"},
			{ID: "qlog:prometheus:agent:finance:b", Kind: graph.ConsumerAgentQuery, Name: "agent finance", Client: "agent"},
			{ID: "qlog:loki:c", Kind: graph.ConsumerAdhocQuery, Name: "ad hoc", Client: "api"},
		},
		QueryCosts: []graph.QueryCost{
			{ConsumerID: "qlog:prometheus:match:panel:1:shop:1:0:a", Queries: 10, Samples: 100},
			{ConsumerID: "qlog:prometheus:agent:finance:b", Queries: 30, Samples: 300},
			{ConsumerID: "qlog:loki:c", Queries: 2, Bytes: 2_000_000},
		},
	}
	r := Build(in, 0)
	ql := r.QueryLoad
	if ql.Queries != 42 || ql.Samples != 400 || ql.Bytes != 2_000_000 || len(ql.Clients) != 3 || len(ql.Top) != 3 {
		t.Fatalf("query load %+v", ql)
	}
	// api holds all the bytes (weight 1), agent 3/4 of the samples.
	if ql.Clients[0].Client != "api" || ql.Clients[1].Client != "agent" || ql.Clients[1].SampleShare != 0.75 || ql.Clients[1].QueryShare != 30.0/42 {
		t.Errorf("clients %+v", ql.Clients)
	}
	if ql.Top[0].Name != "ad hoc" || ql.Top[1].Name != "agent finance" || ql.Top[2].Kind != string(graph.ConsumerDashboardPanel) {
		t.Errorf("top %+v", ql.Top)
	}
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var page strings.Builder
	if err := RenderHTMLFromJSON(&page, b); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"Query load", "Shop / &lt;Requests&gt;", "75%", "2.0 MB"} {
		if !strings.Contains(page.String(), s) {
			t.Errorf("HTML lacks %q", s)
		}
	}
}

func TestSLOCoverageReport(t *testing.T) {
	in := Input{
		Scan: Scan{ID: 1, StartedAt: time.Date(2026, 11, 15, 22, 0, 0, 0, time.UTC)},
		SLOFindings: []graph.SLOFinding{
			{Kind: graph.SLOPagingNotBurnRate, Subject: "rule:prometheus:a.yml/g/A", Name: "<A>", Detail: "pages (critical) on a threshold", Fix: "burn rate"},
			{Kind: graph.SLOServiceWithout, Subject: "service:reconciler", Name: "reconciler", Detail: "no SLO", Fix: "define one"},
			{Kind: graph.SLOWithoutAlert, Subject: "slo:sloth:x.yml:shop/a", Name: "shop/a", Detail: "declares alert B, but no ruler has it loaded", Fix: "load it"},
		},
	}
	r := Build(in, 0)
	c := r.SLOCoverage
	if r.Totals.SLOFindings != 3 || len(c.ServicesWithoutSLO) != 1 || len(c.PagingNotBurnRate) != 1 || c.SLOsWithoutAlert[0].ID != "slo:sloth:x.yml:shop/a" {
		t.Fatalf("slo coverage %+v, totals %+v", c, r.Totals)
	}
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var page strings.Builder
	if err := RenderHTMLFromJSON(&page, b); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"SLO coverage", "&lt;A&gt;", "reconciler", "declares alert B", "Fix: load it"} {
		if !strings.Contains(page.String(), s) {
			t.Errorf("HTML lacks %q", s)
		}
	}
}

// TestPipelineTargetsReport (S6 item 4): rows carry their pipeline; an
// unmapped one is reported, not proposable, with its gap; the header
// sums each pipeline and lists streams no pipeline claims.
func TestPipelineTargetsReport(t *testing.T) {
	in := Input{
		Scan: Scan{ID: 1, StartedAt: time.Date(2026, 11, 15, 23, 0, 0, 0, time.UTC), Currency: "USD"},
		Signals: []graph.Signal{
			{ID: "prom:metric:a", Kind: graph.KindMetric, Name: "a", Source: "prom", Class: "candidate"},
			{ID: "prom:metric:b", Kind: graph.KindMetric, Name: "b", Source: "prom", Class: "candidate"},
		},
		Costs: []graph.Cost{{SignalID: "prom:metric:a", MonthlyCost: 10}, {SignalID: "prom:metric:b", MonthlyCost: 4}},
		Scores: []graph.Score{
			{SignalID: "prom:metric:a", Confidence: 1, Priority: 10},
			{SignalID: "prom:metric:b", Confidence: 1, Priority: 4},
		},
		PipelineTargets: []graph.PipelineTarget{
			{Subject: "prom:metric:a", Pipeline: "alloy-apps"},
			{Subject: "prom:metric:b", Note: "claimed by several pipelines: x, y"},
			{Subject: `stream:{app="r"}`, Note: "no pipeline's handles match"},
		},
		StreamVolumes: []graph.StreamVolume{{Selector: `{app="r"}`, BytesPerDay: 2_000_000}},
	}
	r := Build(in, 0)
	by := map[string]Recommendation{}
	for _, rec := range r.Recommendations {
		by[rec.Signal.ID] = rec
	}
	if a := by["prom:metric:a"]; a.Pipeline != "alloy-apps" || !a.Proposable {
		t.Errorf("a: %+v", a)
	}
	b := by["prom:metric:b"]
	if b.Pipeline != Unmapped || b.Proposable || b.PipelineNote != "claimed by several pipelines: x, y" ||
		!slices.ContainsFunc(b.Evidence.Gaps, func(g string) bool { return strings.Contains(g, "prom:metric:b: unmapped") }) {
		t.Errorf("b: %+v", b)
	}
	p := r.Pipelines
	if len(p.Pipelines) != 1 || p.Pipelines[0].Savings != 10 || p.Unmapped.Recommendations != 1 || p.Unmapped.Savings != 4 ||
		len(p.UnmappedStreams) != 1 || p.UnmappedStreams[0].BytesPerDay != 2_000_000 {
		t.Errorf("pipelines %+v", p)
	}
	// An acknowledged unmapped gap moves to the acknowledged list.
	in.Acknowledged = []Acknowledgement{{Source: "pipelines", Match: "prom:metric:b", Reason: "moving to OTel"}}
	r = Build(in, 0)
	for _, rec := range r.Recommendations {
		if rec.Signal.ID == "prom:metric:b" && (len(rec.Evidence.Acknowledged) != 1 || slices.ContainsFunc(rec.Evidence.Gaps, func(g string) bool { return strings.Contains(g, "unmapped") })) {
			t.Errorf("acknowledged: %+v / %+v", rec.Evidence.Gaps, rec.Evidence.Acknowledged)
		}
	}
	b2, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var page strings.Builder
	if err := RenderHTMLFromJSON(&page, b2); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"<h2>Pipelines</h2>", "alloy-apps", "<b>unmapped</b>", "claimed by several pipelines", `{app=&#34;r&#34;}`, "2.0 MB"} {
		if !strings.Contains(page.String(), s) {
			t.Errorf("HTML lacks %q", s)
		}
	}
}

func TestOverflowReport(t *testing.T) {
	in := Input{
		Scan: Scan{ID: 1, StartedAt: time.Date(2026, 11, 16, 1, 0, 0, 0, time.UTC), Currency: "USD"},
		Signals: []graph.Signal{
			{ID: "prom:metric:a", Kind: graph.KindMetric, Name: "a", Source: "prom", Class: "candidate"},
			{ID: "prom:metric:b", Kind: graph.KindMetric, Name: "b", Source: "prom", Class: "candidate"},
		},
		Costs: []graph.Cost{{SignalID: "prom:metric:a", MonthlyCost: 10}, {SignalID: "prom:metric:b", MonthlyCost: 4}},
		Scores: []graph.Score{
			{SignalID: "prom:metric:a", Confidence: 1, Priority: 10},
			{SignalID: "prom:metric:b", Confidence: 1, Priority: 4},
		},
		Sources: []graph.SourceCoverage{{Source: scan.SourceOverflow, Configured: true, Coverage: 1,
			Gap: "a: 1 overflow series (otel.metric.overflow): real cardinality is higher than shown, cost is a floor; capped labels customer_id"}},
		OverflowFindings: []graph.OverflowFinding{
			{Signal: "prom:metric:a", Series: 1, Capped: []string{"customer_id"}, Readers: []string{"qlog:prom:x\tcustomer_id"}},
		},
	}
	r := Build(in, 0)
	if r.Totals.Overflow != 1 || len(r.Overflow) != 1 {
		t.Fatalf("overflow %+v, total %d", r.Overflow, r.Totals.Overflow)
	}
	o := r.Overflow[0]
	if o.Metric != "a" || o.Series != 1 || len(o.Readers) != 1 || o.Readers[0].Consumer != "qlog:prom:x" || o.Readers[0].Labels[0] != "customer_id" || o.Detail == "" || o.Fix == "" {
		t.Errorf("row %+v", o)
	}
	for _, rec := range r.Recommendations {
		floor := rec.Signal.ID == "prom:metric:a"
		gap := slices.ContainsFunc(rec.Evidence.Gaps, func(g string) bool { return strings.Contains(g, "overflow series") })
		if rec.CostFloor != floor || gap != floor {
			t.Errorf("%s: cost floor %v, overflow gap %v", rec.Signal.ID, rec.CostFloor, gap)
		}
	}
	if !slices.ContainsFunc(r.Gaps, func(g Gap) bool { return g.Kind == GapOverflow }) {
		t.Errorf("header gaps %+v: want an overflow gap", r.Gaps)
	}
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var page strings.Builder
	if err := RenderHTMLFromJSON(&page, b); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(page.String(), "Overflow series") || !strings.Contains(page.String(), "at least") {
		t.Error("HTML lacks the overflow section or the cost floor")
	}
}

// Label drop safety (S6 item 7): off by default; held when unchecked or
// when series merge on a metric that can't be summed; a labeldrop only
// when every series stays unique.
func TestLabelDropSafety(t *testing.T) {
	cases := []struct {
		name    string
		on      bool
		cost    graph.Cost
		held    string
		removal string
	}{
		{"off", false, graph.Cost{MergesKnown: true}, HeldLabelDropsOff, ""},
		{"unchecked", true, graph.Cost{}, HeldLabelUnknown, ""},
		{"gauge merges", true, graph.Cost{Merges: 4, MergesKnown: true}, HeldLabelMerges, ""},
		{"counter merges", true, graph.Cost{Merges: 4, MergesKnown: true, Summable: true}, "", "aggregate"},
		{"unique", true, graph.Cost{MergesKnown: true}, "", "labeldrop"},
		{"unique gauge", true, graph.Cost{MergesKnown: true, ActiveSeries: 9}, "", "labeldrop"},
	}
	for _, c := range cases {
		in := fixture()
		in.LabelDrops = c.on
		for i := range in.Costs {
			if in.Costs[i].SignalID == "prom:label:kept:pod" {
				mc := c.cost
				mc.SignalID, mc.MonthlyCost = in.Costs[i].SignalID, in.Costs[i].MonthlyCost
				in.Costs[i] = mc
			}
		}
		r := Build(in, 0)
		rec, ok := byID(r)["label_removal:prom:label:kept:pod"]
		switch {
		case c.held != "" && (ok || r.Held[c.held] != 1):
			t.Errorf("%s: recommended %v, held %v; want held %s", c.name, ok, r.Held, c.held)
		case c.held == "" && (!ok || rec.Removal != c.removal):
			t.Errorf("%s: recommended %v, removal %q; want %s", c.name, ok, rec.Removal, c.removal)
		}
	}
}

// ALERTS, ALERTS_FOR_STATE and every recording rule's output are held, never
// dropped, and so are their labels (issue #228): by the rule when tvt read
// it, by the colon in the name when it runs on a server tvt didn't scan. The
// rules section says to remove a rule nothing reads.
func TestRuleOutputsAreHeld(t *testing.T) {
	in := fixture()
	in.LabelDrops = true
	metrics := []struct {
		id, name string
		held     bool
	}{
		{"prom:metric:ALERTS", "ALERTS", true},
		{"prom:metric:ALERTS_FOR_STATE", "ALERTS_FOR_STATE", true},
		{"prom:metric::node_memory_MemAvailable_bytes:sum", ":node_memory_MemAvailable_bytes:sum", true},
		{"prom:metric:job:shop_cache_hit_ratio:5m", "job:shop_cache_hit_ratio:5m", true}, // rule read
		{"prom:metric:shop_hit_ratio", "shop_hit_ratio", true},                           // rule read, no colon in the name
		{"prom:metric:shop_plain", "shop_plain", false},
	}
	add := func(id string, kind graph.SignalKind, name, parent string) {
		in.Signals = append(in.Signals, graph.Signal{ID: id, Kind: kind, Name: name, Parent: parent, Source: "prom", Class: "candidate"})
		in.Scores = append(in.Scores, graph.Score{SignalID: id, MonthlyCost: 50, Strongest: "none", Confidence: 0.9, Priority: 45})
		in.Costs = append(in.Costs, graph.Cost{SignalID: id, MonthlyCost: 50})
	}
	for _, m := range metrics {
		add(m.id, graph.KindMetric, m.name, "")
	}
	// A label of ALERTS, and of a metric tvt keeps (so the label isn't
	// covered by a drop of its metric): both rule outputs, both held.
	add("prom:label:ALERTS:alertstate", graph.KindLabel, "alertstate", "ALERTS")
	add("prom:label:a:b:instance", graph.KindLabel, "instance", "a:b")
	in.Consumers = append(in.Consumers, graph.Consumer{ID: "rule:prom:a/shop-recording/job:shop_cache_hit_ratio:5m", Kind: graph.ConsumerRecordingRule, Name: "job:shop_cache_hit_ratio:5m"},
		graph.Consumer{ID: "rule:prom:a/shop-recording/shop_hit_ratio", Kind: graph.ConsumerRecordingRule, Name: "shop_hit_ratio"})

	r := Build(in, 0)
	got := byID(r)
	for _, m := range metrics {
		if _, ok := got["drop:"+m.id]; ok == m.held {
			t.Errorf("%s: recommended %v, want %v", m.name, ok, !m.held)
		}
	}
	for _, id := range []string{"prom:label:ALERTS:alertstate", "prom:label:a:b:instance"} {
		if _, ok := got["label_removal:"+id]; ok {
			t.Errorf("%s was recommended for removal", id)
		}
	}
	if r.Held[HeldRuleOutput] != 7 {
		t.Errorf("held = %v, want 7 %s", r.Held, HeldRuleOutput)
	}
	if _, ok := got["drop:prom:metric:unread"]; !ok {
		t.Error("an ordinary unread metric is no longer recommended")
	}
}

// What v0.1.1 said about 49 metrics of a scan with no price card (issue
// #228): "only on dashboards nobody viewed", from a {handler="$handler"}
// panel that names none of them, "saves 0.00 a month", the first 50 by name.
func TestGuessedReadersAndNoPriceCard(t *testing.T) {
	in := Input{Scan: Scan{ID: 1, StartedAt: time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC), WindowDays: 30, LogCoverage: 1}}
	in.Consumers = []graph.Consumer{{ID: "panel:1:d:1", Kind: graph.ConsumerDashboardPanel, Name: "Old / panel"}}
	for _, m := range []struct {
		name    string
		series  int64
		assumed bool
	}{{"agroal_small", 2, true}, {"alloy_named", 5, false}, {"zookeeper_large", 900, true}} {
		id := "prom:metric:" + m.name
		in.Signals = append(in.Signals, graph.Signal{ID: id, Kind: graph.KindMetric, Name: m.name, Source: "prom", Class: "candidate"})
		in.Scores = append(in.Scores, graph.Score{SignalID: id, Strongest: "stale_dashboard", UsageWeight: 0.5, Confidence: 0.95})
		in.Costs = append(in.Costs, graph.Cost{SignalID: id, ActiveSeries: m.series})
		in.References = append(in.References, graph.Reference{SignalID: id, ConsumerID: "panel:1:d:1", Evidence: graph.EvidenceObserved, Assumed: m.assumed})
	}
	r := Build(in, 2)
	if len(r.Recommendations) != 2 || r.Recommendations[0].Signal.Name != "zookeeper_large" || r.Recommendations[1].Signal.Name != "alloy_named" {
		t.Fatalf("want the two with the most series, largest first: %+v", r.Recommendations)
	}
	guess, named := r.Recommendations[0], r.Recommendations[1]
	for _, c := range []struct {
		got, want string
	}{
		{guess.Claim, "nothing is known to read metric zookeeper_large (dashboards nobody viewed might"},
		{guess.Claim, "dropping it removes 900 active series (no price card"},
		{guess.CheapestCheck, `whether "Old / panel" reads zookeeper_large: tvt couldn't tell`},
		{named.Claim, "metric alloy_named was only on dashboards nobody viewed"},
		{named.CheapestCheck, `whether "Old / panel" still needs alloy_named`},
	} {
		if !strings.Contains(c.got, c.want) {
			t.Errorf("%q\nlacks %q", c.got, c.want)
		}
	}
	// A card that prices it at nothing is a price, not a missing one.
	in.Scan.PriceCard, in.Scan.Currency = "card", "USD"
	if got := Build(in, 1).Recommendations[0].Claim; !strings.Contains(got, "saves 0.00 USD a month") {
		t.Errorf("with a price card: %q", got)
	}
}
