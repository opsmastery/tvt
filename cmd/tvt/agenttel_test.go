package main

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opsmastery/tvt/internal/testutil"
	"github.com/opsmastery/tvt/pkg/graph"
	"github.com/opsmastery/tvt/pkg/scan"
	"github.com/opsmastery/tvt/pkg/store"
)

// TestScanAgentTelemetry (S15 item 7): with --agent-telemetry, the
// queries agents' tool calls ran are agent reads in the usage graph,
// named for the agent; the source is recorded with a gap for the tool
// call whose arguments a cap cut short, and it doesn't change the log
// coverage that confidence is built on.
func TestScanAgentTelemetry(t *testing.T) {
	setNow(t)
	l := newLab(t, nil)
	db := filepath.Join(t.TempDir(), "tvt.db")
	o := labOptions(l, db)
	var base bytes.Buffer
	if err := runScan(context.Background(), o, env, &base); err != nil {
		t.Fatalf("scan: %v\n%s", err, base.String())
	}
	baseCoverage := latestCoverage(t, db)

	o.AgentTelemetry = stringList{filepath.Join(testutil.Testdata, "agenttel", "agent-telemetry.jsonl")}
	var out bytes.Buffer
	if err := runScan(context.Background(), o, env, &out); err != nil {
		t.Fatalf("scan: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "agent tel    5 tool calls, 4 queries (from coding-agent, dev-agent)") {
		t.Errorf("no agent telemetry line:\n%s", out.String())
	}
	g := readGraph(t, db)
	var agentRead bool
	for _, r := range g.refsTo("prom:metric:shop_cart_operations_total") {
		c := g.consumers[r.ConsumerID]
		if c.Kind == graph.ConsumerAgentQuery && c.Name == "agent coding-agent (its own telemetry)" && r.Actor == "coding-agent" && !r.LastSeen.IsZero() {
			agentRead = true
		}
	}
	if !agentRead {
		t.Error("the coding agent's tool-call query of shop_cart_operations_total isn't an agent read")
	}

	st, err := store.Open(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	info, err := st.LatestScan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	srcs, err := st.Sources(context.Background(), info.ID)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, s := range srcs {
		if s.Source == scan.SourceAgentTelemetry {
			found = true
			if !s.Configured || !strings.HasPrefix(s.Gap, "1 agent tool call had arguments cut short by a cap") {
				t.Errorf("agent telemetry source %+v", s)
			}
		}
	}
	if !found {
		t.Errorf("no %q source in %+v", scan.SourceAgentTelemetry, srcs)
	}
	if got := latestCoverage(t, db); got != baseCoverage {
		t.Errorf("log coverage moved from %v to %v: agent telemetry isn't a usage log", baseCoverage, got)
	}
}

func latestCoverage(t *testing.T, db string) float64 {
	t.Helper()
	st, err := store.Open(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	info, err := st.LatestScan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return info.LogCoverage
}
