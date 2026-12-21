package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/opsmastery/tvt/pkg/collect"
	"github.com/opsmastery/tvt/pkg/graph"
	"github.com/opsmastery/tvt/pkg/score"
	"github.com/opsmastery/tvt/pkg/store"
)

// thanosLine is one Thanos Query Frontend slow query line (v0.39.2's
// format, pkg/collect/thanos/testdata).
func thanosLine(at time.Time, query string) string {
	return fmt.Sprintf(`ts=%s caller=handler.go:219 level=info org_id=anonymous msg="slow query detected" method=GET host=thanos:9090 path=/api/v1/query remote_user=ops remote_addr=10.89.0.31:51234 time_taken=1.2ms grafana_dashboard_uid=- grafana_panel_id=- trace_id=- param_query=%s peak_samples=10 total_samples_loaded=10`+"\n",
		at.UTC().Format(time.RFC3339Nano), strconv.Quote(query))
}

// thanosProbeSink answers tvt's probe like Thanos Query Frontend and logs
// the marker the way it does.
func thanosProbeSink(t *testing.T, log string, n *atomic.Int32) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("query")
		if _, ok := collect.ProbeNonce(q); !ok {
			t.Errorf("Thanos got %q, not a probe marker", q)
		}
		n.Add(1)
		f, err := os.OpenFile(log, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Error(err)
			return
		}
		fmt.Fprint(f, thanosLine(scanNow(), q))
		f.Close()
		fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
	}
}

// unreadCandidate is a lab candidate metric no logged query names (sweeps
// such as count by (__name__) read every metric), from a scan without
// Thanos.
func unreadCandidate(t *testing.T) string {
	t.Helper()
	db := filepath.Join(t.TempDir(), "tvt.db")
	var out bytes.Buffer
	if err := runScan(context.Background(), labOptions(newLab(t, nil), db), env, &out); err != nil {
		t.Fatalf("scan: %v\n%s", err, out.String())
	}
	g := readGraph(t, db)
	read := map[string]bool{}
	for _, r := range g.refs {
		if strings.HasPrefix(r.ConsumerID, "qlog:") && !r.Sweep && !r.Assumed {
			read[r.SignalID] = true
		}
	}
	var ids []string
	for id, s := range g.signals {
		if s.Kind == graph.KindMetric && s.Class == string(score.ClassCandidate) && !read[id] && !strings.Contains(s.Name, "ALERTS") {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		t.Fatal("the lab has no candidate metric without a logged read")
	}
	sort.Strings(ids)
	return ids[0]
}

// Behind Thanos, reads that go through Thanos Query Frontend never reach
// the Prometheus query log (issue #228). With --thanos-query-log they are
// reads, and tvt's probe through --thanos proves the log.
func TestScanThanosQueryLog(t *testing.T) {
	setNow(t)
	id := unreadCandidate(t)
	name := strings.TrimPrefix(id, "prom:metric:")

	dir := t.TempDir()
	log := filepath.Join(dir, "thanos.log")
	if err := os.WriteFile(log, []byte(thanosLine(scanNow().Add(-time.Hour), "sum(rate("+name+"[5m]))")), 0o600); err != nil {
		t.Fatal(err)
	}
	probes := &atomic.Int32{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/query" {
			t.Errorf("Thanos got %s; tvt only sends it the probe", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		thanosProbeSink(t, log, probes)(w, r)
	}))
	t.Cleanup(srv.Close)

	l := newLab(t, nil)
	db := filepath.Join(dir, "tvt.db")
	o := labOptions(l, db)
	o.Thanos, o.ThanosQueryLogs = srv.URL, stringList{log}
	var out bytes.Buffer
	if err := runScan(context.Background(), o, env, &out); err != nil {
		t.Fatalf("scan: %v\n%s", err, out.String())
	}
	if probes.Load() != 1 || l.probes.Load() != 1 {
		t.Errorf("probes: thanos %d, prometheus %d; want 1 each", probes.Load(), l.probes.Load())
	}
	if !strings.Contains(out.String(), "thanos log") {
		t.Errorf("output has no thanos log line:\n%s", out.String())
	}
	src := scanSources(t, db)[sourceThanosQuery]
	if !src.Configured || src.Gap != "" || src.Coverage <= 0 {
		t.Errorf("thanos query log %+v, want proven", src)
	}

	g := readGraph(t, db)
	var readers []string
	for _, r := range g.refs {
		if r.SignalID == id && strings.HasPrefix(r.ConsumerID, "qlog:thanos:") {
			c := g.consumers[r.ConsumerID]
			if c.Kind != graph.ConsumerAdhocQuery || c.Name != "ad hoc thanos query from 10.89.0.31" {
				t.Errorf("reader %+v, want an ad hoc thanos query", c)
			}
			readers = append(readers, r.ConsumerID)
		}
	}
	if len(readers) == 0 {
		t.Errorf("%s has no reader from the Thanos log", id)
	}
}

// A Thanos log tvt can't prove, or --thanos with no log, covers nothing:
// every Prometheus candidate is held, since its reads could have gone
// through Thanos unseen.
func TestScanThanosUnprovenHoldsProm(t *testing.T) {
	setNow(t)
	dir := t.TempDir()
	log := filepath.Join(dir, "thanos.log")
	if err := os.WriteFile(log, []byte(thanosLine(scanNow().Add(-time.Hour), "up")), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, set := range map[string]func(*scanOptions){
		"log without --thanos": func(o *scanOptions) { o.ThanosQueryLogs = stringList{log} },
		"--thanos without log": func(o *scanOptions) { o.Thanos = "http://thanos.invalid:9090" },
	} {
		t.Run(name, func(t *testing.T) {
			db := filepath.Join(t.TempDir(), "tvt.db")
			o := labOptions(newLab(t, nil), db)
			set(&o)
			var out bytes.Buffer
			if err := runScan(context.Background(), o, env, &out); err != nil {
				t.Fatalf("scan: %v\n%s", err, out.String())
			}
			src := scanSources(t, db)[sourceThanosQuery]
			if src.Coverage != 0 {
				t.Errorf("thanos query log %+v, want no coverage", src)
			}
			var prom int
			for id, s := range assertScores(t, db) {
				if !strings.HasPrefix(id, "prom:") {
					continue
				}
				prom++
				if s.Held != score.HeldCoverage {
					t.Errorf("%s held %q, want %q", id, s.Held, score.HeldCoverage)
				}
			}
			if prom == 0 {
				t.Fatal("no Prometheus candidate scored")
			}
		})
	}
}

func TestValidateThanosNeedsProm(t *testing.T) {
	for _, o := range []scanOptions{
		{Grafana: "http://g", Mimir: "http://m", Thanos: "http://t", DB: "x", Window: 30},
		{Grafana: "http://g", Mimir: "http://m", ThanosQueryLogs: stringList{"t.log"}, DB: "x", Window: 30},
	} {
		if err := o.validate(); err == nil || !strings.Contains(err.Error(), "need --prom") {
			t.Errorf("%+v: err %v, want --prom required", o, err)
		}
	}
	o := scanOptions{Grafana: "http://g", Prom: "http://p", Thanos: "thanos:9090", DB: "x", Window: 30}
	if err := o.validate(); err == nil || !strings.Contains(err.Error(), "--thanos") {
		t.Errorf("bad --thanos URL: err %v", err)
	}
}

// scanSources is the latest scan's evidence sources by name.
func scanSources(t *testing.T, db string) map[string]graph.SourceCoverage {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	info, err := st.LatestScan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	srcs, err := st.Sources(ctx, info.ID)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]graph.SourceCoverage{}
	for _, s := range srcs {
		out[s.Source] = s
	}
	return out
}
