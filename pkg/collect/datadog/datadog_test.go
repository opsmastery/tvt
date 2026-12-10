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

// fake serves a small account: monitors in each state, two alert events,
// a dashboard and two SLOs, one with an SLO alert that fired.
func fake(t *testing.T, eventsStatus int) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("DD-API-KEY") != "k" || r.Header.Get("DD-APPLICATION-KEY") != "a" {
			http.Error(w, `{"errors":["Forbidden"]}`, http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/api/v1/monitor":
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
 {"id":7,"name":"no times","type":"query alert","overall_state":"OK"},
 {"id":8,"name":"recovered inside the window","type":"query alert","overall_state":"No Data","overall_state_modified":"2026-12-09T00:00:00+00:00"}
]`)
		case "/api/v2/events":
			if eventsStatus != 0 {
				http.Error(w, `{"errors":["Forbidden"]}`, eventsStatus)
				return
			}
			if r.URL.Query().Get("filter[query]") != "source:alert" {
				t.Errorf("events query %q", r.URL.Query().Get("filter[query]"))
			}
			if r.URL.Query().Get("page[cursor]") == "" {
				fmt.Fprint(w, `{"data":[
 {"attributes":{"timestamp":"2026-12-04T00:00:00Z","attributes":{"monitor_id":2,"monitor":{"transition":{"destination_state":"Alert"}}}}},
 {"attributes":{"timestamp":"2026-12-04T01:00:00Z","attributes":{"monitor_id":2,"monitor":{"transition":{"destination_state":"OK"}}}}}
],"meta":{"page":{"after":"next"}}}`)
				return
			}
			fmt.Fprint(w, `{"data":[
 {"attributes":{"timestamp":"2026-12-05T00:00:00Z","attributes":{"monitor_id":6,"monitor":{"transition":{"destination_state":"Warn"}}}}},
 {"attributes":{"timestamp":"2026-12-09T00:00:00Z","attributes":{"monitor_id":4,"monitor":{"transition":{"source_state":"OK","destination_state":"No Data"}}}}},
 {"attributes":{"timestamp":"2026-12-07T00:00:00Z","attributes":{"monitor_id":8,"monitor":{"transition":{"source_state":"Alert","destination_state":"OK"}}}}},
 {"attributes":{"timestamp":"2026-12-09T00:00:00Z","attributes":{"monitor_id":8,"monitor":{"transition":{"source_state":"OK","destination_state":"No Data"}}}}}
],"meta":{"page":{}}}`)
		case "/api/v1/dashboard":
			fmt.Fprint(w, `{"dashboards":[{"id":"abc-def","title":"Checkout"}]}`)
		case "/api/v1/slo":
			fmt.Fprint(w, `{"data":[{"id":"slo-a","name":"Checkout availability"},{"id":"slo-b","name":"Search latency"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestUsage(t *testing.T) {
	srv := fake(t, 0)
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, APIKey: "k", AppKey: "a", HTTP: srv.Client()}
	r, err := c.Usage(context.Background(), Options{Now: now, Window: 90 * 24 * time.Hour, EventRetention: 15 * 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	eventsFrom := now.Add(-15 * 24 * time.Hour)
	if !r.EventsFrom.Equal(eventsFrom) {
		t.Errorf("events from %v", r.EventsFrom)
	}
	got := map[string]Usage{}
	for _, u := range r.Usage {
		got[u.Kind+"/"+u.ID] = u
	}
	want := map[string]struct {
		at     time.Time
		source string
	}{
		"monitor/1": {now, SourceAlertingNow},
		"monitor/2": {time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC), SourceAlertEvent},
		"monitor/3": {time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC), SourceStateUnchanged},
		"monitor/4": {time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC), SourceNoAlertEvent},
		// Alerting since before the window, recovered inside it: alerting
		// until the recovery, never the window's start.
		"monitor/8": {time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC), SourceAlertEvent},
		"monitor/5": {time.Date(2026, 10, 1, 0, 0, 0, 123456000, time.UTC), SourceStateUnchanged},
		"monitor/6": {time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC), SourceAlertEvent},
		"slo/slo-a": {time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC), SourceSLOAlert},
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
	for _, k := range []string{"monitor/7", "dashboard/abc-def", "slo/slo-b"} {
		if !gaps[k] {
			t.Errorf("%s is not a gap", k)
		}
	}
	if r.Monitors != 8 || r.Dashboards != 1 || r.SLOs != 2 {
		t.Errorf("counts %d %d %d", r.Monitors, r.Dashboards, r.SLOs)
	}
}

// last_used is never zero, so opsmk never reads "no use seen".
func TestUsageNeverZero(t *testing.T) {
	srv := fake(t, 0)
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, APIKey: "k", AppKey: "a", HTTP: srv.Client()}
	r, err := c.Usage(context.Background(), Options{Now: now, Window: 90 * 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range r.Usage {
		if u.LastUsed.IsZero() {
			t.Errorf("%s/%s has no last_used", u.Kind, u.ID)
		}
	}
}

// Without events_read the monitor rules cannot run: an error, not guesses.
func TestUsageNeedsEvents(t *testing.T) {
	srv := fake(t, http.StatusForbidden)
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, APIKey: "k", AppKey: "a", HTTP: srv.Client()}
	_, err := c.Usage(context.Background(), Options{Now: now, Window: 90 * 24 * time.Hour})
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
