package dynatrace

import (
	"context"
	"fmt"
	"sort"
	"time"
)

// BilledUsage is what Dynatrace's billing usage events add up to for one
// capability, bucket, metric source and host in the window. The events
// are Dynatrace's near real-time estimate of the bill, not the invoice.
type BilledUsage struct {
	// Capability is the event's type, the capability's name on the bill:
	// "Metrics - Ingest & Process".
	Capability string
	// Bucket is the Grail bucket the usage is billed for, empty when the
	// event names none (a query is billed to who ran it, not to a bucket).
	Bucket string
	// MetricSource is a metric ingest event's monitoring_source ("other"
	// for metrics sent through the API), and Host the host of a host
	// monitoring event. Both are empty elsewhere.
	MetricSource, Host string
	// Events is how many billing events were summed.
	Events int64
	// Bytes, DataPoints and GiBHours are the sums of the events'
	// billed_bytes, data_points and billed_gibibyte_hours. An event
	// carries the one its capability is billed in.
	Bytes, DataPoints int64
	GiBHours          float64
	// First and Last are the first and last event's time.
	First, Last time.Time
}

// BillingLimits are the limits of the billing usage read. It scanned no
// bytes on the tenant ADR 0015 was written from.
var BillingLimits = Limits{ScanGiB: 1, Records: 100000}

// BillingUsage reads the last days days of billing usage events from
// dt.system.events, summed per capability, bucket, metric source and
// host, sorted by those. No event names a metric key, a log source or a
// user: what is billed inside a bucket is attributed elsewhere.
func (c *Client) BillingUsage(ctx context.Context, days int) ([]BilledUsage, int64, error) {
	if days <= 0 {
		return nil, 0, fmt.Errorf("dynatrace: billing window must be at least a day, got %d", days)
	}
	q := fmt.Sprintf(`fetch dt.system.events, from: now()-%dd, scanLimitGBytes: %d`+
		` | filter event.kind == "BILLING_USAGE_EVENT"`+
		` | dedup event.id`+
		` | summarize {events = count(), billed_bytes = sum(toLong(billed_bytes)), data_points = sum(toLong(data_points)),`+
		` gibibyte_hours = sum(toDouble(billed_gibibyte_hours)), first = min(timestamp), last = max(timestamp)},`+
		` by: {event.type, usage.bucket, monitoring_source, dt.smartscape.host}`+
		` | sort event.type asc, usage.bucket asc | limit %d`,
		days, BillingLimits.ScanGiB, BillingLimits.Records)
	res, err := c.Query(ctx, q, BillingLimits)
	if err != nil {
		return nil, 0, fmt.Errorf("billing usage: %w", err)
	}
	out := make([]BilledUsage, 0, len(res.Records))
	for i, r := range res.Records {
		u := BilledUsage{Capability: str(r["event.type"]), Bucket: str(r["usage.bucket"]),
			MetricSource: str(r["monitoring_source"]), Host: str(r["dt.smartscape.host"])}
		if u.Capability == "" {
			return nil, 0, fmt.Errorf("dynatrace: billing usage: record %d has no event.type", i)
		}
		for _, f := range []struct {
			name string
			dst  *int64
		}{{"events", &u.Events}, {"billed_bytes", &u.Bytes}, {"data_points", &u.DataPoints}} {
			if r[f.name] == nil {
				continue // a sum over events that lack the field
			}
			n, err := asInt(r[f.name])
			if err != nil {
				return nil, 0, fmt.Errorf("dynatrace: billing usage: record %d: %s: %w", i, f.name, err)
			}
			*f.dst = n
		}
		if v, ok := r["gibibyte_hours"].(float64); ok {
			u.GiBHours = v
		}
		if u.Events <= 0 || u.Bytes < 0 || u.DataPoints < 0 || u.GiBHours < 0 {
			return nil, 0, fmt.Errorf("dynatrace: billing usage: record %d (%s) has a count below zero or no events", i, u.Capability)
		}
		for _, f := range []struct {
			name string
			dst  *time.Time
		}{{"first", &u.First}, {"last", &u.Last}} {
			t, err := time.Parse(time.RFC3339Nano, str(r[f.name]))
			if err != nil {
				return nil, 0, fmt.Errorf("dynatrace: billing usage: record %d: %s: %w", i, f.name, err)
			}
			*f.dst = t.UTC()
		}
		out = append(out, u)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Capability != b.Capability {
			return a.Capability < b.Capability
		}
		if a.Bucket != b.Bucket {
			return a.Bucket < b.Bucket
		}
		if a.MetricSource != b.MetricSource {
			return a.MetricSource < b.MetricSource
		}
		return a.Host < b.Host
	})
	return out, res.ScannedBytes, nil
}

const gib = 1 << 30

// billedCapabilities maps a billing event type to its rate card key and
// to the quantity the rate card prices. Only capabilities with a recorded
// billing event are here (testdata/dynatrace/query/billing_usage_events_result.json),
// each checked against the account's own usage for the same day
// (account/usage.json):
//
//   - ingest and query bytes are GiB as they are;
//   - a retain event is one bucket's stored bytes for one hour, so a day
//     of them summed and divided by 24 is the day's GiB-days.
var billedCapabilities = map[string]struct {
	key, unit string
	quantity  func(BilledUsage) float64
}{
	"Metrics - Ingest & Process":                    {"METRICS_INGEST", "data points", func(u BilledUsage) float64 { return float64(u.DataPoints) }},
	"Log Management & Analytics - Ingest & Process": {"LOG_MANAGEMENT_INGEST", "GiB", func(u BilledUsage) float64 { return float64(u.Bytes) / gib }},
	"Log Management & Analytics - Retain":           {"LOG_MANAGEMENT_RETAIN", "GiB-days", func(u BilledUsage) float64 { return float64(u.Bytes) / gib / 24 }},
	"Log Management & Analytics - Query":            {"LOG_MANAGEMENT_ANALYZE", "GiB scanned", func(u BilledUsage) float64 { return float64(u.Bytes) / gib }},
}

// Quantity is the usage in the unit the rate card prices it in, with the
// rate card key. ok is false for a capability tvt has no recorded billing
// event for: its usage is listed and not priced.
func (u BilledUsage) Quantity() (key string, quantity float64, unit string, ok bool) {
	c, ok := billedCapabilities[u.Capability]
	if !ok {
		return "", 0, "", false
	}
	return c.key, c.quantity(u), c.unit, true
}
