package dynatrace

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestBuckets(t *testing.T) {
	m, c := newMock(t)
	got, err := c.Buckets(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 32 {
		t.Fatalf("%d buckets, want the tenant's 32", len(got))
	}
	by := map[string]Bucket{}
	for i, b := range got {
		by[b.Name] = b
		if i > 0 && got[i-1].Name >= b.Name {
			t.Errorf("not sorted by name at %s", b.Name)
		}
	}
	if b := by["default_logs"]; b.Table != "logs" || b.RetentionDays != 35 || b.Records != 5441 || b.StoredBytes != 1923786 || b.Class != "live" || b.IncludedQueryDays != 0 {
		t.Errorf("default_logs = %+v", b)
	}
	if len(m.hit) != 1 || m.hit[0] != "GET "+bucketDefinitionsPath {
		t.Errorf("requests = %v", m.hit)
	}
	// A bucket with no table cannot be placed: the read fails.
	m.override[bucketDefinitionsPath] = answer(200, `{"buckets":[{"bucketName":"x","retentionDays":1}]}`)
	if _, err := c.Buckets(context.Background()); err == nil || !strings.Contains(err.Error(), "no name or no table") {
		t.Errorf("err = %v", err)
	}
	m.override[bucketDefinitionsPath] = answer(403, `{"error":{"code":403,"message":"Forbidden"}}`)
	if _, err := c.Buckets(context.Background()); err == nil || !strings.Contains(err.Error(), "bucket definitions") {
		t.Errorf("err = %v", err)
	}
}

func TestLogVolumes(t *testing.T) {
	m, c := newMock(t)
	// The window is 30 days. Dynatrace answers metric queries for 9.
	got, scanned, err := c.LogVolumes(context.Background(), 30)
	if err != nil {
		t.Fatal(err)
	}
	if scanned != 0 {
		t.Errorf("scanned %d bytes: the fixture's read scanned none", scanned)
	}
	if got, want := m.bodies[0]["query"], recordedQuery(t, "query/log_records_by_service_request.json"); got != want {
		t.Errorf("query sent:\n%s\nrecorded with the fixture:\n%s", got, want)
	}
	want := []LogVolume{
		{Bucket: "", Service: "", Status: "NONE", Source: "/api/v2/logs/ingest", Records: 1},
		{Bucket: "", Service: "tvt-seed-shop", Status: "INFO", Source: "/api/v2/logs/ingest", Records: 5120},
		{Bucket: "default_logs", Service: "tvt-seed-shop", Status: "INFO", Source: "/api/v2/logs/ingest", Records: 320},
	}
	if len(got) != len(want) {
		t.Fatalf("rows = %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("row %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	if _, _, err := c.LogVolumes(context.Background(), 0); err == nil {
		t.Error("a window of 0 days was accepted")
	}
}

func TestHostBilling(t *testing.T) {
	m, c := newMock(t)
	got, scanned, err := c.HostBilling(context.Background(), 30)
	if err != nil {
		t.Fatal(err)
	}
	// The tenant has no OneAgent: one row of zeros, which is no host.
	if len(got) != 0 || scanned != 0 {
		t.Errorf("hosts = %+v, scanned %d", got, scanned)
	}
	if got, want := m.bodies[0]["query"], recordedQuery(t, "query/host_billing_request.json"); got != want {
		t.Errorf("query sent:\n%s\nrecorded with the fixture:\n%s", got, want)
	}
	// A made-up answer with hosts: no tenant with OneAgent was recorded.
	m.override[QueryExecutePath] = func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"state":"SUCCEEDED","result":{"records":[` +
			`{"dt.entity.host":"HOST-B","full_stack":0.0,"infrastructure":24.0,"foundation":0.0},` +
			`{"dt.entity.host":"HOST-A","full_stack":96.5,"infrastructure":0.0,"foundation":0.0},` +
			`{"dt.entity.host":"HOST-C","full_stack":null,"infrastructure":null,"foundation":3.0},` +
			`{"dt.entity.host":"HOST-D","full_stack":0.0,"infrastructure":0.0,"foundation":0.0}` +
			`],"metadata":{"grail":{"scannedBytes":0,"notifications":[]}}}}`))
	}
	got, _, err = c.HostBilling(context.Background(), 30)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Host != "HOST-A" || got[0].Mode() != "Full-Stack" || got[0].FullStack != 96.5 ||
		got[1].Mode() != "Infrastructure" || got[2].Mode() != "Foundation & Discovery" {
		t.Errorf("hosts = %+v", got)
	}
	// Billed usage that names no host cannot be shown per host: it fails.
	m.override[QueryExecutePath] = func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"state":"SUCCEEDED","result":{"records":[{"dt.entity.host":null,"full_stack":2.0,"infrastructure":0.0,"foundation":0.0}],"metadata":{"grail":{"scannedBytes":0,"notifications":[]}}}}`))
	}
	if _, _, err := c.HostBilling(context.Background(), 30); err == nil || !strings.Contains(err.Error(), "names no host") {
		t.Errorf("err = %v", err)
	}
}

func TestQuerySpends(t *testing.T) {
	m, c := newMock(t)
	got, scanned, err := c.QuerySpends(context.Background(), 35)
	if err != nil {
		t.Fatal(err)
	}
	if scanned != 0 {
		t.Errorf("scanned %d bytes: the fixture's read scanned none", scanned)
	}
	if got, want := m.bodies[0]["query"], recordedQuery(t, "query/query_spend_summary_request.json"); got != want {
		t.Errorf("query sent:\n%s\nrecorded with the fixture:\n%s", got, want)
	}
	if len(got) != 1 {
		t.Fatalf("rows = %+v", got)
	}
	s := got[0]
	if s.Capability != "Log Management & Analytics - Query" || s.Table != "logs" || s.Bucket != "default_logs" || s.Class != ClassAPI || s.Queries != 2 || s.Bytes != 5154 || len(s.Digest) != 12 {
		t.Errorf("row = %+v", s)
	}
	// The text itself is nowhere in the row.
	b, _ := json.Marshal(s)
	if strings.Contains(string(b), "fetch logs") {
		t.Errorf("the row holds the query text: %s", b)
	}

	// tvt's own billed queries are classed as its own, a dashboard's
	// names the dashboard, and a billed query the log does not hold
	// keeps its bytes with no text and no table.
	m.override[QueryExecutePath] = func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"state":"SUCCEEDED","result":{"records":[` +
			`{"capability":"Log Management & Analytics - Query","q.query_string":"fetch logs","q.table":"logs","q.bucket":"default_logs","q.source":null,"q.app":null,"q.context":"tvt","queries":"1","billed_bytes":10.0},` +
			`{"capability":"Log Management & Analytics - Query","q.query_string":"fetch logs | limit 5","q.table":"logs","q.bucket":"default_logs","q.source":"https://x.apps.dynatrace.com/ui/dashboard/00000000-0000-4000-8000-000000000002","q.app":"dynatrace.dashboards","q.context":null,"queries":"4","billed_bytes":400.0},` +
			`{"capability":"Log Management & Analytics - Query","q.query_string":null,"q.table":null,"q.bucket":null,"q.source":null,"q.app":null,"q.context":null,"queries":"2","billed_bytes":50.0}` +
			`],"metadata":{"grail":{"scannedBytes":0,"notifications":[]}}}}`))
	}
	got, _, err = c.QuerySpends(context.Background(), 30)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Bytes != 400 || got[0].Class != ClassApp || got[0].Dashboard != "00000000-0000-4000-8000-000000000002" ||
		got[1].Bytes != 50 || got[1].Digest != "" || got[1].Table != "" || got[2].Class != ClassOwn {
		t.Errorf("rows = %+v", got)
	}
}

// Each recorded schema accepts the snippet tvt prints for it and refuses
// one that is wrong in a way a reader would not see.
func TestSchemaCheck(t *testing.T) {
	_, c := newMock(t)
	ctx := context.Background()
	obj := func(s string) any {
		var v any
		if err := json.Unmarshal([]byte(s), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, tc := range []struct {
		schema, typeName, value, wantErr string
	}{
		{"builtin:host.monitoring.mode", "", `{"monitoringMode":"INFRA_ONLY"}`, ""},
		{"builtin:host.monitoring.mode", "", `{"monitoringMode":"NONE"}`, "is not a value of OAMonitoringMode"},
		{"builtin:host.monitoring.mode", "", `{"monitoringMode":"INFRA_ONLY","extra":1}`, `no property "extra"`},
		{"builtin:logmonitoring.log-storage-settings", "", `{"enabled":true,"config-item-title":"x","send-to-storage":false,"matchers":[{"attribute":"log.source","operator":"MATCHES","values":["a"]}]}`, ""},
		{"builtin:logmonitoring.log-storage-settings", "", `{"enabled":"yes","config-item-title":"x","send-to-storage":false,"matchers":[]}`, "not a boolean"},
		{"builtin:logmonitoring.log-storage-settings", "", `{"enabled":true,"config-item-title":"x","send-to-storage":false,"matchers":[{"attribute":"service.name","operator":"MATCHES","values":["a"]}]}`, "is not a value of MatcherType"},
		{"builtin:logmonitoring.log-storage-settings", "", `{"enabled":true,"config-item-title":"x","send-to-storage":false}`, `"matchers" is required`},
		{"builtin:openpipeline.logs.pipelines", "Processor", `{"id":"tvt-drop-unread","type":"drop","enabled":true,"matcher":"matchesValue(status, \"INFO\")","description":"d"}`, ""},
		{"builtin:openpipeline.logs.pipelines", "Processor", `{"id":"abc","type":"drop","enabled":true,"matcher":"true","description":"d"}`, "outside the schema's length limits"},
		{"builtin:openpipeline.logs.pipelines", "Processor", `{"id":"tvt-drop-unread","type":"delete","enabled":true,"matcher":"true","description":"d"}`, "is not a value of ProcessorType"},
		// A bucket assignment belongs to a bucketAssignment processor only.
		{"builtin:openpipeline.logs.pipelines", "Processor", `{"id":"tvt-drop-unread","type":"drop","enabled":true,"matcher":"true","description":"d","bucketAssignment":{"bucketName":"x"}}`, `"bucketAssignment" does not apply`},
		{"builtin:openpipeline.logs.pipelines", "Processor", `{"id":"tvt-route","type":"bucketAssignment","enabled":true,"matcher":"true","description":"d"}`, `"bucketAssignment" is required`},
		{"builtin:openpipeline.logs.pipelines", "NoSuchType", `{}`, "has no type NoSuchType"},
	} {
		s, err := c.SettingsSchema(ctx, tc.schema)
		if err != nil {
			t.Fatal(err)
		}
		err = s.Check(tc.typeName, obj(tc.value))
		switch {
		case tc.wantErr == "" && err != nil:
			t.Errorf("%s %s: %v", tc.schema, tc.value, err)
		case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
			t.Errorf("%s %s: err = %v, want %q", tc.schema, tc.value, err, tc.wantErr)
		}
	}
	// Another recorded schema reads too.
	if _, err := c.SettingsSchema(ctx, "builtin:openpipeline.logs.routing"); err != nil {
		t.Errorf("a recorded schema was refused: %v", err)
	}
}
