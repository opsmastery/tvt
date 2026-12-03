package scan

import (
	"testing"
	"time"

	"github.com/opsmastery/tvt/pkg/collect"
)

// An ad hoc query whose selector names no metric, such as
// topk(8, count by (__name__) ({job="shop"})), is assumed to read every
// metric when the backend didn't resolve it. That guess protects (unknown
// means used), but it is not evidence that an incident-critical signal is
// read: those stay dormant, never drop candidates. Live lab, Dec 3: one
// such query turned 405 dormant signals into drop recommendations.
func TestAssumedAdhocReadKeepsDormant(t *testing.T) {
	at := start.Add(-time.Hour)
	q := func(expr string) collect.LoggedQuery {
		return collect.LoggedQuery{Source: "prometheus", Language: "promql", Expr: expr, At: at, Client: "192.168.127.1"}
	}
	base := func() Inputs {
		in := baseInputs()
		in.Metrics = append(in.Metrics,
			collect.MetricCardinality{Metric: "node_network_receive_errs_total", ActiveSeries: 4},
			collect.MetricCardinality{Metric: "shop_queue_backlog", ActiveSeries: 1},
		)
		return in
	}
	classes := func(t *testing.T, in Inputs) map[string][2]string {
		t.Helper()
		out, err := Build(in)
		if err != nil {
			t.Fatal(err)
		}
		m := map[string][2]string{}
		for _, s := range out.Signals {
			m[s.ID] = [2]string{s.Class, s.Dormant}
		}
		return m
	}
	errs, backlog, load := "prom:metric:node_network_receive_errs_total", "prom:metric:shop_queue_backlog", "prom:metric:node_load1"

	t.Run("unresolved label-only selector", func(t *testing.T) {
		in := base()
		in.Queries = []collect.LoggedQuery{q(`topk(8, count by (__name__) ({job="shop"}))`)}
		got := classes(t, in)
		for id, want := range map[string][2]string{
			errs:    {"dormant", "error signal"},
			backlog: {"dormant", "queue-depth signal"},
			load:    {"candidate", ""}, // not incident-critical: ranked as before
		} {
			if got[id] != want {
				t.Errorf("%s: class %v, want %v", id, got[id], want)
			}
		}
		// The guess is still recorded: tvt why and the report list it.
		out, _ := Build(in)
		var assumed bool
		for _, r := range out.References {
			if r.SignalID == errs && r.Assumed {
				assumed = true
			}
		}
		if !assumed {
			t.Errorf("%s: the assumed ad hoc reference is gone", errs)
		}
	})

	t.Run("resolved by the backend", func(t *testing.T) {
		in := base()
		in.Queries = []collect.LoggedQuery{q(`topk(8, count by (__name__) ({job="shop"}))`)}
		in.SelectorMetrics = map[string][]string{`{job="shop"}`: {"shop_cart_operations_total", "shop_queue_backlog"}}
		out, err := Build(in)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range out.References {
			if r.SignalID == errs {
				t.Errorf("%s: referenced by %s, but {job=\"shop\"} doesn't select it", errs, r.ConsumerID)
			}
		}
		got := classes(t, in)
		if got[errs] != [2]string{"dormant", "error signal"} {
			t.Errorf("%s: class %v, want dormant", errs, got[errs])
		}
		// An exact read, resolved by the backend: read ad hoc, a candidate.
		if got[backlog] != [2]string{"candidate", ""} {
			t.Errorf("%s: class %v, want candidate", backlog, got[backlog])
		}
	})

	t.Run("named ad hoc read", func(t *testing.T) {
		in := base()
		in.Queries = []collect.LoggedQuery{q(`rate(node_network_receive_errs_total[5m])`)}
		if got := classes(t, in)[errs]; got != [2]string{"candidate", ""} {
			t.Errorf("%s: class %v, want candidate (read ad hoc by name)", errs, got)
		}
	})
}
