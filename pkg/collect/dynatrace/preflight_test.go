package dynatrace

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// preflightMock answers the DQL probes itself: the fixture answers hold
// more than one record, and a probe asks for one.
func preflightMock(t *testing.T) (*mock, *Client) {
	m, c := newMock(t)
	m.override[QueryExecutePath] = func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(ClientContextHeader) != ClientContext {
			t.Errorf("a probe was sent without tvt's client context")
		}
		io.WriteString(w, `{"state":"SUCCEEDED","result":{"records":[{"a":"1"}],"metadata":{"grail":{"scannedBytes":0,"notifications":[]}}}}`)
	}
	return m, c
}

func TestPreflightAllReadable(t *testing.T) {
	m, c := preflightMock(t)
	got, err := c.Preflight(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 5 || !Ready(got) {
		t.Fatalf("checks = %+v", got)
	}
	for _, ck := range got {
		if !ck.OK || ck.Detail != "" || ck.Unlocks == "" || ck.Source == "" {
			t.Errorf("check %+v", ck)
		}
	}
	for _, h := range m.hit {
		if !strings.HasPrefix(h, "GET ") && h != "POST "+QueryExecutePath {
			t.Errorf("preflight sent %s", h)
		}
	}
}

// The refusal Dynatrace gave a platform token on the classic metrics
// API (a real 403 body from the tenant) is what a missing scope looks
// like. It must come back as a result that names the scope.
func TestPreflightMissingScope(t *testing.T) {
	body, err := os.ReadFile(filepath.Join(fixtures, "platform/classic_metrics.json"))
	if err != nil {
		t.Fatal(err)
	}
	m, c := preflightMock(t)
	m.override[slosPath] = answer(403, string(body))
	got, err := c.Preflight(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !Ready(got) {
		t.Error("a missing SLO scope must not stop a scan")
	}
	for _, ck := range got {
		if ck.Source == "SLOs" {
			if ck.OK || !strings.Contains(ck.Detail, "environment-api:metrics:read") {
				t.Errorf("SLO check = %+v, want Dynatrace's message with the scope", ck)
			}
		} else if !ck.OK {
			t.Errorf("%s failed too", ck.Source)
		}
	}

	// Without the query log nothing can be called unread: not ready.
	m, c = newMock(t)
	m.override[QueryExecutePath] = func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), "dt.system.events") {
			answer(403, `{"error":{"code":403,"message":"missing scope storage:system:read"}}`)(w, r)
			return
		}
		io.WriteString(w, `{"state":"SUCCEEDED","result":{"records":[],"metadata":{"grail":{}}}}`)
	}
	got, err = c.Preflight(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if Ready(got) || got[0].OK != true || got[1].OK {
		t.Errorf("checks = %+v, want the query log refused and not ready", got)
	}
}

func TestPreflightFailsOnAnUnknownAnswer(t *testing.T) {
	m, c := preflightMock(t)
	m.override[documentsPath] = answer(500, `oops`)
	if got, err := c.Preflight(context.Background()); err == nil {
		t.Errorf("a 500 was reported as a result: %+v", got)
	}
}
