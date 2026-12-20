package dynatrace

import (
	"context"
	"fmt"
	"strings"
)

// dataPointBatch is how many metric keys one data point query counts.
// Grail refuses more than 10 in one timeseries command
// (TOO_MANY_METRIC_KEYS_IN_TIMESERIES).
const dataPointBatch = 10

// MetricDataPoints counts the data points ingested for each key in the
// last days days (at most MaxInventoryDays): what Dynatrace bills metric
// ingest by. It is sum(key, rollup: count): on the tenant ADR 0015 was
// written from, sending the same series twice within a minute raised it
// by two per series, while count() at a one-minute interval rose by one.
// A key with no data counts 0. The queries scanned no bytes there.
func (c *Client) MetricDataPoints(ctx context.Context, keys []string, days int) (map[string]int64, int64, error) {
	if days <= 0 {
		return nil, 0, fmt.Errorf("dynatrace: data point window must be at least a day, got %d", days)
	}
	days = InventoryDays(days)
	out := make(map[string]int64, len(keys))
	var scanned int64
	for start := 0; start < len(keys); start += dataPointBatch {
		batch := keys[start:min(start+dataPointBatch, len(keys))]
		var aggs, sums []string
		for i, k := range batch {
			if k == "" || strings.ContainsAny(k, "`\n\r") {
				return nil, 0, fmt.Errorf("dynatrace: metric key %q cannot be written in a query", k)
			}
			aggs = append(aggs, fmt.Sprintf("p%d = sum(`%s`, rollup: count)", i, k))
			sums = append(sums, fmt.Sprintf("p%d = arraySum(p%d)", i, i))
		}
		// union keeps the row when a key has no data: without it one
		// empty key empties the whole answer.
		dql := fmt.Sprintf("timeseries {%s}, union: true, from: now()-%dd, interval: 24h | fields %s",
			strings.Join(aggs, ", "), days, strings.Join(sums, ", "))
		res, err := c.Query(ctx, dql, Limits{ScanGiB: 1, Records: 10})
		if err != nil {
			return nil, 0, fmt.Errorf("metric data points: %w", err)
		}
		scanned += res.ScannedBytes
		if len(res.Records) > 1 {
			return nil, 0, fmt.Errorf("dynatrace: metric data points: %d rows, want one", len(res.Records))
		}
		for i, k := range batch {
			out[k] = 0
			if len(res.Records) == 0 {
				continue
			}
			v, ok := res.Records[0][fmt.Sprintf("p%d", i)]
			if !ok || v == nil {
				continue
			}
			n, err := asInt(v)
			if err != nil {
				return nil, 0, fmt.Errorf("dynatrace: metric data points: %s: %w", k, err)
			}
			out[k] = n
		}
	}
	return out, scanned, nil
}

// BuiltIn reports whether a metric key is one of Dynatrace's own (dt.*).
// tvt prices them per data point like any other key and says so on each:
// a contract can include some with host or application monitoring.
func BuiltIn(key string) bool { return strings.HasPrefix(key, "dt.") }
