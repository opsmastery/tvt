package main

import (
	"slices"
	"testing"

	"github.com/opsmastery/tvt/pkg/collect"
	"github.com/opsmastery/tvt/pkg/scan"
)

// Logged queries' label-only selectors are resolved too, after the rules'
// and panels' (live lab, Dec 3: an ad hoc topk(8, count by (__name__)
// ({job="shop"})) was read as every metric).
func TestLabelOnlySelectorsIncludeQueryLogs(t *testing.T) {
	in := scan.Inputs{
		Rules: []collect.Rule{{Language: "promql", Expr: `sum(rate({asserts_metric_request="total"}[5m]))`}},
		Dashboards: []collect.Dashboard{{Panels: []collect.Panel{{Queries: []collect.PanelQuery{
			{DatasourceType: "prometheus", Expr: `count({job="node"})`},
		}}}}},
		Queries: []collect.LoggedQuery{
			{Language: "promql", Expr: `topk(8, count by (__name__) ({job="shop"}))`},
			{Language: "promql", Expr: `count({job="node"})`}, // already listed
			{Language: "promql", Expr: `up`},                  // names a metric
			{Language: "logql", Expr: `{job="loki"}`},         // not PromQL
		},
	}
	got := labelOnlySelectors(in)
	want := []string{`{asserts_metric_request="total"}`, `{job="node"}`, `{job="shop"}`}
	if !slices.Equal(got, want) {
		t.Errorf("selectors %q, want %q", got, want)
	}
}
