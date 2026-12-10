package datadog

import (
	"context"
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
			fmt.Fprint(w, `{"dashboards":[{"id":"abc-def","title":"Checkout"}]}`)
		case "/api/v1/slo":
			fmt.Fprint(w, `{"data":[{"id":"slo-a","name":"Checkout availability"},{"id":"slo-b","name":"Search latency"},{"id":"slo-c","name":"Login availability"}]}`)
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
	for _, k := range []string{"monitor/5", "monitor/7", "dashboard/abc-def", "slo/slo-a", "slo/slo-b"} {
		if !gaps[k] {
			t.Errorf("%s is not a gap", k)
		}
	}
	if r.Monitors != 9 || r.Dashboards != 1 || r.SLOs != 3 {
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
