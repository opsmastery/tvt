package agenttel

import (
	"bytes"
	"compress/gzip"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/opsmastery/tvt/internal/testutil"
	"github.com/opsmastery/tvt/pkg/collect"
)

func fixture() string { return filepath.Join(testutil.Testdata, "agenttel", "agent-telemetry.jsonl") }

// TestRead: tool calls on spans and on log events become agent queries;
// a call seen as both counts once; calls with no query, other events and
// calls before the window are left out; a capped argument still yields
// what it spells out, and is counted.
func TestRead(t *testing.T) {
	since := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	res, err := (&Log{Paths: []string{fixture()}}).Read(context.Background(), since)
	if err != nil {
		t.Fatal(err)
	}
	at := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	want := []collect.LoggedQuery{
		{Source: Source, Language: "promql", Expr: "sum by (operation) (rate(shop_cart_operations_total[5m]))", At: at("2026-11-12T10:00:05Z"), Actor: "coding-agent", Agent: "coding-agent"},
		{Source: Source, Language: "logql", Expr: `{service_name="checkout"} |= "timeout"`, At: at("2026-11-12T10:01:00Z"), Actor: "coding-agent", Agent: "coding-agent"},
		{Source: Source, Language: "promql", Expr: `histogram_quantile(0.99, sum by (le) (rate(http_server_request_duration_seconds_bucket{service="chec`, At: at("2026-11-12T10:03:00Z"), Actor: "coding-agent", Agent: "coding-agent"},
		{Source: Source, Language: "logql", Expr: `{app="shop", level="error"}`, At: at("2026-11-13T15:30:00Z"), Actor: "dev-agent", Agent: "dev-agent"},
	}
	if !reflect.DeepEqual(res.Queries, want) {
		t.Errorf("queries:\ngot  %+v\nwant %+v", res.Queries, want)
	}
	// call-1 (span and log event), call-2, call-3 (no query), call-4
	// (capped), toolu_9; not the old call, the chat span or the decision.
	if res.ToolCalls != 5 || res.Capped != 1 {
		t.Errorf("tool calls %d, capped %d; want 5 and 1", res.ToolCalls, res.Capped)
	}
	if want := []string{"coding-agent", "dev-agent"}; !reflect.DeepEqual(res.Agents, want) {
		t.Errorf("agents %v, want %v", res.Agents, want)
	}
}

// TestReadGzipAndErrors: .gz files read the same; a file with no OTLP
// line is an error (a wrong path must not look like an idle agent), and
// so is a pattern that matches nothing.
func TestReadGzipAndErrors(t *testing.T) {
	dir := t.TempDir()
	raw, err := os.ReadFile(fixture())
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	zw.Write(raw)
	zw.Close()
	gz := filepath.Join(dir, "a.jsonl.gz")
	if err := os.WriteFile(gz, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := (&Log{Paths: []string{gz}}).Read(context.Background(), time.Time{})
	if err != nil || len(res.Queries) != 5 {
		t.Fatalf("gzip: %d queries, %v; want 5 (the old call too, with no window)", len(res.Queries), err)
	}
	bad := filepath.Join(dir, "query.log")
	os.WriteFile(bad, []byte("level=info msg=\"not otlp\"\n"), 0o600)
	if _, err := (&Log{Paths: []string{bad}}).Read(context.Background(), time.Time{}); err == nil {
		t.Error("a file with no OTLP line read without an error")
	}
	if _, err := (&Log{Paths: []string{filepath.Join(dir, "missing-*.jsonl")}}).Read(context.Background(), time.Time{}); err == nil {
		t.Error("a pattern matching nothing read without an error")
	}
}

// FuzzRead: any file reads without a panic, and every query it yields
// has text, a language tvt resolves and an agent.
func FuzzRead(f *testing.F) {
	raw, err := os.ReadFile(fixture())
	if err != nil {
		f.Fatal(err)
	}
	f.Add(raw)
	for _, g := range testutil.Garbage {
		f.Add(g)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		path := filepath.Join(t.TempDir(), "a.jsonl")
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		res, err := (&Log{Paths: []string{path}}).Read(context.Background(), time.Time{})
		if err != nil {
			return
		}
		for _, q := range res.Queries {
			if q.Expr == "" || q.Agent == "" || (q.Language != "promql" && q.Language != "logql") {
				t.Fatalf("bad query %+v", q)
			}
		}
	})
}
