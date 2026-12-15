package main

import (
	"slices"
	"testing"

	"github.com/opsmastery/tvt/pkg/collect"
	"github.com/opsmastery/tvt/pkg/scan"
)

// Logged queries' label-only selectors are resolved too, after the rules'
// and dashboards' (live lab, Dec 3: an ad hoc topk(8, count by (__name__)
// ({job="shop"})) was read as every metric).
func TestLabelOnlySelectorsIncludeQueryLogs(t *testing.T) {
	in := scan.Inputs{
		Rules: []collect.Rule{{Language: "promql", Expr: `sum(rate({asserts_metric_request="total"}[5m]))`}},
		Dashboards: []collect.Dashboard{{Panels: []collect.Panel{{Queries: []collect.PanelQuery{
			{DatasourceType: "prometheus", Expr: `count({job="node"})`},
			{DatasourceType: "prometheus", Expr: `rate({handler="$handler"}[5m])`}, // only a variable
		}}}, Variables: []collect.Variable{
			{Type: "query", DatasourceType: "prometheus", Query: `label_values({job="api"}, handler)`},
			{Type: "query", DatasourceType: "loki", Query: `label_values({app="api"}, pod)`}, // not PromQL
			{Type: "custom", DatasourceType: "prometheus", Query: `{job="values"}`},          // values, not a query
		}, Annotations: []collect.Annotation{
			{DatasourceType: "prometheus", Expr: `changes({job="deploys"}[5m])`},
		}}},
		Queries: []collect.LoggedQuery{
			{Language: "promql", Expr: `topk(8, count by (__name__) ({job="shop"}))`},
			{Language: "promql", Expr: `count({job="node"})`}, // already listed
			{Language: "promql", Expr: `up`},                  // names a metric
			{Language: "logql", Expr: `{job="loki"}`},         // not PromQL
		},
	}
	got, unresolvable := labelOnlySelectors(in)
	want := []string{`{asserts_metric_request="total"}`, `{job="api"}`, `{job="deploys"}`, `{job="node"}`, `{job="shop"}`}
	if !slices.Equal(got, want) {
		t.Errorf("selectors %q, want %q", got, want)
	}
	if unresolvable != 1 {
		t.Errorf("%d unresolvable selectors, want 1", unresolvable)
	}
}
