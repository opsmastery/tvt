package dynatrace

import (
	"context"
	"fmt"
	"sort"
	"strconv"
)

// MetricSeries is one metric key and how many series it had in the
// window.
type MetricSeries struct {
	Key    string
	Series int64
}

// InventoryLimits are the limits of the metric inventory query. The
// query read no bytes on the tenant ADR 0015 was written from.
var InventoryLimits = Limits{ScanGiB: 1, Records: 100000}

// MaxInventoryDays is the longest lookback the inventory asks for. Grail
// answers the metrics command for the last 10 days only (a longer
// timeframe is refused with INVALID_METRICS_TIMEFRAME, seen on the tenant
// ADR 0015 was written from). One day is left as margin, so a request
// sent at the edge is not refused.
const MaxInventoryDays = 9

// InventoryDays is the lookback the inventory uses for a scan window.
func InventoryDays(windowDays int) int { return min(windowDays, MaxInventoryDays) }

// MetricInventory lists every metric key written in the last days days
// (at most MaxInventoryDays, see InventoryDays), with its series count,
// sorted by key. A key that stopped being written before that is not
// listed: it has no current series to cost or to drop. It is the inventory of a tenant
// whose classic Metrics API a platform token cannot read (ADR 0015).
// The scanned bytes are returned so the caller can record them.
func (c *Client) MetricInventory(ctx context.Context, days int) ([]MetricSeries, int64, error) {
	if days <= 0 {
		return nil, 0, fmt.Errorf("dynatrace: metric inventory window must be at least a day, got %d", days)
	}
	days = InventoryDays(days)
	dql := fmt.Sprintf("metrics from: now()-%dd | summarize series = count(), by: {metric.key} | sort metric.key asc | limit %d",
		days, InventoryLimits.Records)
	res, err := c.Query(ctx, dql, InventoryLimits)
	if err != nil {
		return nil, 0, fmt.Errorf("metric inventory: %w", err)
	}
	out := make([]MetricSeries, 0, len(res.Records))
	for _, r := range res.Records {
		key, _ := r["metric.key"].(string)
		if key == "" {
			return nil, 0, fmt.Errorf("dynatrace: metric inventory: a record has no metric.key")
		}
		n, err := asInt(r["series"])
		if err != nil {
			return nil, 0, fmt.Errorf("dynatrace: metric inventory: %s: series: %w", key, err)
		}
		out = append(out, MetricSeries{Key: key, Series: n})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, res.ScannedBytes, nil
}

// asInt reads a Grail long, which arrives as a JSON string ("200") and
// in some answers as a number.
func asInt(v any) (int64, error) {
	switch x := v.(type) {
	case string:
		return strconv.ParseInt(x, 10, 64)
	case float64:
		if x != float64(int64(x)) {
			return 0, fmt.Errorf("%v is not a whole number", x)
		}
		return int64(x), nil
	}
	return 0, fmt.Errorf("unexpected value %v", v)
}
