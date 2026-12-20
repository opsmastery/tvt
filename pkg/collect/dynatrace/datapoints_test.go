package dynatrace

import (
	"context"
	"strings"
	"testing"
)

func TestMetricDataPoints(t *testing.T) {
	m, c := newMock(t)
	keys := []string{
		"tvt.seed.checkout.cart_value", "tvt.seed.checkout.errors", "tvt.seed.checkout.requests",
		"tvt.seed.classic_only.queue_depth", "tvt.seed.notebook_only.latency_ms", "tvt.seed.probe",
		"tvt.seed.queried_only.cache_hits", "tvt.seed.unused.debug_counter", "tvt.seed.unused.legacy_gauge",
	}
	got, _, err := c.MetricDataPoints(context.Background(), keys, 30)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 9 || got["tvt.seed.unused.debug_counter"] != 6800 || got["tvt.seed.checkout.requests"] != 102 || got["tvt.seed.probe"] != 1 {
		t.Errorf("data points = %v", got)
	}
	q, _ := m.bodies[len(m.bodies)-1]["query"].(string)
	for _, want := range []string{"union: true", "from: now()-9d", "interval: 24h", "sum(`tvt.seed.probe`, rollup: count)"} {
		if !strings.Contains(q, want) {
			t.Errorf("query lacks %q: %s", want, q)
		}
	}
	if m.bodies[len(m.bodies)-1]["defaultScanLimitGbytes"] == nil {
		t.Error("the query set no scan limit")
	}
	// A key that cannot be quoted is refused before anything is sent.
	if _, _, err := c.MetricDataPoints(context.Background(), []string{"a`b"}, 9); err == nil {
		t.Error("a key with a backtick was accepted")
	}
	if !BuiltIn("dt.host.cpu.usage") || BuiltIn("tvt.seed.probe") {
		t.Error("BuiltIn")
	}
}
