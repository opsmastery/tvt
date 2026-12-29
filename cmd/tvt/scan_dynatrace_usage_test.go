package main

import (
	"context"
	"encoding/json"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/opsmastery/tvt/pkg/collect/dynatrace"
	"github.com/opsmastery/tvt/pkg/cost"
	"github.com/opsmastery/tvt/pkg/graph"
	"github.com/opsmastery/tvt/pkg/store"
)

func usageCard() *cost.PriceCard {
	return &cost.PriceCard{Name: "test", Currency: "USD", Dynatrace: &cost.DynatracePricing{Capabilities: map[string]float64{
		"LOG_MANAGEMENT_INGEST": 0.20, "LOG_MANAGEMENT_RETAIN": 0.0007, "LOG_MANAGEMENT_ANALYZE": 0.0035}}}
}

// A log bucket nothing read in a window the query log covers is a
// question for its owner, with its levers, least lossy first. Each lever
// says what it does not lower, and what cannot be undone.
func TestDynatraceBucketQuestion(t *testing.T) {
	at := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	in := usageInputs{window: 30, logCoverage: 1, card: usageCard(),
		buckets: []dynatrace.Bucket{
			{Name: "app_logs", Table: "logs", RetentionDays: 90, Records: 1000, StoredBytes: 1 << 30},
			{Name: "audit_logs", Table: "logs", RetentionDays: 20, Records: 10},
			{Name: "default_metrics", Table: "metrics", RetentionDays: 462, Records: 5},
			{Name: "dt_system_events", Table: "dt.system.events", RetentionDays: 372, Records: 5},
			{Name: "empty", Table: "spans", RetentionDays: 10},
		},
		volumes: []dynatrace.LogVolume{
			{Bucket: "app_logs", Service: "shop", Status: "ERROR", Records: 900},
			{Bucket: "app_logs", Service: "shop", Status: "INFO", Records: 60},
			{Bucket: "app_logs", Service: "cart", Status: "INFO", Records: 40},
		},
		billed: []dynatrace.BilledUsage{
			{Capability: "Log Management & Analytics - Ingest & Process", Bucket: "app_logs", Events: 1, Bytes: 10 << 30, First: at, Last: at},
			{Capability: "Log Management & Analytics - Retain", Bucket: "app_logs", Events: 24, Bytes: 24 << 30, First: at, Last: at},
		},
		// Metrics and the tenant's own events were read. Logs were not.
		tables: []dynatrace.TableRead{{Table: "metrics", Class: dynatrace.ClassApp, Runs: 7, Last: at}},
	}
	u := dynatraceBackendUsage(in)
	if len(u.Buckets) != 4 || u.EmptyBuckets != 1 || u.Buckets[0].Name != "app_logs" {
		t.Fatalf("buckets = %+v", u.Buckets)
	}
	b := u.Buckets[0]
	if b.IngestGiB != 10 || b.IngestCost != 2 || b.RetainGiBDays != 1 || b.RetainCost != 0.0007 || b.Reads != 0 {
		t.Errorf("billed = %+v", b)
	}
	if !b.Question || !strings.Contains(b.Finding, "No logged query read the logs table in the last 30 days") || !strings.Contains(b.Finding, "audit, security and change records") {
		t.Errorf("finding = %q", b.Finding)
	}
	if len(b.Levers) != 3 {
		t.Fatalf("levers = %+v", b.Levers)
	}
	ret, drop, stop := b.Levers[0], b.Levers[1], b.Levers[2]
	if ret.Snippet != `{"retentionDays":30}` || !strings.Contains(ret.Irreversible, "deleted and cannot be restored") || !strings.Contains(ret.Keeps, "Ingest and Query cost do not change") {
		t.Errorf("retention lever = %+v", ret)
	}
	// The drop names the largest stream below WARN, never the ERROR one,
	// and says ingest cost does not change.
	if !strings.Contains(drop.Name, "INFO records of service shop") || !strings.Contains(drop.Snippet, `matchesValue(status, \"INFO\")`) ||
		!strings.Contains(drop.Keeps, "Ingest & Process cost does not change") || drop.Schema != schemaLogPipelines {
		t.Errorf("drop lever = %+v", drop)
	}
	if strings.Contains(drop.Snippet, "ERROR") {
		t.Errorf("the drop touches ERROR records: %s", drop.Snippet)
	}
	if stop.Schema != schemaLogStorage || !strings.Contains(stop.Where, "OneAgent") || !strings.Contains(stop.Irreversible, "no archive path") {
		t.Errorf("stop lever = %+v", stop)
	}
	// The services' rows: shares of the bucket's records and ingest cost.
	if v := u.LogVolume[0]; v.Service != "shop" || v.Status != "ERROR" || v.Share != 0.9 || v.Cost != 1.8 {
		t.Errorf("log volume = %+v", u.LogVolume)
	}
	for _, o := range u.Buckets[1:] {
		switch o.Name {
		case "audit_logs":
			// Unread too, and already kept for less than the window: a
			// question, with no retention lever and no stream to drop.
			if !o.Question || len(o.Levers) != 0 {
				t.Errorf("audit_logs = %+v", o)
			}
		default:
			if o.Question || o.Finding != "" || len(o.Levers) != 0 {
				t.Errorf("%s is never questioned: %+v", o.Name, o)
			}
		}
	}

	// One read of the table and no bucket of it is questioned: the log
	// does not say which bucket a query read.
	in.tables = append(in.tables, dynatrace.TableRead{Table: "logs", Class: dynatrace.ClassAPI, Runs: 1, Last: at})
	for _, o := range dynatraceBackendUsage(in).Buckets {
		if o.Finding != "" || o.Reads == 0 && o.Table == "logs" {
			t.Errorf("%s with its table read: %+v", o.Name, o)
		}
	}
	in.tables = in.tables[:1]

	// A billed query that names the bucket is a read of it. tvt's own is not.
	in.spend = []dynatrace.QuerySpend{{Capability: "Log Management & Analytics - Query", Digest: "abc", Table: "logs", Bucket: "app_logs", Class: dynatrace.ClassOwn, Queries: 3, Bytes: 1 << 30}}
	if got := dynatraceBackendUsage(in); !got.Buckets[0].Question || !got.QuerySpend[0].Own || got.QuerySpend[0].Sender != "tvt's own queries" || got.Buckets[0].QueryCost != 0.0035 {
		t.Errorf("tvt's own billed query counted as a read: %+v", got.Buckets[0])
	}
	in.spend[0].Class = dynatrace.ClassApp
	in.spend[0].App = "dynatrace.notebooks"
	if got := dynatraceBackendUsage(in); got.Buckets[0].Question || got.Buckets[0].Reads != 3 || got.QuerySpend[0].Sender != "app dynatrace.notebooks" {
		t.Errorf("a billed app query is a read: %+v", got.Buckets[0])
	}
	in.spend = nil

	// A query log too young to vouch for the window asks nothing.
	in.logCoverage = 0.5
	young := dynatraceBackendUsage(in).Buckets[0]
	if young.Question || len(young.Levers) != 0 || !strings.Contains(young.Finding, "Not judged") || !strings.Contains(young.Finding, "50%") {
		t.Errorf("young log = %+v", young)
	}
}

// A Full-Stack host is a question for its owner, never a recommendation,
// and the answer changes with whether anything read spans.
func TestDynatraceHostQuestion(t *testing.T) {
	in := usageInputs{window: 30, logCoverage: 1, hosts: []dynatrace.HostUsage{
		{Host: "HOST-A", FullStack: 96, Infrastructure: 0},
		{Host: "HOST-B", Infrastructure: 24},
	}}
	u := dynatraceBackendUsage(in)
	a, b := u.Hosts[0], u.Hosts[1]
	if a.Mode != "Full-Stack" || !strings.Contains(a.Question, "No logged query read spans in the last 30 days") || len(a.Levers) != 1 ||
		a.Levers[0].Snippet != `{"monitoringMode":"INFRA_ONLY"}` || !strings.Contains(a.Levers[0].Keeps, "Infrastructure Monitoring host-hours are billed for it instead") {
		t.Errorf("full-stack host = %+v", a)
	}
	if b.Mode != "Infrastructure" || b.Question != "" || len(b.Levers) != 0 {
		t.Errorf("infrastructure host = %+v", b)
	}
	in.tables = []dynatrace.TableRead{{Table: "spans", Class: dynatrace.ClassApp, Runs: 12}}
	if q := dynatraceBackendUsage(in).Hosts[0].Question; !strings.Contains(q, "Spans were queried 12 times") || !strings.Contains(q, "does not say for which host") {
		t.Errorf("question with span reads = %q", q)
	}
}

// Every snippet is checked against the schema the tenant serves, here
// the recorded ones. One that does not pass is withheld, and says so.
func TestDynatraceLeversChecked(t *testing.T) {
	f := newFakeDynatrace(t)
	c, err := newDynatraceClient(dynatrace.Options{Environment: "abc12345", PlatformToken: "a-platform-token"})
	if err != nil {
		t.Fatal(err)
	}
	in := usageInputs{window: 30, logCoverage: 1,
		buckets: []dynatrace.Bucket{{Name: "app_logs", Table: "logs", RetentionDays: 90, Records: 1000}},
		volumes: []dynatrace.LogVolume{{Bucket: "app_logs", Service: "shop", Status: "INFO", Records: 60}},
		hosts:   []dynatrace.HostUsage{{Host: "HOST-A", FullStack: 96}},
	}
	u := dynatraceBackendUsage(in)
	checkLevers(context.Background(), c, u)
	levers := append(append([]graph.Lever{}, u.Buckets[0].Levers...), u.Hosts[0].Levers...)
	if len(levers) != 4 {
		t.Fatalf("levers = %+v", levers)
	}
	for _, l := range levers {
		// The retention cut is a bucket definition, not a settings object.
		if want := l.Schema != ""; l.Checked != want || l.Snippet == "" {
			t.Errorf("%s: checked = %v, snippet %q", l.Name, l.Checked, l.Snippet)
		}
		var v any
		if err := json.Unmarshal([]byte(l.Snippet), &v); err != nil {
			t.Errorf("%s: snippet is not JSON: %v", l.Name, err)
		}
	}
	f.mu.Lock()
	var schemas, other int
	for _, h := range f.hits {
		switch {
		case strings.HasPrefix(h, "GET /platform/classic/environment-api/v2/settings/schemas/"):
			schemas++
		default:
			other++
		}
	}
	f.mu.Unlock()
	if schemas != 3 || other != 0 {
		t.Errorf("%d schema reads and %d other requests, want one read per schema and nothing else", schemas, other)
	}

	// A snippet the schema refuses is withheld.
	u = dynatraceBackendUsage(in)
	u.Hosts[0].Levers[0].Snippet = `{"monitoringMode":"NONE"}`
	checkLevers(context.Background(), c, u)
	if l := u.Hosts[0].Levers[0]; l.Checked || l.Snippet != "" || !strings.Contains(l.Where, "No snippet is shown: it did not pass the schema this tenant serves") {
		t.Errorf("a refused snippet was kept: %+v", l)
	}
	// So is one whose schema the token may not read.
	f.mu.Lock()
	f.refuse = map[string]string{"/platform/classic/environment-api/v2/settings/schemas/" + schemaHostMode: `{"error":{"code":403,"message":"Forbidden"}}`}
	f.mu.Unlock()
	u = dynatraceBackendUsage(in)
	checkLevers(context.Background(), c, u)
	if l := u.Hosts[0].Levers[0]; l.Checked || l.Snippet != "" || !strings.Contains(l.Where, "the schema could not be read") {
		t.Errorf("an unchecked snippet was kept: %+v", l)
	}
}

// A scan of the tenant as it answered with one OneAgent host in
// Full-Stack mode (Dec 28, 2026). The billing metric names no host and
// the Full-Stack billing events do, so the host's row, its question and
// its checked lever come from the two recorded answers. The billing
// usage is that day's too. Every other read is answered as on Dec 20 to
// 24, before the host was there.
func TestScanDynatraceOneAgentHost(t *testing.T) {
	setNowAt(t, time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	f := newFakeDynatrace(t)
	f.oneagent = true
	f.billing = "query/oneagent_billing_usage_summary_result.json"
	db := filepath.Join(t.TempDir(), "tvt.db")
	ctx := context.Background()
	var out strings.Builder
	if err := runScan(ctx, scanOptions{Source: "dynatrace", DB: db, Window: 30}, dynatraceEnv, &out); err != nil {
		t.Fatalf("the scan failed on the recorded answers of a tenant with a host: %v", err)
	}
	if want := "1 host billed, 1 billed query text; 1 question for an owner, no recommendation"; !strings.Contains(out.String(), want) {
		t.Errorf("output lacks %q:\n%s", want, out.String())
	}
	// Two requests more than a tenant with no host gets: the events read
	// and the read of the lever's schema. Still no write, no byte scanned
	// and no read of a billed table.
	if want := "footprint    21 requests (Buckets 1, Documents 4, Grail query 9, SLOs 2, Settings 4, Workflows 1), 0 writes; 0 bytes scanned by tvt's queries; each query capped at 1 GiB scanned, and none reads logs, spans or events; skipped: Workflows"; !strings.Contains(out.String(), want) {
		t.Errorf("output lacks %q:\n%s", want, out.String())
	}
	st, err := store.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	info, err := st.LatestScan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	u, err := st.BackendUsage(ctx, info.ID)
	if err != nil || u == nil {
		t.Fatal(u, err)
	}
	if len(u.Hosts) != 1 {
		t.Fatalf("hosts = %+v, want the one recorded host", u.Hosts)
	}
	h := u.Hosts[0]
	if h.Host != "HOST-0000000000000001" || h.Mode != "Full-Stack" || h.FullStack != 52 || h.Infrastructure != 0 || h.Foundation != 0 {
		t.Errorf("host row = %+v, want the host's 52 Full-Stack GiB-hours", h)
	}
	if !strings.Contains(h.Question, "Does anyone use traces or code-level data for the services on this host?") {
		t.Errorf("question = %q", h.Question)
	}
	if len(h.Levers) != 1 || !h.Levers[0].Checked || h.Levers[0].Schema != schemaHostMode || h.Levers[0].Snippet != `{"monitoringMode":"INFRA_ONLY"}` {
		t.Errorf("levers = %+v, want the mode change, checked against the recorded schema", h.Levers)
	}
	for _, n := range u.Notes {
		if strings.Contains(n, "No host monitoring was billed") {
			t.Errorf("a billed host and the note %q", n)
		}
	}
	// The billing usage lists the host's Full-Stack events under the
	// same host, with no price: tvt has no unit for the capability.
	billed, err := st.BilledUsage(ctx, info.ID)
	if err != nil {
		t.Fatal(err)
	}
	var fullStack int
	for _, b := range billed {
		if b.Capability != "Full-Stack Monitoring" {
			if b.Host != "" {
				t.Errorf("%s names the host %q", b.Capability, b.Host)
			}
			continue
		}
		fullStack++
		if b.Host != h.Host || b.Events != 52 || b.Key != "" || b.Cost != 0 || !strings.Contains(b.Method, "Not priced: tvt has no recorded billing event of this capability") {
			t.Errorf("Full-Stack billed usage = %+v", b)
		}
	}
	if fullStack != 1 {
		t.Errorf("%d Full-Stack rows in the billed usage, want 1: %+v", fullStack, billed)
	}
	// One metric read and one events read, and no query over a billed
	// table: the fake fails the test on any it does not know.
	f.mu.Lock()
	defer f.mu.Unlock()
	var metricReads, eventReads int
	for _, q := range f.queries {
		switch {
		case strings.HasPrefix(q, "timeseries {full_stack = sum(dt.billing.full_stack_monitoring.usage), "):
			metricReads++
		case strings.HasPrefix(q, hostEventsQuery):
			eventReads++
		}
	}
	if metricReads != 1 || eventReads != 1 {
		t.Errorf("%d host metric reads and %d host events reads, want one of each", metricReads, eventReads)
	}
}

// A scan of a tenant whose billing metric names its Full-Stack host
// stores the host's row and its question, and the usage survives the
// database. The answer is made up: the one recorded with a host names
// none in the metric (TestScanDynatraceOneAgentHost).
func TestScanDynatraceHosts(t *testing.T) {
	setNowAt(t, dynatraceScanTime)
	f := newFakeDynatrace(t)
	f.hosts = `[{"dt.entity.host":"HOST-0000000000000001","full_stack":96.5,"infrastructure":0.0,"foundation":0.0},{"dt.entity.host":null,"full_stack":0.0,"infrastructure":0.0,"foundation":0.0}]`
	db := filepath.Join(t.TempDir(), "tvt.db")
	ctx := context.Background()
	if err := runScan(ctx, scanOptions{Source: "dynatrace", DB: db, Window: 30}, dynatraceEnv, io.Discard); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	info, err := st.LatestScan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	u, err := st.BackendUsage(ctx, info.ID)
	if err != nil || u == nil {
		t.Fatal(u, err)
	}
	if len(u.Hosts) != 1 || u.Hosts[0].Host != "HOST-0000000000000001" || u.Hosts[0].FullStack != 96.5 || u.Hosts[0].Question == "" ||
		len(u.Hosts[0].Levers) != 1 || !u.Hosts[0].Levers[0].Checked {
		t.Errorf("hosts = %+v", u.Hosts)
	}
	for _, n := range u.Notes {
		if strings.Contains(n, "No host monitoring was billed") {
			t.Errorf("a billed host and the note %q", n)
		}
	}
}

// A token that may not read bucket definitions still gets a scan: the
// buckets are named as missing, with the scope, and nothing else fails.
func TestScanDynatraceBucketsRefused(t *testing.T) {
	setNowAt(t, dynatraceScanTime)
	f := newFakeDynatrace(t)
	f.refuse = map[string]string{"/platform/storage/management/v1/bucket-definitions": `{"error":{"code":403,"message":"Forbidden"}}`}
	db := filepath.Join(t.TempDir(), "tvt.db")
	ctx := context.Background()
	var out strings.Builder
	if err := runScan(ctx, scanOptions{Source: "dynatrace", DB: db, Window: 30}, dynatraceEnv, &out); err != nil {
		t.Fatal(err)
	}
	if want := "storage      buckets skipped: the token may not read bucket definitions (scope storage:bucket-definitions:read); 3 log volume rows"; !strings.Contains(out.String(), want) {
		t.Errorf("output lacks %q:\n%s", want, out.String())
	}
	st, err := store.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	info, _ := st.LatestScan(ctx)
	u, err := st.BackendUsage(ctx, info.ID)
	if err != nil || u == nil {
		t.Fatal(u, err)
	}
	if len(u.Buckets) != 0 || len(u.LogVolume) != 3 || len(u.QuerySpend) != 1 || !strings.Contains(u.Notes[0], "Forbidden") {
		t.Errorf("usage = %+v", u)
	}
}
