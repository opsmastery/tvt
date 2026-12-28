package dynatrace

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// The deep log source read against the answers recorded on the trial
// tenant on Dec 24, 2026: every record, and one record in ten.
func TestDeepLogSources(t *testing.T) {
	m, c := newMock(t)
	m.deep = "query/deep_log_sources_result.json"
	got, scanned, err := c.DeepLogSources(context.Background(), "default_logs", 30, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if m.contexts[0] != ClientContext {
		t.Errorf("the billed query was sent with client context %q, not tvt's: it would count as a reader", m.contexts[0])
	}
	if scanned != 1744233 {
		t.Errorf("scanned %d bytes, the recorded read scanned 1744233", scanned)
	}
	if got, want := m.bodies[0]["query"], recordedQuery(t, "query/deep_log_sources_request.json"); got != want {
		t.Errorf("query sent:\n%s\nrecorded with the fixture:\n%s", got, want)
	}
	// Every billed query carries a record limit and a scan limit, in the
	// request and in the query.
	if m.bodies[0]["maxResultRecords"] != float64(DeepRecords) || m.bodies[0]["defaultScanLimitGbytes"] != float64(1) {
		t.Errorf("limits sent = %v", m.bodies[0])
	}
	want := []LogSource{{"tvt-seed-debug", 5100, 118728}, {"tvt-seed-audit", 340, 9894}, {"tvt-seed-probe", 1, 14}}
	if len(got) != len(want) {
		t.Fatalf("sources = %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("source %d = %+v, want %+v", i, got[i], want[i])
		}
	}

	// One record in ten: the answer is marked sampled, and is the one
	// asked for. The source with one record is not in the sample.
	m.bodies = nil
	m.deep = "query/deep_log_sources_sampled_result.json"
	got, scanned, err = c.DeepLogSources(context.Background(), "default_logs", 30, 10, 1)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := m.bodies[0]["query"], recordedQuery(t, "query/deep_log_sources_sampled_request.json"); got != want {
		t.Errorf("query sent:\n%s\nrecorded with the fixture:\n%s", got, want)
	}
	if scanned != 164126 || len(got) != 2 || got[0] != (LogSource{"tvt-seed-debug", 481, 11194}) {
		t.Errorf("sampled: scanned %d, sources %+v", scanned, got)
	}

	// A sampled answer nobody asked for, and an unsampled one to a
	// sampling query, are both refused.
	if _, _, err := c.DeepLogSources(context.Background(), "default_logs", 30, 1, 1); err == nil || !strings.Contains(err.Error(), "sampled") {
		t.Errorf("a sampled answer to an unsampled query: err = %v", err)
	}
	m.deep = "query/deep_log_sources_result.json"
	if _, _, err := c.DeepLogSources(context.Background(), "default_logs", 30, 10, 1); err == nil || !strings.Contains(err.Error(), "not marked sampled") {
		t.Errorf("an unsampled answer to a sampling query: err = %v", err)
	}
}

// A read that stops at its scan limit returns no source, and says what
// it scanned all the same: those bytes are billed.
func TestDeepLogSourcesAtTheScanLimit(t *testing.T) {
	m, c := newMock(t)
	m.override[QueryExecutePath] = answer(200, `{"state":"SUCCEEDED","result":{"records":[{"log.source":"a","records":"5","content_bytes":50.0}],"metadata":{"grail":{"scannedBytes":1073741824,"sampled":false,"notifications":[{"severity":"WARNING","notificationType":"SCAN_LIMIT_GBYTES","message":"Your result has been limited"}]}}}}`)
	got, scanned, err := c.DeepLogSources(context.Background(), "default_logs", 30, 1, 1)
	var inc *IncompleteError
	if !errors.As(err, &inc) || inc.Type != "SCAN_LIMIT_GBYTES" || inc.ScannedBytes != GiB {
		t.Fatalf("err = %v, want an incomplete answer with its scanned bytes", err)
	}
	if got != nil || scanned != GiB {
		t.Errorf("sources %+v, scanned %d: want none and the GiB that was read", got, scanned)
	}
}

func TestDeepLogSourcesRefuses(t *testing.T) {
	m, c := newMock(t)
	for name, f := range map[string]func() error{
		"a bucket name with a quote": func() error {
			_, _, err := c.DeepLogSources(context.Background(), `x" | fetch spans`, 30, 1, 1)
			return err
		},
		"no scan limit": func() error {
			_, _, err := c.DeepLogSources(context.Background(), "default_logs", 30, 1, 0)
			return err
		},
		"no window": func() error { _, _, err := c.DeepLogSources(context.Background(), "default_logs", 0, 1, 1); return err },
		"an unknown sampling ratio": func() error {
			_, _, err := c.DeepLogSources(context.Background(), "default_logs", 30, 7, 1)
			return err
		},
	} {
		if f() == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if len(m.hit) != 0 {
		t.Errorf("a refused read sent %v", m.hit)
	}
}

func TestSamplingRatioFor(t *testing.T) {
	for _, c := range []struct {
		estimate, allowance int64
		ratio               int
		ok                  bool
	}{
		{0, GiB, 1, true},
		{GiB, GiB, 1, true},
		{GiB + 1, GiB, 10, true},
		{500 * GiB, GiB, 1000, true},
		{10000 * GiB, GiB, 10000, true},
		{10001 * GiB, GiB, 0, false},
		{1, 0, 0, false},
	} {
		if r, ok := SamplingRatioFor(c.estimate, c.allowance); r != c.ratio || ok != c.ok {
			t.Errorf("SamplingRatioFor(%d, %d) = %d, %v, want %d, %v", c.estimate, c.allowance, r, ok, c.ratio, c.ok)
		}
	}
}

// The deep span read against the answers recorded on the trial tenant on
// Dec 28, 2026: every span, and one span in ten. Every span there came
// from OneAgent and belongs to one service.
func TestDeepSpanServices(t *testing.T) {
	m, c := newMock(t)
	m.spans = "query/deep_span_services_result.json"
	got, scanned, err := c.DeepSpanServices(context.Background(), "default_spans", 30, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if m.contexts[0] != ClientContext {
		t.Errorf("the billed query was sent with client context %q, not tvt's: it would count as a reader", m.contexts[0])
	}
	if got, want := m.bodies[0]["query"], recordedQuery(t, "query/deep_span_services_request.json"); got != want {
		t.Errorf("query sent:\n%s\nrecorded with the fixture:\n%s", got, want)
	}
	if m.bodies[0]["maxResultRecords"] != float64(DeepRecords) || m.bodies[0]["defaultScanLimitGbytes"] != float64(1) {
		t.Errorf("limits sent = %v", m.bodies[0])
	}
	// The service is named by dt.service.name and dt.smartscape.service.
	// Every span carries an ingest size.
	want := SpanService{Service: "[::]:3000", ServiceID: "SERVICE-0000000000000001", Spans: 21419, Sized: 21419, IngestBytes: 22050905}
	if scanned != 25907526 || len(got) != 1 || got[0] != want {
		t.Errorf("scanned %d, services %+v", scanned, got)
	}

	m.bodies = nil
	m.spans = "query/deep_span_services_sampled_result.json"
	got, scanned, err = c.DeepSpanServices(context.Background(), "default_spans", 30, 10, 1)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := m.bodies[0]["query"], recordedQuery(t, "query/deep_span_services_sampled_request.json"); got != want {
		t.Errorf("query sent:\n%s\nrecorded with the fixture:\n%s", got, want)
	}
	want = SpanService{Service: "[::]:3000", ServiceID: "SERVICE-0000000000000001", Spans: 2121, Sized: 2121, IngestBytes: 2181969}
	if scanned != 2564950 || len(got) != 1 || got[0] != want {
		t.Errorf("sampled: scanned %d, services %+v", scanned, got)
	}

	// A sampled answer nobody asked for, and an unsampled one to a
	// sampling query, are both refused.
	if _, _, err := c.DeepSpanServices(context.Background(), "default_spans", 30, 1, 1); err == nil || !strings.Contains(err.Error(), "sampled") {
		t.Errorf("a sampled answer to an unsampled query: err = %v", err)
	}
	m.spans = "query/deep_span_services_result.json"
	if _, _, err := c.DeepSpanServices(context.Background(), "default_spans", 30, 10, 1); err == nil || !strings.Contains(err.Error(), "not marked sampled") {
		t.Errorf("an unsampled answer to a sampling query: err = %v", err)
	}
}

// What no tenant answer held, made up: a span named by service.name
// alone, spans that name no service, spans with no ingest size, and two
// answers for one service. None is dropped.
func TestDeepSpanServicesRows(t *testing.T) {
	m, c := newMock(t)
	m.override[QueryExecutePath] = answer(200, `{"state":"SUCCEEDED","result":{"records":[`+
		`{"dt.service.name":null,"service.name":null,"dt.smartscape.service":null,"spans":"7","sized":"0","ingest_bytes":null},`+
		`{"dt.service.name":"cart","service.name":"cart-a","dt.smartscape.service":"SERVICE-0000000000000002","spans":"4","sized":"4","ingest_bytes":400.0},`+
		`{"dt.service.name":"cart","service.name":"cart-b","dt.smartscape.service":"SERVICE-0000000000000002","spans":"6","sized":"5","ingest_bytes":500.0},`+
		`{"dt.service.name":null,"service.name":"otel-shop","dt.smartscape.service":null,"spans":"3","sized":"3","ingest_bytes":2000.0}`+
		`],"metadata":{"grail":{"scannedBytes":4096,"sampled":false,"notifications":[]}}}}`)
	got, scanned, err := c.DeepSpanServices(context.Background(), "default_spans", 30, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	want := []SpanService{
		{Service: "otel-shop", Spans: 3, Sized: 3, IngestBytes: 2000},
		{Service: "cart", ServiceID: "SERVICE-0000000000000002", Spans: 10, Sized: 9, IngestBytes: 900},
		{Spans: 7},
	}
	if scanned != 4096 || len(got) != len(want) {
		t.Fatalf("scanned %d, services %+v", scanned, got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("service %d = %+v, want %+v", i, got[i], want[i])
		}
	}

	// An answer that is not counts fails: it is never read as zero.
	for _, bad := range []string{
		`{"dt.service.name":"a","spans":"x","sized":"0","ingest_bytes":1.0}`,
		`{"dt.service.name":"a","spans":"1","sized":"2","ingest_bytes":1.0}`,
		`{"dt.service.name":"a","spans":"1","sized":"1","ingest_bytes":-1.0}`,
	} {
		m.override[QueryExecutePath] = answer(200, `{"state":"SUCCEEDED","result":{"records":[`+bad+`],"metadata":{"grail":{"scannedBytes":1,"sampled":false,"notifications":[]}}}}`)
		if _, _, err := c.DeepSpanServices(context.Background(), "default_spans", 30, 1, 1); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
}

// A span read that stops at its scan limit returns no service, and says
// what it scanned all the same: those bytes are billed.
func TestDeepSpanServicesAtTheScanLimit(t *testing.T) {
	m, c := newMock(t)
	m.override[QueryExecutePath] = answer(200, `{"state":"SUCCEEDED","result":{"records":[{"dt.service.name":"a","spans":"5","sized":"5","ingest_bytes":50.0}],"metadata":{"grail":{"scannedBytes":1073741824,"sampled":false,"notifications":[{"severity":"WARNING","notificationType":"SCAN_LIMIT_GBYTES","message":"Your result has been limited"}]}}}}`)
	got, scanned, err := c.DeepSpanServices(context.Background(), "default_spans", 30, 1, 1)
	var inc *IncompleteError
	if !errors.As(err, &inc) || inc.Type != "SCAN_LIMIT_GBYTES" || inc.ScannedBytes != GiB {
		t.Fatalf("err = %v, want an incomplete answer with its scanned bytes", err)
	}
	if got != nil || scanned != GiB {
		t.Errorf("services %+v, scanned %d: want none and the GiB that was read", got, scanned)
	}
}

func TestDeepSpanServicesRefuses(t *testing.T) {
	m, c := newMock(t)
	for name, f := range map[string]func() error{
		"a bucket name with a quote": func() error {
			_, _, err := c.DeepSpanServices(context.Background(), `x" | fetch logs`, 30, 1, 1)
			return err
		},
		"no scan limit": func() error {
			_, _, err := c.DeepSpanServices(context.Background(), "default_spans", 30, 1, 0)
			return err
		},
		"no window": func() error {
			_, _, err := c.DeepSpanServices(context.Background(), "default_spans", 0, 1, 1)
			return err
		},
		"an unknown sampling ratio": func() error {
			_, _, err := c.DeepSpanServices(context.Background(), "default_spans", 30, 7, 1)
			return err
		},
	} {
		if f() == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if len(m.hit) != 0 {
		t.Errorf("a refused read sent %v", m.hit)
	}
}
