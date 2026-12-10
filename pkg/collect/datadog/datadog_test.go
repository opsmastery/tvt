package datadog

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

// fake serves a small account: monitors in each state, a dashboard and
// three SLOs, one with an SLO alert firing now.
func fake(t *testing.T, monitorsStatus int) *httptest.Server {
	return fakeAudit(t, monitorsStatus, "forbidden")
}

// fakeAudit is fake with Audit Trail in the given state. "on": history
// from Nov 1, Audit Trail last switched on on Nov 20, and views of one
// dashboard and one SLO after that, plus list and search requests. "off":
// the same, last switched off. "error": Audit Trail answers 500.
// "forbidden": 403.
func fakeAudit(t *testing.T, monitorsStatus int, audit string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("DD-API-KEY") != "k" || r.Header.Get("DD-APPLICATION-KEY") != "a" {
			http.Error(w, `{"errors":["Forbidden"]}`, http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/api/v1/monitor":
			if monitorsStatus != 0 {
				http.Error(w, `{"errors":["Forbidden"]}`, monitorsStatus)
				return
			}
			if r.URL.Query().Get("page") != "0" {
				fmt.Fprint(w, `[]`)
				return
			}
			fmt.Fprint(w, `[
 {"id":1,"name":"alerting","type":"metric alert","overall_state":"Alert","overall_state_modified":"2026-12-09T00:00:00+00:00"},
 {"id":2,"name":"fired last week","type":"metric alert","overall_state":"OK","overall_state_modified":"2026-12-04T01:00:00+00:00"},
 {"id":3,"name":"quiet for months","type":"query alert","overall_state":"OK","overall_state_modified":"2026-08-01T00:00:00+00:00"},
 {"id":4,"name":"went no data yesterday","type":"query alert","overall_state":"No Data","overall_state_modified":"2026-12-09T00:00:00+00:00"},
 {"id":5,"name":"never changed","type":"query alert","overall_state":"OK","created":"2026-10-01T00:00:00.123456+00:00"},
 {"id":6,"name":"burn","type":"slo alert","query":"burn_rate(\"slo-a\").over(\"7d\").long_window(\"1h\").short_window(\"5m\") > 14.4","overall_state":"OK","overall_state_modified":"2026-12-05T00:00:00+00:00"},
 {"id":9,"name":"burn now","type":"slo alert","query":"error_budget(\"slo-c\").over(\"30d\") > 90","overall_state":"Alert","overall_state_modified":"2026-12-10T11:00:00+00:00"},
 {"id":7,"name":"no times","type":"query alert","overall_state":"OK"},
 {"id":8,"name":"recovered inside the window","type":"query alert","overall_state":"No Data","overall_state_modified":"2026-12-09T00:00:00+00:00"}
]`)
		case "/api/v1/dashboard":
			fmt.Fprint(w, `{"dashboards":[{"id":"abc-def","title":"Checkout","created_at":"2026-01-01T00:00:00+00:00"},{"id":"zzz-yyy-xxx","title":"Unopened","created_at":"2026-12-01T00:00:00.5+00:00"}]}`)
		case "/api/v1/dashboard/abc-def":
			fmt.Fprint(w, `{"widgets":[{"definition":{"type":"timeseries"}},{"definition":{"type":"group","widgets":[{"definition":{"type":"slo","slo_id":"slo-a"}}]}}]}`)
		case "/api/v1/dashboard/zzz-yyy-xxx":
			if audit == "widgets-fail" {
				http.Error(w, `{"errors":["boom"]}`, http.StatusInternalServerError)
				return
			}
			fmt.Fprint(w, `{"widgets":[]}`)
		case "/api/v2/audit/events":
			q := r.URL.Query()
			switch {
			case audit == "forbidden":
				http.Error(w, `{"errors":["Forbidden"]}`, http.StatusForbidden)
			case audit == "error":
				http.Error(w, `{"errors":["boom"]}`, http.StatusInternalServerError)
			case q.Get("sort") == "timestamp":
				fmt.Fprint(w, `{"data":[{"attributes":{"timestamp":"2026-11-01T00:00:00Z"}}]}`)
			case q.Get("sort") == "-timestamp":
				if !strings.Contains(q.Get("filter[query]"), "audit_trail_state") {
					t.Errorf("switch query %q", q.Get("filter[query]"))
				}
				fmt.Fprintf(w, `{"data":[{"attributes":{"timestamp":"2026-11-20T00:00:00Z","attributes":{"asset":{"new_value":{"enabled":%t}}}}}]}`, audit != "off")
			default:
				if q.Get("filter[query]") != viewQuery || q.Get("filter[from]") != "2026-11-20T00:00:00Z" {
					t.Errorf("views query %q from %q", q.Get("filter[query]"), q.Get("filter[from]"))
				}
				ev := func(ts, path string) string {
					return `{"attributes":{"timestamp":"` + ts + `","attributes":{"http":{"url_details":{"path":"` + path + `"}}}}}`
				}
				if q.Get("page[cursor]") == "" {
					fmt.Fprint(w, `{"data":[`+ev("2026-12-08T00:00:00Z", "/api/v1/dashboard/abc-def")+`,`+ev("2026-12-09T00:00:00Z", "/api/v1/dashboard/lists")+`,`+ev("2026-12-09T00:00:00Z", "/api/v1/slo/search")+`],"meta":{"page":{"after":"c2"}}}`)
					return
				}
				fmt.Fprint(w, `{"data":[`+ev("2026-12-09T10:00:00Z", "/api/v1/dashboard/abc-def")+`,`+ev("2026-12-07T00:00:00Z", "/api/v1/slo/slo-b/history")+`],"meta":{"page":{}}}`)
			}
		case "/api/v1/slo":
			fmt.Fprint(w, `{"data":[{"id":"slo-a","name":"Checkout availability","created_at":1767225600},{"id":"slo-b","name":"Search latency","created_at":1767225600},{"id":"slo-c","name":"Login availability"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestUsage(t *testing.T) {
	srv := fake(t, 0)
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, APIKey: "k", AppKey: "a", HTTP: srv.Client()}
	r, err := c.Usage(context.Background(), Options{Now: now})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Usage{}
	for _, u := range r.Usage {
		got[u.Kind+"/"+u.ID] = u
	}
	d := func(s string) time.Time { t, _ := time.Parse(time.RFC3339Nano, s); return t }
	want := map[string]struct {
		at     time.Time
		source string
	}{
		"monitor/1": {now, SourceAlertingNow},
		// Not alerting now: the last state change bounds the last alert,
		// however it was reached.
		"monitor/2": {d("2026-12-04T01:00:00Z"), SourceLastChange},
		"monitor/3": {d("2026-08-01T00:00:00Z"), SourceLastChange},
		"monitor/4": {d("2026-12-09T00:00:00Z"), SourceLastChange},
		"monitor/6": {d("2026-12-05T00:00:00Z"), SourceLastChange},
		"monitor/8": {d("2026-12-09T00:00:00Z"), SourceLastChange},
		"monitor/9": {now, SourceAlertingNow},
		"slo/slo-c": {now, SourceSLOAlerting},
	}
	for k, w := range want {
		u, ok := got[k]
		if !ok {
			t.Errorf("%s: no usage", k)
			continue
		}
		if !u.LastUsed.Equal(w.at) || u.Source != w.source {
			t.Errorf("%s: %v %s, want %v %s", k, u.LastUsed, u.Source, w.at, w.source)
		}
	}
	if len(r.Usage) != len(want) {
		t.Errorf("%d usage rows, want %d", len(r.Usage), len(want))
	}
	gaps := map[string]bool{}
	for _, g := range r.Gaps {
		gaps[g.Kind+"/"+g.ID] = true
	}
	// slo-a's alert fired once but is quiet now: an old alert is a lower
	// bound on its use (it may be viewed daily), so it is a gap.
	// monitor/5 has only a creation time: not proof it never changed state.
	for _, k := range []string{"monitor/5", "monitor/7", "dashboard/abc-def", "dashboard/zzz-yyy-xxx", "slo/slo-a", "slo/slo-b"} {
		if !gaps[k] {
			t.Errorf("%s is not a gap", k)
		}
	}
	if r.Monitors != 9 || r.Dashboards != 2 || r.SLOs != 3 || !r.AuditFrom.IsZero() || !strings.Contains(r.AuditGap, "audit_logs_read") {
		t.Errorf("counts %d %d %d", r.Monitors, r.Dashboards, r.SLOs)
	}
}

// last_used is never zero, so opsmk never reads "no use seen".
func TestUsageNeverZero(t *testing.T) {
	srv := fake(t, 0)
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, APIKey: "k", AppKey: "a", HTTP: srv.Client()}
	r, err := c.Usage(context.Background(), Options{Now: now})
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range r.Usage {
		if u.LastUsed.IsZero() {
			t.Errorf("%s/%s has no last_used", u.Kind, u.ID)
		}
	}
}

// A missing scope is an error, not an empty result.
func TestUsageForbidden(t *testing.T) {
	srv := fake(t, http.StatusForbidden)
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, APIKey: "k", AppKey: "a", HTTP: srv.Client()}
	_, err := c.Usage(context.Background(), Options{Now: now})
	if !Forbidden(err) {
		t.Errorf("err = %v", err)
	}
	if err != nil && (strings.Contains(err.Error(), "k\"") || strings.Contains(err.Error(), "DD-API")) {
		t.Errorf("error mentions credentials: %v", err)
	}
}

func TestBaseURL(t *testing.T) {
	for site, want := range map[string]string{
		"":                  "https://api.datadoghq.com",
		"datadoghq.eu":      "https://api.datadoghq.eu",
		"us5.datadoghq.com": "https://api.us5.datadoghq.com",
		"ddog-gov.com":      "https://api.ddog-gov.com",
	} {
		if got, err := BaseURL(site); err != nil || got != want {
			t.Errorf("%q: %q %v", site, got, err)
		}
	}
	for _, bad := range []string{"evil.com", "datadoghq.com.evil.com", "evildatadoghq.com", "DATADOGHQ.EU", "datadoghq.com/x", "a b"} {
		if _, err := BaseURL(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// A redirect is not followed, so the keys never reach another host.
func TestNoRedirect(t *testing.T) {
	leaked := false
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked = r.Header.Get("DD-API-KEY") != ""
		fmt.Fprint(w, `[]`)
	}))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusFound)
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, APIKey: "k", AppKey: "a", HTTP: &http.Client{CheckRedirect: NoRedirect}}
	if _, err := c.monitors(context.Background()); err == nil {
		t.Error("a redirect was accepted")
	}
	if leaked {
		t.Error("the API key reached the redirect target")
	}
	if c, _ := New("", "k", "a"); c.httpClient().CheckRedirect == nil {
		t.Error("the default client follows redirects")
	}
}

// With Audit Trail readable, dashboards and SLOs get rows: the last browser
// view, or the start of complete history when not viewed since.
func TestUsageAudit(t *testing.T) {
	srv := fakeAudit(t, 0, "on")
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, APIKey: "k", AppKey: "a", HTTP: srv.Client()}
	r, err := c.Usage(context.Background(), Options{Now: now})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	if !r.AuditFrom.Equal(start) {
		t.Errorf("audit from %v, want the last switch %v", r.AuditFrom, start)
	}
	got := map[string]Usage{}
	for _, u := range r.Usage {
		got[u.Kind+"/"+u.ID] = u
	}
	want := map[string]struct {
		at     time.Time
		source string
	}{
		"dashboard/abc-def": {time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC), SourceAuditView},
		// Made after history starts: its creation is the bound.
		"dashboard/zzz-yyy-xxx": {time.Date(2026, 12, 1, 0, 0, 0, 500000000, time.UTC), SourceAuditNoView},
		// Not opened, but an slo widget in a group on abc-def shows it.
		"slo/slo-a": {time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC), SourceDashboardWidget},
		"slo/slo-b": {time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC), SourceAuditView},
		"slo/slo-c": {now, SourceSLOAlerting},
	}
	for k, w := range want {
		u, ok := got[k]
		if !ok {
			t.Errorf("%s: no usage", k)
			continue
		}
		if !u.LastUsed.Equal(w.at) || u.Source != w.source {
			t.Errorf("%s: %v %s, want %v %s", k, u.LastUsed, u.Source, w.at, w.source)
		}
	}
	for _, g := range r.Gaps {
		if g.Kind != KindMonitor {
			t.Errorf("gap %s/%s with Audit Trail readable", g.Kind, g.ID)
		}
	}
}

func TestViewKey(t *testing.T) {
	for path, want := range map[string]string{
		"/api/v1/dashboard/abc-def":        "dashboard/abc-def",
		"/api/v1/dashboard/lists":          "dashboard/lists",
		"/api/v1/slo/123abc/history":       "slo/123abc",
		"/api/v1/slo/":                     "",
		"/api/v1/monitor/5":                "",
		"/api/v1/dashboard/abc-def/public": "dashboard/abc-def",
	} {
		if got := viewKey(path); got != want {
			t.Errorf("%s: %q, want %q", path, got, want)
		}
	}
}

// Audit Trail switched off, or failing, leaves dashboards and SLOs as
// gaps and still writes monitor evidence.
func TestUsageAuditUnusable(t *testing.T) {
	for state, reason := range map[string]string{"off": "switched off at 2026-11-20", "error": "could not be read"} {
		srv := fakeAudit(t, 0, state)
		c := &Client{BaseURL: srv.URL, APIKey: "k", AppKey: "a", HTTP: srv.Client()}
		r, err := c.Usage(context.Background(), Options{Now: now})
		srv.Close()
		if err != nil {
			t.Fatalf("%s: %v", state, err)
		}
		if !r.AuditFrom.IsZero() || !strings.Contains(r.AuditGap, reason) {
			t.Errorf("%s: from %v gap %q", state, r.AuditFrom, r.AuditGap)
		}
		monitors := 0
		for _, u := range r.Usage {
			switch u.Kind {
			case KindMonitor:
				monitors++
			case KindDashboard:
				t.Errorf("%s: dashboard row %s", state, u.ID)
			case KindSLO:
				if u.Source != SourceSLOAlerting {
					t.Errorf("%s: slo row %s from %s", state, u.ID, u.Source)
				}
			}
		}
		if monitors == 0 {
			t.Errorf("%s: no monitor rows", state)
		}
	}
}

func TestSLORefs(t *testing.T) {
	var ws []widget
	if err := json.Unmarshal([]byte(`[{"definition":{"type":"slo","slo_id":"a"}},{"definition":{"type":"group","widgets":[{"definition":{"type":"slo","slo_id":"b"}},{"definition":{"type":"slo_list"}}]}}]`), &ws); err != nil {
		t.Fatal(err)
	}
	named, any := sloRefs(ws)
	if strings.Join(named, ",") != "a,b" || !any {
		t.Errorf("named %v any %v", named, any)
	}
}

// A dashboard whose widgets cannot be read makes SLOs gaps (an SLO shown
// only there could look unused); dashboards and monitors keep their rows.
func TestUsageWidgetsFail(t *testing.T) {
	srv := fakeAudit(t, 0, "widgets-fail")
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, APIKey: "k", AppKey: "a", HTTP: srv.Client()}
	r, err := c.Usage(context.Background(), Options{Now: now})
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]int{}
	for _, u := range r.Usage {
		if u.Kind == KindSLO && u.Source != SourceSLOAlerting {
			t.Errorf("slo row %s from %s", u.ID, u.Source)
		}
		kinds[u.Kind]++
	}
	if kinds[KindMonitor] == 0 || kinds[KindDashboard] != 2 {
		t.Errorf("rows %v", kinds)
	}
	gaps := 0
	for _, g := range r.Gaps {
		if g.Kind == KindSLO && strings.Contains(g.Reason, "widgets on dashboards could not be read") {
			gaps++
		}
	}
	if gaps != 2 {
		t.Errorf("%d slo widget gaps, want 2", gaps)
	}
}
