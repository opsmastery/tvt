package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/opsmastery/tvt/pkg/collect/datadog"
)

// The usage CSV is a contract: opsmk prune (the Observability Migration
// Kit) reads what tvt usage writes. testdata/contract/usage holds one
// golden file per vendor, written by the real command at a fixed clock.
// opsmk keeps a copy of each file and runs its reader on it, so a change
// to the header, the columns or a value's format fails here first and
// there once the copy is refreshed. See testdata/contract/usage/README.md.

var updateContract = flag.Bool("update-contract", false, "re-record testdata/contract/usage from this run")

const usageContractDir = "../../testdata/contract/usage"

// usageContractNow is the fixed time of the read.
var usageContractNow = time.Date(2026, 12, 20, 4, 0, 0, 0, time.UTC)

func setUsageNow(t *testing.T, now time.Time) {
	t.Helper()
	old := usageNow
	usageNow = func() time.Time { return now }
	t.Cleanup(func() { usageNow = old })
}

// contractDatadog serves a small made-up account with Audit Trail on, so
// the golden file holds every kind and every source tvt usage writes for
// Datadog. tvt holds no recorded Datadog answers, so the account is made
// up, in the shape of the one the collector's own tests use.
func contractDatadog(t *testing.T) {
	t.Helper()
	ev := func(ts, path string) string {
		return `{"attributes":{"timestamp":"` + ts + `","attributes":{"http":{"url_details":{"path":"` + path + `"}}}}}`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("%s %s: the usage read is GET only", r.Method, r.URL.Path)
			http.Error(w, "read-only", http.StatusMethodNotAllowed)
			return
		}
		q := r.URL.Query()
		switch r.URL.Path {
		case "/api/v1/monitor":
			if q.Get("page") != "0" {
				fmt.Fprint(w, `[]`)
				return
			}
			fmt.Fprint(w, `[
 {"id":1,"name":"alerting","type":"metric alert","overall_state":"Alert","overall_state_modified":"2026-12-19T00:00:00+00:00"},
 {"id":2,"name":"fired last week","type":"metric alert","overall_state":"OK","overall_state_modified":"2026-12-14T01:00:00+00:00"},
 {"id":3,"name":"quiet for months","type":"query alert","overall_state":"OK","overall_state_modified":"2026-08-01T00:00:00.123456+00:00"},
 {"id":7,"name":"no times","type":"query alert","overall_state":"OK"},
 {"id":9,"name":"burn now","type":"slo alert","query":"error_budget(\"slo-c\").over(\"30d\") > 90","overall_state":"Alert","overall_state_modified":"2026-12-20T03:00:00+00:00"}
]`)
		case "/api/v1/dashboard":
			fmt.Fprint(w, `{"dashboards":[{"id":"abc-def","title":"Checkout","created_at":"2026-01-01T00:00:00+00:00"},{"id":"zzz-yyy-xxx","title":"Unopened","created_at":"2026-12-01T00:00:00.5+00:00"}]}`)
		case "/api/v1/dashboard/abc-def":
			fmt.Fprint(w, `{"widgets":[{"definition":{"type":"timeseries"}},{"definition":{"type":"group","widgets":[{"definition":{"type":"slo","slo_id":"slo-a"}}]}}]}`)
		case "/api/v1/dashboard/zzz-yyy-xxx":
			fmt.Fprint(w, `{"widgets":[]}`)
		case "/api/v1/slo":
			fmt.Fprint(w, `{"data":[{"id":"slo-a","name":"Checkout availability","created_at":1767225600},{"id":"slo-b","name":"Search latency","created_at":1767225600},{"id":"slo-c","name":"Login availability"},{"id":"slo-d","name":"Never opened","created_at":1767225600}]}`)
		case "/api/v2/audit/events":
			switch {
			case q.Get("sort") == "timestamp":
				fmt.Fprint(w, `{"data":[{"attributes":{"timestamp":"2026-11-01T00:00:00Z"}}]}`)
			case q.Get("sort") == "-timestamp":
				fmt.Fprint(w, `{"data":[{"attributes":{"timestamp":"2026-11-20T00:00:00Z","attributes":{"asset":{"new_value":{"enabled":true}}}}}]}`)
			default:
				fmt.Fprint(w, `{"data":[`+ev("2026-12-18T00:00:00Z", "/api/v1/dashboard/abc-def")+`,`+ev("2026-12-19T10:00:00Z", "/api/v1/dashboard/abc-def")+`,`+ev("2026-12-17T00:00:00Z", "/api/v1/slo/slo-b/history")+`],"meta":{"page":{}}}`)
			}
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	old := newDatadogClient
	newDatadogClient = func(site, api, app string) (*datadog.Client, error) {
		return &datadog.Client{BaseURL: srv.URL, APIKey: api, AppKey: app, HTTP: srv.Client()}, nil
	}
	t.Cleanup(func() { newDatadogClient = old })
}

// checkUsageGolden compares what the command wrote with the golden file,
// byte for byte, or re-records it with -update-contract.
func checkUsageGolden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join(usageContractDir, name)
	if *updateContract {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("re-recorded %s", path)
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (record it with: go test ./cmd/tvt -run TestUsageContract -update-contract)", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("tvt usage no longer writes %s byte for byte.\ngot:\n%s\nwant:\n%s\n"+
			"opsmk prune reads this file. If the change is meant, re-record with -update-contract, "+
			"say so in the changelog, and refresh the copy in migration-kit in the same pass.", path, got, want)
	}
}

func TestUsageContractDatadog(t *testing.T) {
	setUsageNow(t, usageContractNow)
	contractDatadog(t)
	out := filepath.Join(t.TempDir(), "usage.csv")
	env := map[string]string{"DD_API_KEY": "k", "DD_APP_KEY": "a"}
	var stdout bytes.Buffer
	if err := runUsage(context.Background(), usageOptions{Source: "datadog", Out: out}, func(k string) string { return env[k] }, &stdout, io.Discard); err != nil {
		t.Fatalf("%v\n%s", err, stdout.String())
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	checkUsageGolden(t, "datadog.csv", got)
	// The golden file is only worth sharing while it holds every kind
	// and every source the Datadog reader can write.
	for _, s := range []string{"\nmonitor,", "\ndashboard,", "\nslo,",
		datadog.SourceAlertingNow, datadog.SourceLastChange, datadog.SourceSLOAlerting,
		datadog.SourceAuditView, datadog.SourceAuditNoView, datadog.SourceDashboardWidget} {
		if !strings.Contains(string(got), s) {
			t.Errorf("the Datadog contract file has no %q row:\n%s", strings.TrimSpace(s), got)
		}
	}
}

// The Dynatrace file comes from the recorded tenant answers in
// testdata/dynatrace: one dashboard the query log shows opened.
func TestUsageContractDynatrace(t *testing.T) {
	setNowAt(t, usageContractNow)
	f := newFakeDynatrace(t)
	f.queryLog = "query/query_log_summary_apps_result.json"
	out := filepath.Join(t.TempDir(), "usage.csv")
	var stdout bytes.Buffer
	if err := runDynatraceUsage(context.Background(), usageOptions{Source: "dynatrace", Out: out}, dynatraceEnv, &stdout, io.Discard); err != nil {
		t.Fatalf("%v\n%s", err, stdout.String())
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	checkUsageGolden(t, "dynatrace.csv", got)
	if !strings.Contains(string(got), "\ndashboard,") || !strings.Contains(string(got), "dynatrace:query-log-view") {
		t.Errorf("the Dynatrace contract file has no dashboard view row:\n%s", got)
	}
}

// Every row of every contract file has the four columns and a source
// that starts with its vendor, which is how opsmk tells the files apart.
func TestUsageContractShape(t *testing.T) {
	for _, vendor := range []string{"datadog", "dynatrace"} {
		b, err := os.ReadFile(filepath.Join(usageContractDir, vendor+".csv"))
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
		if lines[0] != "kind,id,last_used,source" {
			t.Errorf("%s header = %q", vendor, lines[0])
		}
		if len(lines) < 2 {
			t.Errorf("%s has no rows", vendor)
		}
		for _, l := range lines[1:] {
			f := strings.Split(l, ",")
			if len(f) != 4 || !strings.HasPrefix(f[3], vendor+":") {
				t.Errorf("%s row %q", vendor, l)
				continue
			}
			if at, err := time.Parse(time.RFC3339, f[2]); err != nil || at.Location() != time.UTC {
				t.Errorf("%s row %q: last_used is not RFC 3339 in UTC", vendor, l)
			}
		}
	}
}
