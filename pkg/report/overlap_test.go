package report

import (
	"strings"
	"testing"

	"github.com/opsmastery/tvt/pkg/graph"
)

func TestOverlappingAlerts(t *testing.T) {
	in := Input{Scan: Scan{StartedAt: at, WindowDays: 30}}
	add := func(id, name, expr, by string, kind graph.ConsumerKind) {
		in.Consumers = append(in.Consumers, graph.Consumer{ID: "rule:" + id, Kind: kind, Name: name, Expr: expr, EvaluatedBy: by})
		in.RuleCosts = append(in.RuleCosts, graph.RuleCost{ConsumerID: "rule:" + id})
	}
	add("prometheus:a", "AnyQueue", `queue_depth > 100`, "", graph.ConsumerAlertRule)
	add("prometheus:b", "Payments", `queue_depth{queue="payments"} > 50`, "", graph.ConsumerAlertRule)
	add("prometheus:c", "PaymentsEU", `queue_depth{queue="payments", region="eu"} > 20`, "", graph.ConsumerAlertRule)
	add("prometheus:d", "Refunds", `queue_depth{queue="refunds"} > 50`, "", graph.ConsumerAlertRule)
	add("prometheus:h", "RetriesEU", `queue_depth{queue="retries", region="eu"} > 5`, "", graph.ConsumerAlertRule)
	// Not pairs: another ruler, a recording rule, a rule Grafana evaluates.
	add("mimir:e", "OtherRuler", `queue_depth{queue="x"} > 1`, "", graph.ConsumerAlertRule)
	add("prometheus:f", "queue:depth", `queue_depth{queue="y"}`, "", graph.ConsumerRecordingRule)
	add("grafana:g", "Managed", `queue_depth{queue="z"} > 1`, "grafana", graph.ConsumerAlertRule)

	r := Build(in, 0)
	got := map[string]RuleFinding{}
	for i, x := range r.Rules {
		for _, f := range x.Findings {
			if f.Kind != RuleOverlapsSpecific {
				t.Errorf("%s: finding %s", x.Name, f.Kind)
			}
			if i > 1 {
				t.Errorf("%s has a finding but is row %d", x.Name, i)
			}
			got[x.Name] = f
		}
	}
	if len(got) != 2 || r.Totals.RuleFindings != 2 {
		t.Fatalf("findings on %v (total %d), want AnyQueue and Payments", got, r.Totals.RuleFindings)
	}
	any := got["AnyQueue"]
	for _, s := range []string{`Payments {queue="payments"}`, `PaymentsEU {queue="payments", region="eu"}`, `Refunds {queue="refunds"}`} {
		if !strings.Contains(any.Detail, s) {
			t.Errorf("detail %q doesn't name %s", any.Detail, s)
		}
	}
	for _, s := range []string{`add queue!="payments", queue!="refunds" to every selector`, `no single matcher excludes {queue="retries", region="eu"}: leave`} {
		if !strings.Contains(any.Fix, s) {
			t.Errorf("fix %q lacks %q", any.Fix, s)
		}
	}
	if f := got["Payments"]; !strings.Contains(f.Fix, `add region!="eu"`) {
		t.Errorf("Payments: %+v", f)
	}
}
