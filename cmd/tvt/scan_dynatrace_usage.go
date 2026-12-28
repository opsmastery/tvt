package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/opsmastery/tvt/internal/httpx"
	"github.com/opsmastery/tvt/pkg/collect/dynatrace"
	"github.com/opsmastery/tvt/pkg/cost"
	"github.com/opsmastery/tvt/pkg/graph"
	"github.com/opsmastery/tvt/pkg/score"
)

// The settings schemas a lever's snippet is an object of.
const (
	schemaLogPipelines = "builtin:openpipeline.logs.pipelines"
	schemaLogStorage   = "builtin:logmonitoring.log-storage-settings"
	schemaHostMode     = "builtin:host.monitoring.mode"
)

// dynatracePrice is the card's price for one rate card key, 0 without.
func dynatracePrice(card *cost.PriceCard, key string) float64 {
	if card == nil || card.Dynatrace == nil {
		return 0
	}
	return card.Dynatrace.Capabilities[key]
}

// usageInputs is what the backend usage is assembled from.
type usageInputs struct {
	window  int // days the billed figures cover
	buckets []dynatrace.Bucket
	volumes []dynatrace.LogVolume
	hosts   []dynatrace.HostUsage
	spend   []dynatrace.QuerySpend
	billed  []dynatrace.BilledUsage
	tables  []dynatrace.TableRead
	// logCoverage is the share of the window the query log reaches back,
	// and minCoverage the least that lets tvt call anything unread
	// (tvt.yaml min_coverage; 0 means the default).
	logCoverage, minCoverage float64
	card                     *cost.PriceCard
}

// readDynatraceUsage reads the tenant's buckets, log volume, host
// billing and query spend (S24), and returns them with the bytes its
// queries scanned. Every read is required.
func readDynatraceUsage(ctx context.Context, c *dynatrace.Client, in usageInputs) (*graph.BackendUsage, int64, error) {
	var scanned int64
	var err error
	// A token that may not read bucket definitions still gets the rest:
	// the section says the buckets are missing, and why.
	var refused string
	if in.buckets, err = c.Buckets(httpx.Optional(ctx)); err != nil {
		var he *dynatrace.HTTPError
		if !errors.As(err, &he) || he.Status != 401 && he.Status != 403 {
			return nil, 0, err
		}
		refused = he.Msg
		if refused == "" {
			refused = fmt.Sprintf("HTTP %d", he.Status)
		}
	}
	var n int64
	if in.volumes, n, err = c.LogVolumes(ctx, in.window); err != nil {
		return nil, 0, err
	}
	scanned += n
	if in.hosts, n, err = c.HostBilling(ctx, in.window); err != nil {
		return nil, 0, err
	}
	scanned += n
	if in.spend, n, err = c.QuerySpends(ctx, in.window); err != nil {
		return nil, 0, err
	}
	scanned += n
	u := dynatraceBackendUsage(in)
	if refused != "" {
		u.Notes = append([]string{"Buckets are not shown: the token may not read bucket definitions (" + refused +
			"). Add the scope storage:bucket-definitions:read to see what each bucket holds, its retention, and the questions and levers that depend on them."}, u.Notes...)
	}
	checkLevers(ctx, c, u)
	return u, scanned, nil
}

// dynatraceBackendUsage assembles the report's storage, host and query
// rows. Every finding is a question for the owner: the query log names
// the table a query read and masks the values it filtered on, so tvt
// cannot say which bucket, service or host a read was about.
func dynatraceBackendUsage(in usageInputs) *graph.BackendUsage {
	u := &graph.BackendUsage{Days: in.window, VolumeDays: dynatrace.InventoryDays(in.window),
		Buckets: []graph.StorageBucket{}, LogVolume: []graph.LogVolume{}, Hosts: []graph.HostBilling{}, QuerySpend: []graph.QuerySpend{}}

	// Reads of each table, tvt's own already dropped by ObservedReads.
	type read struct {
		runs int64
		last time.Time
	}
	reads := map[string]read{}
	for _, t := range in.tables {
		r := reads[t.Table]
		r.runs += t.Runs
		if t.Last.After(r.last) {
			r.last = t.Last
		}
		reads[t.Table] = r
	}

	// Query spend, with each capability's total for the shares.
	capBytes := map[string]int64{}
	for _, s := range in.spend {
		capBytes[s.Capability] += s.Bytes
	}
	bucketQuery := map[string]*graph.StorageBucket{}
	queryOf := func(name string) *graph.StorageBucket {
		if bucketQuery[name] == nil {
			bucketQuery[name] = &graph.StorageBucket{}
		}
		return bucketQuery[name]
	}
	for _, s := range in.spend {
		row := graph.QuerySpend{Capability: s.Capability, Digest: s.Digest, Table: s.Table, Bucket: s.Bucket,
			Own: s.Class == dynatrace.ClassOwn, Queries: s.Queries, Sender: spendSender(s)}
		key, q, _, ok := dynatrace.BilledUsage{Capability: s.Capability, Bytes: s.Bytes}.Quantity()
		if ok {
			row.Key, row.GiB = key, q
			row.Cost = q * dynatracePrice(in.card, key)
		} else {
			row.GiB = float64(s.Bytes) / (1 << 30)
		}
		if capBytes[s.Capability] > 0 {
			row.Share = float64(s.Bytes) / float64(capBytes[s.Capability])
		}
		if s.Bucket != "" {
			b := queryOf(s.Bucket)
			b.QueryGiB += row.GiB
			b.QueryCost += row.Cost
			if !row.Own {
				// A billed query names its bucket: a read of it, whatever
				// the query log's own rows hold.
				b.Reads += s.Queries
			}
		}
		u.QuerySpend = append(u.QuerySpend, row)
	}

	// Billed ingest and retain per bucket, from the billing events.
	billedBy := map[string]*graph.StorageBucket{}
	for _, b := range in.billed {
		if b.Bucket == "" {
			continue
		}
		key, q, unit, ok := b.Quantity()
		if !ok {
			continue
		}
		if billedBy[b.Bucket] == nil {
			billedBy[b.Bucket] = &graph.StorageBucket{}
		}
		row := billedBy[b.Bucket]
		switch {
		case unit == "GiB" && strings.HasSuffix(key, "_INGEST"):
			row.IngestGiB += q
			row.IngestCost += q * dynatracePrice(in.card, key)
		case unit == "GiB-days":
			row.RetainGiBDays += q
			row.RetainCost += q * dynatracePrice(in.card, key)
		}
	}

	// Log volume: the share of each bucket's records.
	bucketRecords := map[string]int64{}
	for _, v := range in.volumes {
		bucketRecords[v.Bucket] += v.Records
	}
	for _, v := range in.volumes {
		row := graph.LogVolume{Bucket: v.Bucket, Service: v.Service, Status: v.Status, Source: v.Source, Records: v.Records}
		if bucketRecords[v.Bucket] > 0 {
			row.Share = float64(v.Records) / float64(bucketRecords[v.Bucket])
		}
		if b := billedBy[v.Bucket]; b != nil && v.Bucket != "" {
			row.Cost = row.Share * b.IngestCost
		}
		u.LogVolume = append(u.LogVolume, row)
	}
	sort.SliceStable(u.LogVolume, func(i, j int) bool {
		a, b := u.LogVolume[i], u.LogVolume[j]
		if a.Bucket != b.Bucket {
			return a.Bucket < b.Bucket
		}
		return a.Records > b.Records
	})

	for _, d := range in.buckets {
		b := graph.StorageBucket{Name: d.Name, Table: d.Table, RetentionDays: d.RetentionDays, IncludedQueryDays: d.IncludedQueryDays,
			Records: d.Records, StoredBytes: d.StoredBytes}
		if x := billedBy[d.Name]; x != nil {
			b.IngestGiB, b.IngestCost, b.RetainGiBDays, b.RetainCost = x.IngestGiB, x.IngestCost, x.RetainGiBDays, x.RetainCost
		}
		if x := bucketQuery[d.Name]; x != nil {
			b.QueryGiB, b.QueryCost = x.QueryGiB, x.QueryCost
		}
		if b.Records == 0 && b.IngestGiB == 0 && b.RetainGiBDays == 0 && b.QueryGiB == 0 {
			u.EmptyBuckets++
			continue
		}
		r := reads[d.Table]
		b.Reads, b.LastRead = r.runs, r.last
		if x := bucketQuery[d.Name]; x != nil {
			b.Reads += x.Reads
		}
		bucketFinding(&b, in, u.LogVolume)
		u.Buckets = append(u.Buckets, b)
	}
	sort.SliceStable(u.Buckets, func(i, j int) bool {
		if ci, cj := u.Buckets[i].Cost(), u.Buckets[j].Cost(); ci != cj {
			return ci > cj
		}
		return u.Buckets[i].Name < u.Buckets[j].Name
	})

	spans := reads["spans"]
	for _, h := range in.hosts {
		row := graph.HostBilling{Host: h.Host, Mode: h.Mode(), FullStack: h.FullStack, Infrastructure: h.Infrastructure, Foundation: h.Foundation}
		if h.FullStack > 0 {
			seen := fmt.Sprintf("No logged query read spans in the last %d days", in.window)
			if spans.runs > 0 {
				seen = fmt.Sprintf("Spans were queried %d times in the last %d days, and the query log does not say for which host", spans.runs, in.window)
			}
			row.Question = seen + ". Does anyone use traces or code-level data for the services on this host? If not, Infrastructure mode ends its Full-Stack billing"
			row.Levers = []graph.Lever{{
				Name:    "Change the host from Full-Stack to Infrastructure monitoring",
				Where:   "the host's monitoring mode (" + schemaHostMode + ", scope: the host)",
				Reduces: "Full-Stack Monitoring memory GiB-hours for this host",
				Keeps:   "Infrastructure Monitoring host-hours are billed for it instead, and log and metric ingest from the host do not change. Traces, service metrics and code-level data from the host stop from the change on",
				Schema:  schemaHostMode, Snippet: `{"monitoringMode":"INFRA_ONLY"}`,
			}}
		}
		u.Hosts = append(u.Hosts, row)
	}

	u.Notes = []string{
		fmt.Sprintf("Log volume is per service and status, from Dynatrace's own count of log records over the last %d days. It names no log.source and no size, so a row's cost is its share of the bucket's records, not of its bytes. What one source inside a service costs needs a billed query over the logs, which only a deep scan sends (scan --deep with a budget).", u.VolumeDays),
		"The query log names the table a query read and masks the values it filtered on. A read of a table counts as a possible read of every bucket in it, so no bucket is called unread while its table is queried.",
		"Metric ingest is billed per data point and shown per metric key, not per bucket. Span volume per service needs a billed query over the spans, which only a deep scan sends (scan --deep with a budget).",
	}
	if len(in.hosts) == 0 {
		u.Notes = append(u.Notes, fmt.Sprintf("No host monitoring was billed in the last %d days.", u.VolumeDays))
	}
	return u
}

// spendSender says who ran a billed query.
func spendSender(s dynatrace.QuerySpend) string {
	switch {
	case s.Class == dynatrace.ClassOwn:
		return "tvt's own queries"
	case s.Digest == "" && s.Table == "":
		return "not in the query log: the billing events' query IDs matched no logged query"
	case s.Dashboard != "":
		return "dashboard " + s.Dashboard
	case s.Class == dynatrace.ClassApp:
		return "app " + s.App
	case s.Class == dynatrace.ClassSystem:
		return "Dynatrace itself: " + s.Source
	}
	return "sent with a token"
}

// questionable reports whether tvt may question a bucket of the table.
// It never does for the tenant's own bookkeeping, or for metrics, which
// are judged per key.
func questionable(table string) bool {
	return table != "metrics" && table != "dt.system.events"
}

// bucketFinding sets the bucket's finding and levers. A bucket is
// questioned only when nothing read its table in the whole window: then
// no read can have been of it.
func bucketFinding(b *graph.StorageBucket, in usageInputs, volumes []graph.LogVolume) {
	if !questionable(b.Table) || b.Records == 0 || b.Reads > 0 {
		return
	}
	minCoverage := in.minCoverage
	if minCoverage <= 0 {
		minCoverage = score.DefaultMinCoverage
	}
	if in.logCoverage < minCoverage {
		// A log that young cannot show anything unread: say so, ask nothing.
		b.Finding = fmt.Sprintf("Not judged: no logged query read the %s table, but the query log reaches back over %s of the last %d days only, less than min_coverage (%s). It cannot show this bucket unread.",
			b.Table, percent(in.logCoverage), in.window, percent(minCoverage))
		return
	}
	b.Question = true
	b.Finding = fmt.Sprintf("No logged query read the %s table in the last %d days. Does anyone still need what this bucket holds?", b.Table, in.window)
	if in.logCoverage < 1 {
		b.Finding += fmt.Sprintf(" The query log reaches back over %s of that window only, so a read before it is not seen.", percent(in.logCoverage))
	}
	b.Finding += " Ask before changing anything: audit, security and change records are kept whoever reads them, and tvt cannot see a record's content."
	if b.RetentionDays > in.window {
		b.Levers = append(b.Levers, graph.Lever{
			Name:         fmt.Sprintf("Shorten the bucket's retention from %d to %d days", b.RetentionDays, in.window),
			Where:        "the bucket's definition (retentionDays), in Storage Management",
			Reduces:      "Retain: fewer GiB-days are stored",
			Keeps:        "Ingest and Query cost do not change",
			Irreversible: fmt.Sprintf("records older than %d days are deleted and cannot be restored", in.window),
			Snippet:      fmt.Sprintf(`{"retentionDays":%d}`, in.window),
		})
	}
	if b.Table != "logs" {
		return
	}
	// The largest stream below WARN: warn and higher are never dropped.
	var top *graph.LogVolume
	for i := range volumes {
		v := &volumes[i]
		if v.Bucket != b.Name || v.Service == "" {
			continue
		}
		switch strings.ToUpper(v.Status) {
		case "WARN", "ERROR":
			continue
		}
		if top == nil || v.Records > top.Records {
			top = v
		}
	}
	if top == nil {
		return
	}
	matcher := fmt.Sprintf(`matchesValue(service.name, %q) and matchesValue(status, %q)`, top.Service, top.Status)
	proc, _ := json.Marshal(map[string]any{
		"id": "tvt-drop-unread", "type": "drop", "enabled": true, "matcher": matcher,
		"description": "Drop log records nobody queried. Proposed by tvt, review before use.",
	})
	b.Levers = append(b.Levers, graph.Lever{
		Name:         fmt.Sprintf("Drop the %s records of service %s in OpenPipeline", top.Status, top.Service),
		Where:        "OpenPipeline, logs: a processor in the processing stage of the pipeline these records pass (" + schemaLogPipelines + ")",
		Reduces:      "Retain and Query: the records are not stored",
		Keeps:        "Ingest & Process cost does not change: the records are still received and processed. WARN and ERROR records are left alone",
		Irreversible: "dropped records are not stored anywhere: Dynatrace has no archive path here",
		Schema:       schemaLogPipelines, Snippet: string(proc),
	})
	rule, _ := json.Marshal(map[string]any{
		"enabled": true, "config-item-title": "tvt: stop storing an unread log source", "send-to-storage": false,
		"matchers": []any{map[string]any{"attribute": "log.source", "operator": "MATCHES", "values": []any{"<the log.source to stop>"}}},
	})
	b.Levers = append(b.Levers, graph.Lever{
		Name:         "Stop ingesting an unread log source that OneAgent collects",
		Where:        "log ingest rules (" + schemaLogStorage + "). It applies to logs OneAgent collects. Logs sent through the API or OTLP are filtered at their sender",
		Reduces:      "Ingest & Process, Retain and Query",
		Keeps:        "nothing of the source is kept: a rule matches a log.source, which tvt cannot see, so name it yourself",
		Irreversible: "records the rule excludes are never received: there is no archive path",
		Schema:       schemaLogStorage, Snippet: string(rule),
	})
}

// checkLevers checks every lever's snippet against the schema the
// tenant serves, one read per schema. A snippet that does not pass, or
// whose schema could not be read, is withheld: the lever keeps its
// words, and says why it has no snippet.
func checkLevers(ctx context.Context, c *dynatrace.Client, u *graph.BackendUsage) {
	schemas := map[string]*dynatrace.Schema{}
	failed := map[string]string{}
	check := func(levers []graph.Lever) {
		for i := range levers {
			l := &levers[i]
			if l.Schema == "" {
				continue
			}
			if _, tried := failed[l.Schema]; !tried && schemas[l.Schema] == nil {
				s, err := c.SettingsSchema(httpx.Optional(ctx), l.Schema)
				if err != nil {
					failed[l.Schema] = "the schema could not be read"
				} else {
					schemas[l.Schema] = s
				}
			}
			why := failed[l.Schema]
			if s := schemas[l.Schema]; s != nil {
				var v any
				typeName := ""
				if l.Schema == schemaLogPipelines {
					typeName = "Processor"
				}
				if err := json.Unmarshal([]byte(l.Snippet), &v); err != nil {
					why = "it is not JSON"
				} else if err := s.Check(typeName, v); err != nil {
					why = "it did not pass the schema this tenant serves"
				}
			}
			if why == "" {
				l.Checked = true
				continue
			}
			l.Snippet = ""
			l.Where += ". No snippet is shown: " + why
		}
	}
	for i := range u.Buckets {
		check(u.Buckets[i].Levers)
	}
	for i := range u.Hosts {
		check(u.Hosts[i].Levers)
	}
}

// usageLine is the scan's one line on the backend usage.
func usageLine(u *graph.BackendUsage) string {
	var questions int
	for _, b := range u.Buckets {
		if b.Question {
			questions++
		}
	}
	for _, h := range u.Hosts {
		if h.Question != "" {
			questions++
		}
	}
	if len(u.Notes) > 0 && strings.HasPrefix(u.Notes[0], "Buckets are not shown") {
		return fmt.Sprintf("buckets skipped: the token may not read bucket definitions (scope storage:bucket-definitions:read); %s by service and status, %s billed, %s",
			plural(len(u.LogVolume), "log volume row", "log volume rows"), plural(len(u.Hosts), "host", "hosts"), plural(len(u.QuerySpend), "billed query text", "billed query texts"))
	}
	return fmt.Sprintf("%s with data or a bill (%d empty), %s by service and status, %s billed, %s; %s for an owner, no recommendation",
		plural(len(u.Buckets), "bucket", "buckets"), u.EmptyBuckets, plural(len(u.LogVolume), "log volume row", "log volume rows"),
		plural(len(u.Hosts), "host", "hosts"), plural(len(u.QuerySpend), "billed query text", "billed query texts"), plural(questions, "question", "questions"))
}

// dynatraceSpendRows is the query spend rows of another window, for the
// reconciliation: the same rows the report gets, over the days the bill
// is compared on.
func dynatraceSpendRows(in usageInputs) []graph.QuerySpend {
	in.buckets, in.volumes, in.hosts, in.tables = nil, nil, nil, nil
	return dynatraceBackendUsage(in).QuerySpend
}
