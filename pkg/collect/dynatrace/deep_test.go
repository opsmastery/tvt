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
