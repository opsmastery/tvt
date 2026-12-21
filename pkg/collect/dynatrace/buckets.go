package dynatrace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"sort"
)

// bucketDefinitionsPath lists the Grail buckets. With add-fields it also
// gives each bucket's record count and estimated size, read from the
// bucket's own bookkeeping: no query runs and nothing is scanned.
const bucketDefinitionsPath = "/platform/storage/management/v1/bucket-definitions"

// Bucket is one Grail bucket as its definition describes it.
type Bucket struct {
	// Name is the bucket's name and Table the Grail table it holds
	// (logs, spans, events, metrics).
	Name, Table string
	// Class is the bucket class ("live"), and Status its state.
	Class, Status string
	// RetentionDays is how long a record is kept.
	RetentionDays int
	// IncludedQueryDays is how many days of the bucket can be queried
	// with no query charge (Retain with Included Queries). Zero when
	// every query is billed by what it scans.
	IncludedQueryDays int
	// Records and StoredBytes are what the bucket holds now, the bytes
	// uncompressed and estimated by Dynatrace.
	Records, StoredBytes int64
}

// Buckets lists every bucket of the environment, sorted by name.
func (c *Client) Buckets(ctx context.Context) ([]Bucket, error) {
	var page struct {
		Buckets []struct {
			Name      string `json:"bucketName"`
			Table     string `json:"table"`
			Class     string `json:"bucketClass"`
			Status    string `json:"status"`
			Retention int    `json:"retentionDays"`
			Included  int    `json:"includedQueryLimitDays"`
			Records   int64  `json:"records"`
			Bytes     int64  `json:"estimatedUncompressedBytes"`
		} `json:"buckets"`
	}
	q := url.Values{"add-fields": {"estimatedUncompressedBytes,records"}}
	if err := c.Get(ctx, Platform, bucketDefinitionsPath, q, &page); err != nil {
		return nil, fmt.Errorf("bucket definitions: %w", err)
	}
	out := make([]Bucket, 0, len(page.Buckets))
	for i, b := range page.Buckets {
		if b.Name == "" || b.Table == "" {
			return nil, fmt.Errorf("dynatrace: bucket definitions: bucket %d has no name or no table", i)
		}
		if b.Retention < 0 || b.Records < 0 || b.Bytes < 0 {
			return nil, fmt.Errorf("dynatrace: bucket definitions: %s has a figure below zero", b.Name)
		}
		out = append(out, Bucket{Name: b.Name, Table: b.Table, Class: b.Class, Status: b.Status,
			RetentionDays: b.Retention, IncludedQueryDays: b.Included, Records: b.Records, StoredBytes: b.Bytes})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// LogVolume is how many log records one service wrote into one bucket
// with one status, from Dynatrace's own free metric of log records.
//
// The metric names a service, a status and a bucket. It does not name a
// log.source, and a record's size is not in it: what a source inside a
// service costs cannot be read without a billed query over the logs.
type LogVolume struct {
	// Bucket is empty for records the metric counted without naming a
	// bucket, Service for records with no service.name.
	Bucket, Service, Status string
	// Source is the ingest path the records came through
	// ("/api/v2/logs/ingest").
	Source  string
	Records int64
}

// LogVolumeLimits bound the log volume read: a metric query, which
// scanned no bytes on the tenant ADR 0015 was written from.
var LogVolumeLimits = Limits{ScanGiB: 1, Records: 100000}

// LogVolumes counts the log records of the last days days per service,
// status, bucket and ingest path. Dynatrace answers metric queries for
// ten days at most, so days is clamped like the metric inventory's.
func (c *Client) LogVolumes(ctx context.Context, days int) ([]LogVolume, int64, error) {
	if days <= 0 {
		return nil, 0, fmt.Errorf("dynatrace: log volume window must be at least a day, got %d", days)
	}
	q := fmt.Sprintf(`timeseries records = sum(dt.log.status_per_entity_count),`+
		` by: {service.name, status, orig.dt.system.bucket, dt.openpipeline.source}, from: now()-%dd, interval: 24h`+
		` | fields service.name, status, orig.dt.system.bucket, dt.openpipeline.source, records = arraySum(records)`+
		` | limit %d`, InventoryDays(days), LogVolumeLimits.Records)
	res, err := c.Query(ctx, q, LogVolumeLimits)
	if err != nil {
		return nil, 0, fmt.Errorf("log volume: %w", err)
	}
	out := make([]LogVolume, 0, len(res.Records))
	for i, r := range res.Records {
		v := LogVolume{Bucket: str(r["orig.dt.system.bucket"]), Service: str(r["service.name"]),
			Status: str(r["status"]), Source: str(r["dt.openpipeline.source"])}
		if r["records"] != nil {
			n, err := asInt(r["records"])
			if err != nil {
				return nil, 0, fmt.Errorf("dynatrace: log volume: record %d: %w", i, err)
			}
			v.Records = n
		}
		if v.Records < 0 {
			return nil, 0, fmt.Errorf("dynatrace: log volume: record %d has a count below zero", i)
		}
		if v.Records == 0 {
			continue
		}
		out = append(out, v)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Bucket != b.Bucket {
			return a.Bucket < b.Bucket
		}
		if a.Service != b.Service {
			return a.Service < b.Service
		}
		if a.Status != b.Status {
			return a.Status < b.Status
		}
		return a.Source < b.Source
	})
	return out, res.ScannedBytes, nil
}

// HostUsage is what one host's monitoring was billed in the window,
// from Dynatrace's own billing metrics. Each figure is in the unit its
// mode is billed in: Full-Stack in memory GiB-hours, Infrastructure and
// Foundation & Discovery in host-hours.
//
// The tenant ADR 0015 was written from has no OneAgent, so no host row
// was ever recorded: the reader is checked against a constructed answer
// only, and the report says so.
type HostUsage struct {
	Host                                  string
	FullStack, Infrastructure, Foundation float64
}

// Mode is the monitoring mode the billing shows: the dearest one the
// host was billed in.
func (h HostUsage) Mode() string {
	switch {
	case h.FullStack > 0:
		return "Full-Stack"
	case h.Infrastructure > 0:
		return "Infrastructure"
	case h.Foundation > 0:
		return "Foundation & Discovery"
	}
	return ""
}

// HostLimits bound the host billing read: a metric query.
var HostLimits = Limits{ScanGiB: 1, Records: 100000}

// HostBilling reads the last days days of host monitoring usage per
// host, sorted by host. A tenant with no monitored host answers one row
// with no host and zeros, which is no row here.
func (c *Client) HostBilling(ctx context.Context, days int) ([]HostUsage, int64, error) {
	if days <= 0 {
		return nil, 0, fmt.Errorf("dynatrace: host billing window must be at least a day, got %d", days)
	}
	q := fmt.Sprintf(`timeseries {full_stack = sum(dt.billing.full_stack_monitoring.usage),`+
		` infrastructure = sum(dt.billing.infrastructure_monitoring.usage),`+
		` foundation = sum(dt.billing.foundation_and_discovery.usage)},`+
		` by: {dt.entity.host}, union: true, from: now()-%dd, interval: 24h`+
		` | fields dt.entity.host, full_stack = arraySum(full_stack), infrastructure = arraySum(infrastructure), foundation = arraySum(foundation)`+
		` | limit %d`, InventoryDays(days), HostLimits.Records)
	res, err := c.Query(ctx, q, HostLimits)
	if err != nil {
		return nil, 0, fmt.Errorf("host billing: %w", err)
	}
	var out []HostUsage
	for i, r := range res.Records {
		h := HostUsage{Host: str(r["dt.entity.host"])}
		for _, f := range []struct {
			name string
			dst  *float64
		}{{"full_stack", &h.FullStack}, {"infrastructure", &h.Infrastructure}, {"foundation", &h.Foundation}} {
			switch v := r[f.name].(type) {
			case nil:
			case float64:
				*f.dst = v
			default:
				return nil, 0, fmt.Errorf("dynatrace: host billing: record %d: %s is not a number", i, f.name)
			}
			if *f.dst < 0 {
				return nil, 0, fmt.Errorf("dynatrace: host billing: record %d: %s is below zero", i, f.name)
			}
		}
		if h.Mode() == "" {
			continue // nothing billed: the row of zeros a tenant with no host answers
		}
		if h.Host == "" {
			return nil, 0, fmt.Errorf("dynatrace: host billing: record %d is billed and names no host", i)
		}
		out = append(out, h)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Host < out[j].Host })
	return out, res.ScannedBytes, nil
}

// QuerySpend is the billed queries of one text from one sender: what a
// question cost. A billing event of a query carries the query's ID, and
// the query log holds the text, table, bucket and sender under the same
// ID.
type QuerySpend struct {
	// Capability is the billing event's type, as in BilledUsage.
	Capability string
	// Digest stands for the query's text: the first 12 hex digits of its
	// SHA-256. The text itself stays in Dynatrace. Empty when no logged
	// query matched the billing events' IDs.
	Digest string
	// Table and Bucket are what the query log says the query read.
	Table, Bucket string
	// Class is who sent it (ClassOwn, ClassApp, ClassSystem, ClassAPI),
	// and App and Source the sender as logged.
	Class, App, Source string
	// Dashboard is the dashboard's document ID when the Dashboards app
	// sent it.
	Dashboard string
	// Queries is how many billed runs were summed, Bytes what they were
	// billed for.
	Queries, Bytes int64
}

// QuerySpendLimits bound the query spend read. It reads dt.system.events
// twice, which scanned no bytes on the tenant ADR 0015 was written from.
var QuerySpendLimits = Limits{ScanGiB: 1, Records: 100000}

// QuerySpends reads the last days days of query billing events joined to
// the query log, summed per query text and sender, dearest first. tvt's
// own billed queries are in it, classed ClassOwn.
func (c *Client) QuerySpends(ctx context.Context, days int) ([]QuerySpend, int64, error) {
	if days <= 0 {
		return nil, 0, fmt.Errorf("dynatrace: query spend window must be at least a day, got %d", days)
	}
	q := fmt.Sprintf(`fetch dt.system.events, from: now()-%dd, scanLimitGBytes: %d`+
		` | filter event.kind == "BILLING_USAGE_EVENT" and isNotNull(query_id)`+
		` | dedup event.id`+
		` | fields query_id, capability = event.type, billed_bytes = toLong(billed_bytes)`+
		` | join [fetch dt.system.events, from: now()-%dd | filter event.kind == "QUERY_EXECUTION_EVENT"`+
		` | fields query_id, query_string, table, bucket, source = client.source, app = client.application_context, context = client.client_context],`+
		` on: {query_id}, kind: leftOuter, prefix: "q."`+
		` | summarize {queries = count(), billed_bytes = sum(billed_bytes)},`+
		` by: {capability, q.query_string, q.table, q.bucket, q.source, q.app, q.context}`+
		` | sort billed_bytes desc | limit %d`,
		days, QuerySpendLimits.ScanGiB, days, QuerySpendLimits.Records)
	res, err := c.Query(ctx, q, QuerySpendLimits)
	if err != nil {
		return nil, 0, fmt.Errorf("query spend: %w", err)
	}
	type key struct{ capability, digest, table, bucket, class, app, source string }
	sums := map[key]*QuerySpend{}
	var order []key
	for i, r := range res.Records {
		s := QuerySpend{Capability: str(r["capability"]), Table: str(r["q.table"]), Bucket: str(r["q.bucket"]),
			App: str(r["q.app"]), Source: str(r["q.source"])}
		if s.Capability == "" {
			return nil, 0, fmt.Errorf("dynatrace: query spend: record %d has no capability", i)
		}
		if text := str(r["q.query_string"]); text != "" {
			sum := sha256.Sum256([]byte(text))
			s.Digest = hex.EncodeToString(sum[:])[:12]
		}
		switch ctxName := str(r["q.context"]); {
		case ctxName == c.clientContext() || ctxName == ClientContext || ctxName == captureContext:
			s.Class = ClassOwn
		case s.App != "":
			s.Class = ClassApp
			s.Dashboard = dashboardID(s.App, s.Source)
		case s.Source != "":
			s.Class = ClassSystem
		default:
			s.Class = ClassAPI
		}
		for _, f := range []struct {
			name string
			dst  *int64
		}{{"queries", &s.Queries}, {"billed_bytes", &s.Bytes}} {
			if r[f.name] == nil {
				continue
			}
			n, err := asInt(r[f.name])
			if err != nil {
				return nil, 0, fmt.Errorf("dynatrace: query spend: record %d: %s: %w", i, f.name, err)
			}
			*f.dst = n
		}
		if s.Queries <= 0 || s.Bytes < 0 {
			return nil, 0, fmt.Errorf("dynatrace: query spend: record %d has no query or bytes below zero", i)
		}
		// Two texts can share a digest's row only by being the same text.
		k := key{s.Capability, s.Digest, s.Table, s.Bucket, s.Class, s.App, s.Source}
		if have := sums[k]; have != nil {
			have.Queries += s.Queries
			have.Bytes += s.Bytes
			continue
		}
		sums[k] = &s
		order = append(order, k)
	}
	out := make([]QuerySpend, 0, len(order))
	for _, k := range order {
		out = append(out, *sums[k])
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Bytes != b.Bytes {
			return a.Bytes > b.Bytes
		}
		if a.Capability != b.Capability {
			return a.Capability < b.Capability
		}
		if a.Digest != b.Digest {
			return a.Digest < b.Digest
		}
		if a.Class != b.Class {
			return a.Class < b.Class
		}
		return a.Source+a.App < b.Source+b.App
	})
	return out, res.ScannedBytes, nil
}
