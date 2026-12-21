package thanos

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/opsmastery/tvt/pkg/collect"
)

var fixtureNow = func() time.Time { return time.Date(2026, 12, 18, 23, 0, 0, 0, time.UTC) }

// The fixtures are Thanos v0.39.2's own log (Dec 18, 2026): a query
// frontend in front of a Prometheus, run with
// --query-frontend.log-queries-longer-than=-1s,
// --query-frontend.force-query-stats and
// --query-frontend.slow-query-logs-user-header=X-Grafana-User, once with
// --log.format=logfmt and once with json. Through each: a Grafana panel
// query_range with dashboard headers, an Explore instant query, a script's
// POST with basic auth, a labels and a series call, and tvt's probe.
func TestThanosQueryLogFixtures(t *testing.T) {
	want := []collect.LoggedQuery{
		{Source: Source, Expr: "sum by (job) (rate(prometheus_http_requests_total[5m]))", Language: "promql",
			Actor: "admin", Client: "172.22.0.5", DashboardUID: "shop-overview", PanelID: 4},
		{Source: Source, Expr: `up{job="prometheus", instance=~".+"}`, Language: "promql",
			Actor: "alice", Client: "172.22.0.5", Samples: 1, Instant: true},
		// remote_user comes from the header, so basic auth isn't logged.
		{Source: Source, Expr: `topk(5, count by (__name__) ({job="prometheus"}))`, Language: "promql",
			Client: "172.22.0.5", Samples: 581, Instant: true},
	}
	for _, file := range []string{"query-frontend.log", "query-frontend.json.log"} {
		l := &QueryLog{Paths: []string{filepath.Join("testdata", file)}, Now: fixtureNow}
		got, err := l.Queries(context.Background(), time.Time{})
		if err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		if len(got) != len(want) {
			t.Fatalf("%s: got %d queries, want %d: %+v", file, len(got), len(want), got)
		}
		for i := range want {
			g := got[i]
			if g.At.IsZero() {
				t.Errorf("%s: query %d has no time", file, i)
			}
			g.At = time.Time{}
			if g != want[i] {
				t.Errorf("%s: query %d\n got  %+v\n want %+v", file, i, g, want[i])
			}
		}
		if seen, err := l.ProbeSeen(context.Background(), "0f1e2d3c4b5a6978"); err != nil || !seen {
			t.Errorf("%s: ProbeSeen = %v, %v", file, seen, err)
		}
		if seen, _ := l.ProbeSeen(context.Background(), "ffff"); seen {
			t.Errorf("%s: saw a probe that wasn't sent", file)
		}
		// The log starts 50 minutes before now: a day's window is 3.5% covered.
		cov, err := l.Coverage(context.Background(), fixtureNow().Add(-24*time.Hour))
		if err != nil || cov < 0.03 || cov > 0.04 {
			t.Errorf("%s: Coverage = %v, %v, want about 0.035", file, cov, err)
		}
		// since filters by time.
		if got, _ := l.Queries(context.Background(), fixtureNow()); len(got) != 0 {
			t.Errorf("%s: %d queries after now", file, len(got))
		}
	}
}

// A file that isn't a Thanos log, and a frontend logging query stats
// without slow queries, are errors, never an empty log.
func TestThanosQueryLogErrors(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	statsOnly := write("stats.log", `ts=2026-12-18T22:10:40.4Z caller=handler.go:255 level=info msg="query stats" component=query-frontend method=GET path=/api/v1/query param_query="up"`+"\n")
	notThanos := write("other.log", "hello\nworld\n")
	empty := write("empty.log", "")
	for _, c := range []struct {
		path, want string
	}{
		{statsOnly, "log-queries-longer-than=-1s"},
		{notThanos, "no line parsed as a Thanos log line"},
	} {
		_, err := (&QueryLog{Paths: []string{c.path}, Now: fixtureNow}).Queries(context.Background(), time.Time{})
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err %v, want %q", filepath.Base(c.path), err, c.want)
		}
	}
	if got, err := (&QueryLog{Paths: []string{empty}, Now: fixtureNow}).Queries(context.Background(), time.Time{}); err != nil || len(got) != 0 {
		t.Errorf("empty file: %v, %v", got, err)
	}
}

func TestClientIP(t *testing.T) {
	for in, want := range map[string]string{
		"172.22.0.5:47912":       "172.22.0.5",
		"[::ffff:10.0.0.9]:8080": "10.0.0.9",
		"[2001:db8::1]:443":      "2001:db8::1",
		"10.0.0.7":               "10.0.0.7",
		"":                       "",
		"-":                      "",
	} {
		if got := clientIP(in); got != want {
			t.Errorf("clientIP(%q) = %q, want %q", in, got, want)
		}
	}
}
