package scan

import (
	"math"

	"github.com/opsmastery/tvt/pkg/graph"
)

// DefaultReconcileTolerance is the share of a capability's billed total
// tvt's attribution may differ from it by and still reconcile, when
// tvt.yaml reconcile_tolerance is unset.
const DefaultReconcileTolerance = 0.05

// ReconcileTolerance is t, or the default when t isn't a share above 0.
func ReconcileTolerance(t float64) float64 {
	if t > 0 && t <= 1 {
		return t
	}
	return DefaultReconcileTolerance
}

// Reconciles reports whether attributed is within tolerance, a share of
// billed, of billed. Nothing reconciles with a bill of nothing but
// nothing.
func Reconciles(billed, attributed, tolerance float64) bool {
	if billed <= 0 {
		return attributed == 0
	}
	return math.Abs(billed-attributed) <= ReconcileTolerance(tolerance)*billed
}

// Reconcile compares what tvt attributed in one capability with its
// billed total over the same days. price is the capability's unit price,
// 0 when the scan has none. The remainder is never spread over signals:
// it is reported.
func Reconcile(r graph.Reconciliation, price float64) graph.Reconciliation {
	r.Tolerance = ReconcileTolerance(r.Tolerance)
	r.Unattributed = r.Billed - r.Attributed
	r.Within = Reconciles(r.Billed, r.Attributed, r.Tolerance)
	r.UnattributedCost = 0
	if price > 0 {
		r.UnattributedCost = r.Unattributed * price
	}
	return r
}
