package dynatrace

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
)

// A deep scan (tvt scan --source dynatrace --deep) sends the one kind
// of query a default scan never sends: DQL over the logs and the spans
// tables, which Dynatrace bills by the bytes it scans. It is an opt-in
// with a budget. Nothing in this file runs without both.

// GiB is the unit Dynatrace bills scans in.
const GiB = 1 << 30

// SamplingRatios are the ratios Grail takes for fetch's samplingRatio:
// it reads one record in that many.
var SamplingRatios = []int{1, 10, 100, 1000, 10000}

// DeepRecords is the record limit of a deep query: log sources, or
// services, per bucket.
const DeepRecords = 100000

// SamplingRatioFor is the smallest ratio that brings an estimated scan
// of estimate bytes under allowance bytes. ok is false when no ratio
// does: the read must not be sent.
func SamplingRatioFor(estimate, allowance int64) (ratio int, ok bool) {
	if allowance <= 0 {
		return 0, false
	}
	for _, r := range SamplingRatios {
		if estimate/int64(r) <= allowance {
			return r, true
		}
	}
	return 0, false
}

// LogSource is what one log.source wrote into one bucket, measured by a
// billed query over the logs.
type LogSource struct {
	// Source is the record's log.source, empty for records with none.
	Source string
	// Records and ContentBytes are what the query counted: the records
	// it read and the length of their content. With a sampling ratio
	// above 1 they are the sample's, not the bucket's.
	Records, ContentBytes int64
}

// bucketName is what a bucket name may hold: it goes into a query.
var bucketName = regexp.MustCompile(`^[a-z0-9_-]{1,100}$`)

// DeepLogSourcesQuery is the query DeepLogSources sends.
func DeepLogSourcesQuery(bucket string, days, ratio, scanGiB int) string {
	sample := ""
	if ratio > 1 {
		sample = fmt.Sprintf("samplingRatio: %d, ", ratio)
	}
	return fmt.Sprintf(`fetch logs, from: now()-%dd, %sscanLimitGBytes: %d`+
		` | filter dt.system.bucket == "%s"`+
		` | summarize {records = count(), content_bytes = sum(stringLength(content))}, by: {log.source}`+
		` | limit %d`, days, sample, scanGiB, bucket, DeepRecords)
}

// DeepLogSources counts the records and content bytes of each
// log.source in one logs bucket over the last days days, reading one
// record in ratio and scanning at most scanGiB. The query is billed.
//
// scanned is what Grail read, also when the read failed because its
// scan limit was reached (an *IncompleteError): the caller counts it
// against its budget either way.
func (c *Client) DeepLogSources(ctx context.Context, bucket string, days, ratio, scanGiB int) (sources []LogSource, scanned int64, err error) {
	if !bucketName.MatchString(bucket) {
		return nil, 0, fmt.Errorf("dynatrace: bucket name %q cannot go into a query", bucket)
	}
	if days <= 0 || scanGiB <= 0 {
		return nil, 0, errors.New("dynatrace: a deep log read needs a window and a scan limit")
	}
	known := false
	for _, r := range SamplingRatios {
		known = known || r == ratio
	}
	if !known {
		return nil, 0, fmt.Errorf("dynatrace: %d is not a sampling ratio Grail takes", ratio)
	}
	res, err := c.Query(ctx, DeepLogSourcesQuery(bucket, days, ratio, scanGiB), Limits{ScanGiB: scanGiB, Records: DeepRecords, Sampled: ratio > 1})
	if err != nil {
		var inc *IncompleteError
		if errors.As(err, &inc) {
			scanned = inc.ScannedBytes
		}
		return nil, scanned, fmt.Errorf("log sources of %s: %w", bucket, err)
	}
	for i, r := range res.Records {
		s := LogSource{Source: str(r["log.source"])}
		for name, to := range map[string]*int64{"records": &s.Records, "content_bytes": &s.ContentBytes} {
			if r[name] == nil {
				continue
			}
			n, err := asInt(r[name])
			if err != nil || n < 0 {
				return nil, res.ScannedBytes, fmt.Errorf("dynatrace: log sources of %s: record %d: %s is not a count", bucket, i, name)
			}
			*to = n
		}
		sources = append(sources, s)
	}
	sort.SliceStable(sources, func(i, j int) bool {
		if sources[i].ContentBytes != sources[j].ContentBytes {
			return sources[i].ContentBytes > sources[j].ContentBytes
		}
		return sources[i].Source < sources[j].Source
	})
	return sources, res.ScannedBytes, nil
}

// TraceIngest is the type of the billing events Dynatrace records trace
// ingest with, per spans bucket.
const TraceIngest = "Traces - Ingest & Process"

// SpanService is what one service wrote into one spans bucket, measured
// by a billed query over the spans.
//
// On the tenant this was written from (Dec 28, 2026), every span came
// from OneAgent and named its service twice: dt.service.name, the name
// Dynatrace gives the service, and dt.smartscape.service, its entity ID.
// None carried service.name, the attribute an OpenTelemetry SDK sets: it
// is read as the name of a span that has no dt.service.name, and no
// recorded answer holds one.
type SpanService struct {
	// Service is the span's dt.service.name, or its service.name where
	// that is empty. Empty for spans that name no service.
	Service string
	// ServiceID is the span's dt.smartscape.service, empty for spans
	// that carry none.
	ServiceID string
	// Spans is how many spans the query counted, Sized how many of them
	// carry dt.ingest.size, and IngestBytes the sum of those sizes: the
	// bytes Dynatrace counts a span as on ingest, which is what its trace
	// ingest billing events add up. With a sampling ratio above 1 all
	// three are the sample's, not the bucket's.
	Spans, Sized, IngestBytes int64
}

// DeepSpanServicesQuery is the query DeepSpanServices sends. It returns
// counts and sizes per service: no span, no attribute value and no trace
// ID.
func DeepSpanServicesQuery(bucket string, days, ratio, scanGiB int) string {
	sample := ""
	if ratio > 1 {
		sample = fmt.Sprintf("samplingRatio: %d, ", ratio)
	}
	return fmt.Sprintf(`fetch spans, from: now()-%dd, %sscanLimitGBytes: %d`+
		` | filter dt.system.bucket == "%s"`+
		` | summarize {spans = count(), sized = countIf(isNotNull(dt.ingest.size)), ingest_bytes = sum(dt.ingest.size)},`+
		` by: {dt.service.name, service.name, dt.smartscape.service}`+
		` | limit %d`, days, sample, scanGiB, bucket, DeepRecords)
}

// DeepSpanServices counts the spans and their ingest bytes per service
// in one spans bucket over the last days days, reading one span in ratio
// and scanning at most scanGiB. The query is billed.
//
// Spans that name no service are one row with an empty Service and
// ServiceID: they are counted, not dropped. scanned is what Grail read,
// also when the read failed because its scan limit was reached (an
// *IncompleteError): the caller counts it against its budget either way.
func (c *Client) DeepSpanServices(ctx context.Context, bucket string, days, ratio, scanGiB int) (services []SpanService, scanned int64, err error) {
	if !bucketName.MatchString(bucket) {
		return nil, 0, fmt.Errorf("dynatrace: bucket name %q cannot go into a query", bucket)
	}
	if days <= 0 || scanGiB <= 0 {
		return nil, 0, errors.New("dynatrace: a deep span read needs a window and a scan limit")
	}
	known := false
	for _, r := range SamplingRatios {
		known = known || r == ratio
	}
	if !known {
		return nil, 0, fmt.Errorf("dynatrace: %d is not a sampling ratio Grail takes", ratio)
	}
	res, err := c.Query(ctx, DeepSpanServicesQuery(bucket, days, ratio, scanGiB), Limits{ScanGiB: scanGiB, Records: DeepRecords, Sampled: ratio > 1})
	if err != nil {
		var inc *IncompleteError
		if errors.As(err, &inc) {
			scanned = inc.ScannedBytes
		}
		return nil, scanned, fmt.Errorf("span services of %s: %w", bucket, err)
	}
	// One row per name and ID: a span is named by dt.service.name first,
	// so two answers that differ in service.name alone are one service.
	type key struct{ service, id string }
	at := map[key]int{}
	for i, r := range res.Records {
		k := key{str(r["dt.service.name"]), str(r["dt.smartscape.service"])}
		if k.service == "" {
			k.service = str(r["service.name"])
		}
		var row SpanService
		for _, f := range []struct {
			name string
			to   *int64
		}{{"spans", &row.Spans}, {"sized", &row.Sized}, {"ingest_bytes", &row.IngestBytes}} {
			if r[f.name] == nil {
				continue // a sum over spans that carry no size
			}
			n, err := asInt(r[f.name])
			if err != nil || n < 0 {
				return nil, res.ScannedBytes, fmt.Errorf("dynatrace: span services of %s: record %d: %s is not a count", bucket, i, f.name)
			}
			*f.to = n
		}
		if row.Sized > row.Spans {
			return nil, res.ScannedBytes, fmt.Errorf("dynatrace: span services of %s: record %d: more sized spans than spans", bucket, i)
		}
		j, seen := at[k]
		if !seen {
			at[k] = len(services)
			services = append(services, SpanService{Service: k.service, ServiceID: k.id})
			j = len(services) - 1
		}
		services[j].Spans += row.Spans
		services[j].Sized += row.Sized
		services[j].IngestBytes += row.IngestBytes
	}
	sort.SliceStable(services, func(i, j int) bool {
		a, b := services[i], services[j]
		if a.IngestBytes != b.IngestBytes {
			return a.IngestBytes > b.IngestBytes
		}
		if a.Spans != b.Spans {
			return a.Spans > b.Spans
		}
		if a.Service != b.Service {
			return a.Service < b.Service
		}
		return a.ServiceID < b.ServiceID
	})
	return services, res.ScannedBytes, nil
}
