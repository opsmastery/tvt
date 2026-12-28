package dynatrace

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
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
	// Nothing is billed, so the billing events are not asked for a host.
	if len(m.bodies) != 1 {
		t.Errorf("%d queries sent to a tenant with no host, want the one metric read", len(m.bodies))
	}
	// A made-up answer in which the metric names each host: no tenant
	// answered so. The one recorded with a host names none
	// (TestHostBillingOneAgent).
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
}

// The tenant with one OneAgent host in Full-Stack mode, as recorded on
// Dec 28, 2026. Its billing metric names no host, and its Full-Stack
// billing events do.
func TestHostBillingOneAgent(t *testing.T) {
	// What the tenant answered, read from the fixtures themselves: one
	// metric row with the usage and a null host, and one events row with
	// the host and the same usage.
	var metric, events struct {
		Result struct {
			Records []map[string]any
		}
	}
	for name, dst := range map[string]any{"query/oneagent_host_billing_result.json": &metric, "query/oneagent_host_billing_events_result.json": &events} {
		b, err := os.ReadFile(filepath.Join(fixtures, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(b, dst); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if r := metric.Result.Records; len(r) != 1 || r[0]["dt.entity.host"] != nil || r[0]["full_stack"] != 52.0 || r[0]["infrastructure"] != 0.0 || r[0]["foundation"] != 0.0 {
		t.Fatalf("the metric fixture is not the answer this test is about: %+v", r)
	}
	if r := events.Result.Records; len(r) != 1 || r[0]["dt.smartscape.host"] != "HOST-0000000000000001" || r[0]["gibibyte_hours"] != 52.0 || r[0]["events"] != "52" {
		t.Fatalf("the events fixture is not the answer this test is about: %+v", r)
	}

	m, c := newMock(t)
	m.oneagent = true
	got, scanned, err := c.HostBilling(context.Background(), 30)
	if err != nil {
		t.Fatalf("the recorded answer of a tenant with a host was refused: %v", err)
	}
	if len(got) != 1 || got[0] != (HostUsage{Host: "HOST-0000000000000001", FullStack: 52}) || got[0].Mode() != "Full-Stack" {
		t.Errorf("hosts = %+v, want the one host with its 52 GiB-hours", got)
	}
	if scanned != 0 {
		t.Errorf("scanned %d bytes: neither recorded read scanned any", scanned)
	}
	// Two reads, each the query its fixture was recorded with, word for
	// word, under the scan limit and with tvt's client context.
	if len(m.bodies) != 2 {
		t.Fatalf("%d queries sent, want the metric read and the events read", len(m.bodies))
	}
	for i, name := range []string{"query/oneagent_host_billing_request.json", "query/oneagent_host_billing_events_request.json"} {
		if got, want := m.bodies[i]["query"], recordedQuery(t, name); got != want {
			t.Errorf("query %d sent:\n%s\nrecorded with the fixture:\n%s", i, got, want)
		}
		if b := m.bodies[i]; b["defaultScanLimitGbytes"] != float64(HostLimits.ScanGiB) || b["maxResultRecords"] != float64(HostLimits.Records) {
			t.Errorf("query %d limits = %v GiB, %v records", i, b["defaultScanLimitGbytes"], b["maxResultRecords"])
		}
		if m.contexts[i] != ClientContext {
			t.Errorf("query %d client context = %q", i, m.contexts[i])
		}
	}
	// The events read is on dt.system.events, which is not billed, and
	// names its own scan limit.
	if q, _ := m.bodies[1]["query"].(string); !strings.HasPrefix(q, "fetch dt.system.events, from: now()-9d, scanLimitGBytes: 1 | ") {
		t.Errorf("events query = %s", q)
	}
}

// hostAnswers answers the metric read with one records array and the
// Full-Stack billing events read with another, and counts the second.
// Every answer given through it is made up.
func hostAnswers(t *testing.T, m *mock, metric, events string, eventReads *int) {
	t.Helper()
	wrap := func(records string) string {
		return `{"state":"SUCCEEDED","result":{"records":` + records + `,"metadata":{"grail":{"scannedBytes":0,"notifications":[]}}}}`
	}
	m.override[QueryExecutePath] = func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var b struct{ Query string }
		_ = json.Unmarshal(raw, &b)
		switch {
		case strings.HasPrefix(b.Query, "timeseries {full_stack = "):
			w.Write([]byte(wrap(metric)))
		case strings.HasPrefix(b.Query, "fetch dt.system.events") && strings.Contains(b.Query, `event.type == "Full-Stack Monitoring"`):
			*eventReads++
			if strings.HasPrefix(events, "{") {
				w.Write([]byte(events)) // a whole answer
				return
			}
			w.Write([]byte(wrap(events)))
		default:
			t.Errorf("unexpected query: %s", b.Query)
			http.Error(w, "no fixture", 400)
		}
	}
}

// What the events read does with answers no tenant gave. Billed usage
// that cannot be put on a host fails the read: it is never dropped, and
// never shown under a host it may not belong to.
func TestHostBillingUnnamed(t *testing.T) {
	const unnamedFullStack = `[{"dt.entity.host":null,"full_stack":8.0,"infrastructure":0.0,"foundation":0.0}]`
	// Two hosts in the events: each keeps its own sum, sorted by host,
	// and a group of events that bills nothing is no host.
	m, c := newMock(t)
	var reads int
	hostAnswers(t, m, unnamedFullStack, `[{"dt.smartscape.host":"HOST-B","events":"12","gibibyte_hours":3.0},`+
		`{"dt.smartscape.host":"HOST-A","events":"20","gibibyte_hours":5.0},{"dt.smartscape.host":null,"events":"1","gibibyte_hours":0.0}]`, &reads)
	got, _, err := c.HostBilling(context.Background(), 30)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != (HostUsage{Host: "HOST-A", FullStack: 5}) || got[1] != (HostUsage{Host: "HOST-B", FullStack: 3}) || reads != 1 {
		t.Errorf("hosts = %+v after %d events reads", got, reads)
	}

	for name, tc := range map[string]struct {
		metric, events string
		wantReads      int
		wantErr        string
	}{
		"no event at all":          {unnamedFullStack, `[]`, 1, "no Full-Stack billing event names one"},
		"an event with no host":    {unnamedFullStack, `[{"dt.smartscape.host":null,"events":"4","gibibyte_hours":8.0}]`, 1, "host billing events: record 0 is billed and names no host"},
		"hours that are no number": {unnamedFullStack, `[{"dt.smartscape.host":"HOST-A","events":"4","gibibyte_hours":"8"}]`, 1, "gibibyte_hours is not a number"},
		"hours below zero":         {unnamedFullStack, `[{"dt.smartscape.host":"HOST-A","events":"4","gibibyte_hours":-8.0}]`, 1, "gibibyte_hours is below zero"},
		"a partial events answer":  {unnamedFullStack, `{"state":"SUCCEEDED","result":{"records":[{"dt.smartscape.host":"HOST-A","events":"4","gibibyte_hours":8.0}],"metadata":{"grail":{"scannedBytes":0,"notifications":[{"severity":"WARNING","notificationType":"SCAN_LIMIT_GBYTES","message":"Your result has been limited"}]}}}}`, 1, "host billing events"},
		// No billing event of these modes was recorded, so nothing names
		// their host: the events are not read for them.
		"infrastructure, unnamed": {`[{"dt.entity.host":null,"full_stack":0.0,"infrastructure":24.0,"foundation":0.0}]`, `[]`, 0, "record 0 is billed and names no host"},
		"foundation, unnamed":     {`[{"dt.entity.host":null,"full_stack":0.0,"infrastructure":0.0,"foundation":24.0}]`, `[]`, 0, "record 0 is billed and names no host"},
		"full-stack and more":     {`[{"dt.entity.host":null,"full_stack":8.0,"infrastructure":24.0,"foundation":0.0}]`, `[{"dt.smartscape.host":"HOST-A","events":"4","gibibyte_hours":8.0}]`, 0, "record 0 is billed and names no host"},
		// Some hosts named and some not: the events would name them all,
		// and a host would be counted twice.
		"named and unnamed together": {`[{"dt.entity.host":"HOST-A","full_stack":8.0,"infrastructure":0.0,"foundation":0.0},{"dt.entity.host":null,"full_stack":8.0,"infrastructure":0.0,"foundation":0.0}]`,
			`[{"dt.smartscape.host":"HOST-A","events":"4","gibibyte_hours":8.0}]`, 0, "record 1 is billed and names no host"},
	} {
		m, c := newMock(t)
		var reads int
		hostAnswers(t, m, tc.metric, tc.events, &reads)
		got, _, err := c.HostBilling(context.Background(), 30)
		if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Errorf("%s: hosts %+v, err = %v, want an error with %q", name, got, err, tc.wantErr)
		}
		if got != nil {
			t.Errorf("%s: hosts returned with the error: %+v", name, got)
		}
		if reads != tc.wantReads {
			t.Errorf("%s: %d events reads, want %d", name, reads, tc.wantReads)
		}
	}
}

// The settings a host's lever is about, as the tenant holds them for its
// one host: no object of either schema, and the effective values the
// defaults. The lever's value is of the kind the effective value is.
func TestHostModeSettingsAsRecorded(t *testing.T) {
	_, c := newMock(t)
	type effective struct {
		Items []struct {
			Origin, SchemaID, SchemaVersion string
			Value                           map[string]any
		}
		TotalCount int
	}
	read := func(name string, dst any) {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(fixtures, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(b, dst); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	for _, f := range []string{"platform/oneagent_settings_builtin_host_monitoring_mode.json", "platform/oneagent_settings_builtin_host_monitoring.json"} {
		var objects struct {
			Items      []any
			TotalCount int
		}
		read(f, &objects)
		if len(objects.Items) != 0 || objects.TotalCount != 0 {
			t.Errorf("%s holds %d objects: the tenant set nothing on its host", f, objects.TotalCount)
		}
	}
	var mode, enabled effective
	read("platform/oneagent_effective_builtin_host_monitoring_mode.json", &mode)
	read("platform/oneagent_effective_builtin_host_monitoring.json", &enabled)
	if len(mode.Items) != 1 || mode.Items[0].Origin != "default" || mode.Items[0].SchemaID != "builtin:host.monitoring.mode" ||
		len(mode.Items[0].Value) != 1 || mode.Items[0].Value["monitoringMode"] != "FULL_STACK" {
		t.Fatalf("effective monitoring mode = %+v", mode.Items)
	}
	if len(enabled.Items) != 1 || enabled.Items[0].Origin != "default" || len(enabled.Items[0].Value) != 1 || enabled.Items[0].Value["enabled"] != true {
		t.Errorf("effective host monitoring = %+v", enabled.Items)
	}
	// The recorded schema is the version the effective value was served
	// under, and both the value in force and the lever's value pass it.
	s, err := c.SettingsSchema(context.Background(), "builtin:host.monitoring.mode")
	if err != nil {
		t.Fatal(err)
	}
	var recorded struct{ Version string }
	read("platform/schema_builtin_host_monitoring_mode.json", &recorded)
	if recorded.Version != mode.Items[0].SchemaVersion {
		t.Errorf("the schema fixture is version %s, the effective value's %s", recorded.Version, mode.Items[0].SchemaVersion)
	}
	if err := s.Check("", map[string]any(mode.Items[0].Value)); err != nil {
		t.Errorf("the value in force does not pass the schema: %v", err)
	}
	if err := s.Check("", map[string]any{"monitoringMode": "INFRA_ONLY"}); err != nil {
		t.Errorf("the lever's value does not pass the schema: %v", err)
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
