package dynatrace

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
)

// A deep scan (tvt scan --source dynatrace --deep) sends the one kind
// of query a default scan never sends: DQL over the logs table, which
// Dynatrace bills by the bytes it scans. It is an opt-in with a budget.
// Nothing in this file runs without both.

// GiB is the unit Dynatrace bills scans in.
const GiB = 1 << 30

// SamplingRatios are the ratios Grail takes for fetch's samplingRatio:
// it reads one record in that many.
var SamplingRatios = []int{1, 10, 100, 1000, 10000}

// DeepRecords is the record limit of a deep query: sources per bucket.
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
