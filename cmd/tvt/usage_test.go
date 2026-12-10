package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opsmastery/tvt/pkg/collect/datadog"
)

func fakeDatadog(t *testing.T) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/monitor":
			if r.URL.Query().Get("page") != "0" {
				fmt.Fprint(w, `[]`)
				return
			}
			fmt.Fprint(w, `[{"id":3,"name":"quiet","type":"query alert","overall_state":"OK","overall_state_modified":"2026-08-01T00:00:00+00:00"}]`)
		case "/api/v2/events":
			fmt.Fprint(w, `{"data":[],"meta":{"page":{}}}`)
		case "/api/v1/dashboard":
			fmt.Fprint(w, `{"dashboards":[{"id":"abc-def","title":"Checkout"}]}`)
		case "/api/v1/slo":
			fmt.Fprint(w, `{"data":[]}`)
		}
	}))
	t.Cleanup(srv.Close)
	old := newDatadogClient
	newDatadogClient = func(site, api, app string) (*datadog.Client, error) {
		return &datadog.Client{BaseURL: srv.URL, APIKey: api, AppKey: app, HTTP: srv.Client()}, nil
	}
	t.Cleanup(func() { newDatadogClient = old })
}

func TestUsageCommand(t *testing.T) {
	fakeDatadog(t)
	out := filepath.Join(t.TempDir(), "usage.csv")
	env := map[string]string{"DD_API_KEY": "k", "DD_APP_KEY": "a"}
	var stdout, stderr bytes.Buffer
	o := usageOptions{Source: "datadog", Out: out, Window: 90, EventRetention: 15, Now: "2026-12-10T12:00:00Z", Gaps: true}
	if err := runUsage(context.Background(), o, func(k string) string { return env[k] }, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	want := "kind,id,last_used,source\nmonitor,3,2026-08-01T00:00:00Z,datadog:state-unchanged\n"
	if string(data) != want {
		t.Errorf("CSV:\n%s\nwant:\n%s", data, want)
	}
	for _, s := range []string{"Read 1 monitors, 1 dashboards and 0 SLOs", "dashboard abc-def (Checkout)", "Audit Trail"} {
		if !strings.Contains(stdout.String(), s) {
			t.Errorf("summary lacks %q:\n%s", s, stdout.String())
		}
	}
}

// With --out -, the CSV alone goes to standard output.
func TestUsageCommandStdout(t *testing.T) {
	fakeDatadog(t)
	env := map[string]string{"DD_API_KEY": "k", "DD_APP_KEY": "a"}
	var stdout, stderr bytes.Buffer
	o := usageOptions{Source: "datadog", Out: "-", Window: 90, EventRetention: 15, Now: "2026-12-10T12:00:00Z"}
	if err := runUsage(context.Background(), o, func(k string) string { return env[k] }, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(stdout.String(), "kind,id,last_used,source\n") || strings.Contains(stdout.String(), "Read ") {
		t.Errorf("stdout:\n%s", stdout.String())
	}
	if !strings.Contains(stderr.String(), "Read 1 monitors") {
		t.Errorf("stderr:\n%s", stderr.String())
	}
}

func TestUsageCommandFlags(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := cmdUsage([]string{"--source", "newrelic"}, &stdout, &stderr); code != exitUsage {
		t.Errorf("unsupported source: exit %d", code)
	}
	if code := cmdUsage([]string{"--window", "0"}, &stdout, &stderr); code != exitUsage {
		t.Errorf("--window 0: exit %d", code)
	}
	t.Setenv("DD_SITE", "evil.example")
	t.Setenv("DD_API_KEY", "k")
	t.Setenv("DD_APP_KEY", "a")
	stderr.Reset()
	if code := cmdUsage([]string{"--out", filepath.Join(t.TempDir(), "x.csv")}, &stdout, &stderr); code != exitError || !strings.Contains(stderr.String(), "not a Datadog domain") {
		t.Errorf("bad site: exit %d, %s", code, stderr.String())
	}
}
