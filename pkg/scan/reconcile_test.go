package scan

import (
	"math"
	"testing"

	"github.com/opsmastery/tvt/pkg/graph"
)

func TestReconcile(t *testing.T) {
	for _, c := range []struct {
		name                           string
		billed, attributed, tol        float64
		within                         bool
		unattributed, unattributedCost float64
	}{
		{"exact", 1000, 1000, 0, true, 0, 0},
		{"just inside the default", 1000, 950, 0, true, 50, 0.1},
		{"just outside the default", 1000, 949, 0, false, 51, 0.102},
		{"over-attributed inside", 1000, 1050, 0, true, -50, -0.1},
		{"over-attributed outside", 1000, 1051, 0, false, -51, -0.102},
		{"a wider tolerance from tvt.yaml", 1000, 800, 0.2, true, 200, 0.4},
		{"a tighter one", 1000, 980, 0.01, false, 20, 0.04},
		{"nothing attributed", 1000, 0, 0, false, 1000, 2},
		{"nothing billed, nothing attributed", 0, 0, 0, true, 0, 0},
		{"nothing billed, something attributed", 0, 5, 0, false, -5, -0.01},
		{"a tolerance that is no share falls back", 1000, 949, 7, false, 51, 0.102},
	} {
		got := Reconcile(graph.Reconciliation{Billed: c.billed, Attributed: c.attributed, Tolerance: c.tol}, 0.002)
		if got.Within != c.within || got.Unattributed != c.unattributed || math.Abs(got.UnattributedCost-c.unattributedCost) > 1e-12 {
			t.Errorf("%s: within %v, unattributed %v costing %v; want %v, %v, %v", c.name, got.Within, got.Unattributed, got.UnattributedCost, c.within, c.unattributed, c.unattributedCost)
		}
		if got.Tolerance <= 0 || got.Tolerance > 1 {
			t.Errorf("%s: tolerance stored as %v", c.name, got.Tolerance)
		}
	}
	if got := Reconcile(graph.Reconciliation{Billed: 10, Attributed: 4}, 0); got.UnattributedCost != 0 || got.Unattributed != 6 {
		t.Errorf("without a price: %+v", got)
	}
}
