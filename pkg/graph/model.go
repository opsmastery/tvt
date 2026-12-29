// Package graph defines the usage graph: which telemetry signals exist, which
// consumers (alerts, recording rules, dashboards, queries) depend on them, and
// what each signal costs.
package graph

import (
	_ "embed"
	"time"
)

// Schema is the DDL for the usage graph store (pkg/store). It lives here so
// the model and its storage stay in step; this package does no I/O.
//
//go:embed schema.sql
var Schema string

// SignalKind is the type of telemetry a Signal represents.
type SignalKind string

const (
	KindMetric   SignalKind = "metric"         // a metric name
	KindLabel    SignalKind = "label"          // a label on one metric (Parent = metric name)
	KindStream   SignalKind = "stream"         // a log stream, identified by its label set
	KindSpanAttr SignalKind = "span_attribute" // a span attribute on one service (Phase 3)
)

// Signal is a unit of telemetry that can be kept, dropped, downsampled or rerouted.
type Signal struct {
	ID        string
	Kind      SignalKind
	Name      string // metric name, label name, or canonical stream selector
	Parent    string // for KindLabel: the metric the label belongs to
	Source    string // backend the signal was observed in, e.g. "prom", "loki"
	FirstSeen time.Time
	// Class is the scan's classification (score.Class: hard_keep,
	// keep_high, dormant or candidate); empty for rows from before schema
	// version 6. Dormant says why an unread signal looks incident-critical.
	Class   string
	Dormant string
	// Owner decides about the signal (tvt.yaml ownership), empty when
	// unknown; Tier is its service tier, nil when unknown.
	Owner string
	Tier  *int
	// OwnerSource says where Owner came from (S9 item 1): tvt.yaml,
	// codeowners, label, backstage, service_name or kubernetes.
	// OwnerInferred: from a fallback (service name or Kubernetes
	// metadata), which the recommendation marks as inferred.
	OwnerSource   string
	OwnerInferred bool
	// Record says why the signal is a record (S7 item 2, ADR 0011): never
	// dropped, sampled or collapsed, whatever its class. Empty: not one.
	Record string
}

// ConsumerKind is the type of thing that depends on a signal.
type ConsumerKind string

const (
	ConsumerAlertRule      ConsumerKind = "alert_rule"
	ConsumerRecordingRule  ConsumerKind = "recording_rule"
	ConsumerSLO            ConsumerKind = "slo"
	ConsumerDashboardPanel ConsumerKind = "dashboard_panel"
	// ConsumerDashboardVariable is a dashboard's query variable
	// (label_values() and friends). It weighs like its dashboard's panels:
	// a variable can be the only thing that reads a label.
	ConsumerDashboardVariable ConsumerKind = "dashboard_variable"
	// ConsumerDashboardAnnotation is a dashboard annotation query. Viewers
	// can toggle a disabled one on, so it counts whether enabled or not.
	ConsumerDashboardAnnotation ConsumerKind = "dashboard_annotation"
	ConsumerAdhocQuery          ConsumerKind = "adhoc_query"
	ConsumerAgentQuery          ConsumerKind = "agent_query"
	ConsumerExternal            ConsumerKind = "external" // declared by the user in tvt.yaml
	// ConsumerRunbook is an alert's runbook (or a Grafana link in its
	// annotations) whose steps run queries: the responder depends on them.
	ConsumerRunbook ConsumerKind = "runbook"
)

// HardKeep reports whether a dependency of this kind always protects a
// signal, regardless of cost. Recording rules are only hard keeps when they
// transitively feed an alert or SLO; that is resolved in the graph, not here.
func (k ConsumerKind) HardKeep() bool {
	switch k {
	case ConsumerAlertRule, ConsumerSLO, ConsumerExternal, ConsumerRunbook:
		return true
	}
	return false
}

// Evidence is the class of evidence a consumer's references carry. It
// decides how a reference weighs over time: declared and incident evidence
// never decays, observed evidence does (Sprint 3's scoring).
func (k ConsumerKind) Evidence() EvidenceClass {
	switch k {
	case ConsumerAlertRule, ConsumerRecordingRule, ConsumerSLO, ConsumerExternal, ConsumerRunbook:
		return EvidenceDeclared
	}
	return EvidenceObserved
}

// EvidenceClass is how a reference was established.
type EvidenceClass string

const (
	// EvidenceDeclared: something evaluates the signal by definition (an
	// alert, a recording rule, an SLO, a runbook step, a declared external
	// consumer).
	EvidenceDeclared EvidenceClass = "declared"
	// EvidenceIncident: the signal was read during an incident (reserved
	// for Phase 2's incident timelines).
	EvidenceIncident EvidenceClass = "incident"
	// EvidenceObserved: someone was seen using it (dashboard views, query
	// logs). The only class that decays.
	EvidenceObserved EvidenceClass = "observed"
)

// Valid reports whether e is one of the three classes.
func (e EvidenceClass) Valid() bool {
	return e == EvidenceDeclared || e == EvidenceIncident || e == EvidenceObserved
}

// Decays reports whether evidence of this class loses weight with age.
func (e EvidenceClass) Decays() bool { return e == EvidenceObserved }

// LabelUse is how a query uses a label.
type LabelUse string

const (
	LabelMatch   LabelUse = "match"   // in a selector's matchers
	LabelGroup   LabelUse = "group"   // by(...), on(...), group_left/right, or read by a variable
	LabelWithout LabelUse = "without" // without(...) or ignoring(...): dropping it changes the result silently
	LabelCreated LabelUse = "created" // written by label_replace, label_join or count_values
	// LogQL only: LabelFilter is read by the pipeline and can only be a
	// stream label; LabelExtracted is read by the pipeline and may come
	// from a parser stage (a stream label only if the stream has it).
	LabelFilter    LabelUse = "filter"
	LabelExtracted LabelUse = "extracted"
	// LabelLegend is shown by a panel's legend ({{label}}): dropping it
	// leaves the query working but changes what the viewer sees.
	LabelLegend LabelUse = "legend"
	// LabelCoarse is a regex matcher (or its negation) that only tells
	// value classes apart, as in status_code=~"5.." (parse.Coarse): a
	// match, but one that bucketing the values (500 to 5xx) keeps
	// working (S10 item 1, ADR 0010).
	LabelCoarse LabelUse = "coarse"
)

// LabelRef is one label a reference reads, and how.
type LabelRef struct {
	Name string
	Use  LabelUse
}

// Consumer is something that reads telemetry.
type Consumer struct {
	ID         string
	Kind       ConsumerKind
	Name       string    // rule name, "dashboard / panel", query source
	Expr       string    // the query or rule expression, shown as evidence
	Team       string    // owning team, when known
	LastViewed time.Time // dashboards only; zero if unknown
	// Rules only: EvaluatedBy is "grafana" when Grafana evaluates the rule
	// (and sends its query to the datasource every Interval), empty when
	// the datasource's ruler does. Interval is zero when unknown.
	// Datasources are the UIDs a Grafana-managed rule queries, sorted.
	EvaluatedBy string
	Interval    time.Duration
	Datasources []string
	// Alerts only (schema version 25, S8 item 5): For is the pending
	// period, Severity the severity label ("" when it has none).
	For      time.Duration
	Severity string
	// Unparsed says why tvt couldn't read the consumer's query (a panel
	// on a datasource type it doesn't parse, such as Pyroscope); empty
	// when it could. Its references are assumed, and a consumer with
	// Unparsed set reads unknown signals: it never makes its dashboard
	// look unused.
	Unparsed string
	// Client is who sent a query-log consumer's query: dashboard, rule,
	// explore, agent or api (scan.Client*). Empty for collected consumers.
	Client string
}

// Reference links a signal to a consumer that depends on it.
type Reference struct {
	SignalID   string
	ConsumerID string
	LastSeen   time.Time
	// FirstSeen is when tvt first saw the reference: the start of the
	// first scan that stored it. Set by the store when reading; ignored
	// when writing.
	FirstSeen time.Time
	Actor     string // user or agent that issued the query, when known
	Via       string // recording rule ID when the dependency is transitive
	// Evidence is the class of the consumer's evidence (see
	// ConsumerKind.Evidence). Required.
	Evidence EvidenceClass
	// Labels are the labels the consumer reads on the signal, sorted by
	// name and use. For a reference through a recording rule (Via) they
	// include the labels the rule reads and those its reader reads on the
	// rule's output, since those can come from the input.
	Labels []LabelRef
	// AllLabels: the consumer may depend on every label of the signal, so
	// dropping any label can change its result (a vector match without
	// on(...), a label name from a variable, a query that didn't parse).
	AllLabels bool
	// ResultLabels: the signal's labels survive into the consumer's result
	// (no aggregation or join removes them), so the panel, alert or caller
	// receives every one, as in up{job="shop"}. It is not a read: the
	// labels aren't added to Labels. Classification protects every label
	// of the metric when an alert (any hard-keep consumer) or a dashboard
	// viewed in the window keeps them in its result, since removing one
	// merges series and changes what fires or shows (scan.classify).
	// False when any label is only summed away, as in sum by (job) (up).
	ResultLabels bool
	// Assumed means the reference is a guess rather than read exactly from
	// the query: a variable, a pattern that couldn't be resolved, a query
	// that didn't parse. Reasons says why. Unknown means used, so an
	// assumed reference still protects the signal.
	Assumed bool
	Reasons []string
	// Sweep: the consumer read the signal only as part of a query over
	// every metric name or most of the series ({__name__=~".+"}, an
	// agent's "what's here"). Weak evidence: it never keeps a signal on
	// its own. The same consumer naming the signal makes it a read.
	Sweep bool
}

// Cost is the observed volume of a signal and what it costs per month.
type Cost struct {
	SignalID     string
	ScanID       int64 // the scan that observed it; set by the store
	ActiveSeries int64 // metrics and labels
	// DistinctValues is a label's number of distinct values: what dropping
	// it collapses. Zero for other kinds.
	DistinctValues int64
	// Classes is how many distinct values a label keeps once bucketed to
	// their class (S10 item 1); 0 when unknown.
	Classes     int64
	BytesPerDay int64   // log streams
	SpansPerDay int64   // span attributes
	MonthlyCost float64 // in the price card's currency
	ObservedAt  time.Time
	// Interval is the scrape (or rule evaluation) interval a metric's
	// samples are counted at; IntervalAssumed says why when no API gave it.
	Interval        time.Duration
	IntervalAssumed string
	// Buckets is a histogram _bucket metric's bucket count (its le values);
	// Exemplars is true when exemplar storage is on for it.
	Buckets   int64
	Exemplars bool
	// DiskBytes is what a metric (or a label's share) holds on disk over
	// retention, replicas included; set only by a self_hosted price card.
	DiskBytes int64
	// Labels (S6 item 7): Merges is how many of the metric's series collide
	// when the label is dropped, known only when MergesKnown (a series
	// read; a counts-only source can't tell). Summable: the metric is a
	// counter or histogram, so merged series can be summed (aggregation)
	// rather than collide.
	Merges      int64
	MergesKnown bool
	Summable    bool
}

// Score is a candidate signal's rank in a scan (score.Score): its monthly
// cost divided by one plus its usage weight, times the confidence that the
// evidence would have shown every reader.
type Score struct {
	SignalID    string
	MonthlyCost float64
	UsageWeight float64
	// Strongest names the evidence the weight came from (score.Usage's
	// String: none, sweep, adhoc_query…).
	Strongest  string
	Confidence float64
	Priority   float64
	// Held says why Confidence is 0, when it is: "window" (the scan's
	// window is shorter than window_days), "coverage" (no usage log could
	// have shown the signal read) or "new" (it first appeared in this scan).
	Held string
}

// StreamVolume is one Loki stream's ingest in a scan: its full label set as
// a canonical selector, and its bytes per day.
type StreamVolume struct {
	Selector    string
	BytesPerDay int64
	// Levels are bytes per day per line level (Loki's detected_level, lower
	// case; "unknown" for lines it gave none), for a stream whose level
	// isn't a label and that the scan measured (S10 item 3, schema 27).
	// They are line bytes scaled to BytesPerDay's total, so they sum to
	// it. nil when not measured.
	Levels map[string]int64
}

// Line finding kinds (S5 items 3-4). tvt reports both with an estimated
// saving and never proposes a line-level change itself (ADR 0006).
const (
	// LineRepeated: one identical line (no variable fields) is a large
	// share of a stream's bytes.
	LineRepeated = "repeated_line"
	// LineHandoff: the dominant unread pattern of a kept stream, handed to
	// zeroreads for the proven line-level cut.
	LineHandoff = "line_handoff"
)

// LineFinding is a line pattern inside one stream that is worth cutting:
// its stream's full label set, the pattern (Loki's, <_> for each variable
// field), how many lines matched it over Window, its estimated share of the
// stream's bytes, and those bytes per day and their monthly cost.
type LineFinding struct {
	Stream      string
	Pattern     string
	Kind        string
	Lines       int64
	Window      time.Duration
	Share       float64
	BytesPerDay int64
	MonthlyCost float64
}

// StreamAttr is one key's size in a stream's sampled lines (S10 item 7),
// from a tagged sample of its recent lines: names and sizes only.
type StreamAttr struct {
	Stream string // the stream's canonical selector
	Key    string
	// SampledLines is how many of the stream's lines were sampled; Lines
	// how many carried the key.
	SampledLines int
	Lines        int
	// ValueBytes and OverCap are the key's value bytes, and the bytes past
	// the 512-byte cap, over the sample; MaxBytes the largest value.
	ValueBytes int64
	OverCap    int64
	MaxBytes   int
	Distinct   int
	// BytesPerDay and CapBytesPerDay scale ValueBytes and OverCap to the
	// stream's daily volume; CapMonthly prices CapBytesPerDay.
	BytesPerDay    int64
	CapBytesPerDay int64
	CapMonthly     float64
	// Read is how the key is read: AttrReadLines (a reader returns the
	// stream's lines, so sees every key), AttrReadNamed (a reader names
	// it), or empty (no reader uses it). Reader is one reader that does.
	Read   string
	Reader string
}

// How a stream attribute is read.
const (
	AttrReadLines = "lines"
	AttrReadNamed = "named"
)

// PerSecond is the pattern's average line rate over its window.
func (f LineFinding) PerSecond() float64 {
	if f.Window <= 0 {
		return 0
	}
	return float64(f.Lines) / f.Window.Seconds()
}

// RuleCost is what one rule's evaluations cost (S6 item 1): evaluations
// per day from its interval, and the samples (PromQL) or bytes (LogQL)
// each evaluation read, measured from the query logs. EvalsPerDay is 0
// when the interval is unknown; the per-evaluation figures are 0 when no
// evaluation was logged. Unknown says why the daily cost is unknown, never
// zero.
type RuleCost struct {
	ConsumerID     string
	EvalsPerDay    float64
	SamplesPerEval float64
	BytesPerEval   float64
	// Evaluations is how many logged evaluations the means come from.
	Evaluations int64
	Unknown     string
}

// SamplesPerDay and BytesPerDay are the daily cost; 0 when unknown.
func (c RuleCost) SamplesPerDay() float64 { return c.EvalsPerDay * c.SamplesPerEval }
func (c RuleCost) BytesPerDay() float64   { return c.EvalsPerDay * c.BytesPerEval }

// QueryCost is the measured cost of one query-log consumer's queries over
// a scan's window (S6 item 2): how many were logged, and the samples
// (PromQL) and bytes (LogQL) they read, as the backends report them. A
// query matching several collected panels or rules is split evenly among
// them, so costs add up to the log's total.
type QueryCost struct {
	ConsumerID string
	Queries    float64
	Samples    float64
	Bytes      float64
}

// Rule finding kinds (S6 item 1). Report only: tvt never edits rules.
const (
	RuleGrafanaManaged     = "grafana_managed_alert"        // Grafana evaluates an alert on Loki or Prometheus
	RuleParsesRawLogs      = "logql_parses_raw_logs"        // a LogQL alert parses raw lines every interval
	RuleNoLineFilter       = "no_line_filter_before_parser" // a parser runs on every line of the stream
	RuleLongRange          = "long_range_window"            // a range far longer than the interval
	RuleIntervalBelowScrap = "interval_below_scrape"        // evaluated more often than its metrics are scraped
	RuleDuplicate          = "duplicate_rule"               // same expression as another rule of the ruler
	RuleUnreadRecording    = "unread_recording_rule"        // a recording rule nothing reads
	RuleNoSeries           = "no_series"                    // reads only metrics with no series: broken, not unused
	RuleGroupSlow          = "group_slower_than_interval"   // its group takes longer than its interval
)

// RuleFinding is one inefficiency or fault of a rule, with its fix.
type RuleFinding struct {
	ConsumerID string
	Kind       string
	Detail     string
	Fix        string
}

// PipelineTarget is the pipeline a signal (or a stream the volume API
// listed, Subject "stream:<labels>") maps to (S6 item 4, ADR 0007).
// Pipeline is empty when unmapped, and Note says why: no pipeline's handles
// match, several do, a label wasn't read, or it's a recording rule's output
// (changed in the rule, never unmapped).
type PipelineTarget struct {
	Subject  string
	Pipeline string
	Note     string
	// Jobs are the job label values the metric carries (S7 item 3): the
	// scrape configs a drop goes into. Empty for streams, and when the job
	// label wasn't read.
	Jobs []string
}

// OverflowFinding is one metric with OpenTelemetry overflow series (S6
// item 5): real cardinality is higher than the backend shows, its cost is
// a floor, and readers that filter or group on a capped label miss the
// points that overflowed. Readers are consumer IDs, each with the capped
// labels it uses ("<consumer>\t<label>,<label>").
type OverflowFinding struct {
	Signal  string
	Series  int
	Capped  []string
	Readers []string
}

// SLO coverage finding kinds (S6 item 3).
const (
	SLOServiceWithout    = "service_without_slo"
	SLOPagingNotBurnRate = "paging_not_burn_rate"
	SLOWithoutAlert      = "slo_without_alert"
)

// SLOFinding is one SLO coverage finding (S6 item 3). Subject is the
// alert's or SLO's consumer ID, or "service:<owner>" for a service.
type SLOFinding struct {
	Kind    string
	Subject string
	Name    string
	Detail  string
	Fix     string
}

// DashboardLoad aggregates loads of one dashboard by one login in a scan's
// window. Browser loads (from the dashboard page) are views; API loads by
// anyone but tvt are recorded as evidence of use but not counted as views.
type DashboardLoad struct {
	OrgID        int64
	DashboardUID string
	Login        string
	Browser      bool
	Loads        int64
	LastAt       time.Time
}

// SourceCoverage is how complete one usage-evidence source was for a scan's
// window. A source that wasn't configured has Configured false and
// Coverage 0, so a missing log shows up in the report rather than hiding in
// an average.
type SourceCoverage struct {
	Source      string // e.g. "prometheus query log", "grafana router log"
	Configured  bool
	Coverage    float64 // 0..1
	WindowStart time.Time
	// Gap says why the source can't be trusted for the window, when it
	// can't: a query log whose probe marker never appeared (Coverage is
	// then 0). Empty when there is no gap or the source isn't configured.
	Gap string
}

// Merge is one recommendation of a tvt PR that merged (S11 item 1): the
// pipeline repo's checkout holds the PR's .tvt/proposal.json, committed
// at MergedAt. FirstScan is the scan that first saw it; ProposalScan the
// scan the proposal came from. Expected is the monthly saving it claimed.
type Merge struct {
	Repo           string
	ProposalScan   int64
	Recommendation string
	SignalID       string
	MergedAt       time.Time
	FirstScan      int64
	Expected       float64
}

// BilledUsage is what a vendor's own billing records add up to for one
// capability in the scan's window (S22 item 4): Dynatrace's billing usage
// events, summed per capability, bucket, metric source and host. It is
// the vendor's estimate of the bill, not the invoice.
type BilledUsage struct {
	// Capability is the capability's name on the bill, and Key its rate
	// card key (METRICS_INGEST), empty for a capability tvt does not price.
	Capability, Key string
	// Bucket, MetricSource and Host narrow the usage. Each is empty when
	// the billing record names none.
	Bucket, MetricSource, Host string
	// Events is how many billing records were summed.
	Events int64
	// Quantity is the usage in Unit, the unit the rate card prices: data
	// points, GiB, GiB-days, GiB scanned. Both are zero for a capability
	// tvt does not price.
	Quantity float64
	Unit     string
	// First and Last are the first and last billing record's time.
	First, Last time.Time
	// Cost is Quantity at the scan's price card, for the window, not a
	// month. Zero when unpriced.
	Cost float64
	// Method says where the figure comes from and why it is or is not
	// priced.
	Method string
}

// Reconciliation compares what tvt attributed to signals in one
// capability with what the vendor billed for it over the same days (S22
// item 5).
type Reconciliation struct {
	// Capability is the capability's name on the bill, Key its rate card
	// key and Unit the unit both quantities are in.
	Capability, Key, Unit string
	// Days is how many days back both quantities were counted.
	Days int
	// Billed is the vendor's own total, and Attributed what tvt's signals
	// add up to.
	Billed, Attributed float64
	// Unattributed is Billed less Attributed: positive when the bill
	// holds usage tvt gave to no signal, negative when tvt's signals add
	// up to more than was billed.
	Unattributed float64
	// Tolerance is the share of Billed the two may differ by, and Within
	// whether they do.
	Tolerance float64
	Within    bool
	// UnattributedCost is Unattributed at the scan's price card, for the
	// days counted. Zero without a price.
	UnattributedCost float64
	// Note says what was compared and what the outcome changed.
	Note string
}

// Footprint is what a scan cost the backend it read, per API (S23 item
// 1): what tvt sent, so the user can check it against their own audit log.
type Footprint struct {
	// API names the API. Requests is how many requests tvt sent it (a
	// retried one counts once), and Writes how many of them could change
	// anything: counted, and 0 for a read-only scan.
	API              string
	Requests, Writes int64
	// ScannedBytes is what the backend said tvt's queries scanned, and
	// LimitBytes the cap each query carried. Both are 0 for an API that
	// runs no query.
	ScannedBytes, LimitBytes int64
	// Cost is ScannedBytes at the scan's price card's query price: the
	// most the scan's queries can have cost. Zero without a price.
	Cost float64
	// Skipped says why the scan went on without this API's answer, empty
	// when it was read.
	Skipped string
}

// BackendUsage is what a backend's own storage, hosts and queries hold
// and were billed, beside its metric signals (S24): a Dynatrace scan's
// buckets, log volume, host monitoring and query spend. Report only: no
// row is a signal, a recommendation or part of a total. Stored whole, as
// one JSON document per scan.
type BackendUsage struct {
	// Days is the window the billed figures cover, and VolumeDays the
	// shorter one the log volume and host figures cover (a backend that
	// answers metric queries for fewer days).
	Days       int `json:"days"`
	VolumeDays int `json:"volume_days"`
	// Buckets holds every bucket with a record or a billed figure, the
	// dearest first. EmptyBuckets counts the rest.
	Buckets      []StorageBucket `json:"buckets"`
	EmptyBuckets int             `json:"empty_buckets"`
	LogVolume    []LogVolume     `json:"log_volume"`
	Hosts        []HostBilling   `json:"hosts"`
	QuerySpend   []QuerySpend    `json:"query_spend"`
	// Notes say what these figures do not show, one sentence each.
	Notes []string `json:"notes"`
	// Deep is what a deep scan measured with billed queries, absent when
	// the scan was not one (scan --deep).
	Deep *DeepScan `json:"deep_scan,omitempty"`
}

// DeepScan is the billed part of a scan: the queries over the logs and
// the spans that the user opted in to, under one budget of scanned
// bytes. A bucket the budget did not reach is a gap, never an empty
// answer.
type DeepScan struct {
	// Days is the window the queries read.
	Days int `json:"days"`
	// BudgetBytes is the most the user let the scan's billed queries
	// scan, ScannedBytes what the backend said they did scan (a query
	// that failed at its scan limit included), and Queries how many
	// were sent, over logs and spans together. Cost is the scanned bytes
	// at the price card's query prices: the log query price for the
	// bytes scanned over logs, the trace query price for those scanned
	// over spans.
	BudgetBytes int64 `json:"budget_bytes"`
	// QueryLimitBytes is the largest scan limit one of the queries
	// carried: never more than what was left of the budget.
	QueryLimitBytes int64   `json:"query_limit_bytes"`
	ScannedBytes    int64   `json:"scanned_bytes"`
	Queries         int     `json:"queries"`
	Cost            float64 `json:"cost"`
	// LogSources are the log sources of each bucket that was read, by
	// bucket, the largest first.
	LogSources []LogSourceVolume `json:"log_sources"`
	// Gaps name each bucket that was not read, and why.
	Gaps []string `json:"gaps"`
	// SpanQueries is how many of Queries read spans, and
	// SpanScannedBytes how many of ScannedBytes they scanned. Both are
	// absent when no query over spans was sent.
	SpanQueries      int   `json:"span_queries,omitempty"`
	SpanScannedBytes int64 `json:"span_scanned_bytes,omitempty"`
	// SpanServices are the services of each spans bucket that was read,
	// by bucket, the largest first. Absent when none came back.
	SpanServices []SpanServiceVolume `json:"span_services,omitempty"`
}

// SpanServiceVolume is what one service wrote into one spans bucket.
// With a sampling ratio above 1 the spans and bytes are estimates: the
// sample's counts times the ratio, and a service with few spans can be
// missing from the sample.
type SpanServiceVolume struct {
	Bucket string `json:"bucket"`
	// Service is the service's name and ServiceID its entity ID. Both
	// are empty for spans that name no service.
	Service   string `json:"service"`
	ServiceID string `json:"service_id"`
	Spans     int64  `json:"spans"`
	// IngestBytes is the sum of the spans' ingest sizes as the backend
	// counts them. Zero when the spans carry none.
	IngestBytes   int64 `json:"ingest_bytes"`
	SamplingRatio int   `json:"sampling_ratio"`
	// Share is the service's share of the ingest bytes read in its
	// bucket, or of the spans when not every span carried a size.
	// BilledGiB and Cost are that share of the bucket's billed trace
	// ingest: both are zero when the backend's billing records bill no
	// trace ingest for the bucket, or the price card has no price for it.
	Share     float64 `json:"share"`
	BilledGiB float64 `json:"billed_gib"`
	Cost      float64 `json:"cost"`
}

// LogSourceVolume is what one log.source wrote into one bucket. With a
// sampling ratio above 1 the records and bytes are estimates: the
// sample's counts times the ratio, and a source with few records can be
// missing from the sample.
type LogSourceVolume struct {
	Bucket string `json:"bucket"`
	// Source is empty for records that name no log.source.
	Source        string `json:"source"`
	Records       int64  `json:"records"`
	ContentBytes  int64  `json:"content_bytes"`
	SamplingRatio int    `json:"sampling_ratio"`
	// Share is the source's share of the content bytes read in its
	// bucket (of the records when no content was counted). IngestGiB
	// and Cost are that share of the bucket's billed ingest.
	Share     float64 `json:"share"`
	IngestGiB float64 `json:"ingest_gib"`
	Cost      float64 `json:"cost"`
}

// StorageBucket is one storage bucket: what it holds, what it was billed
// in the window, and whether anything read its table.
type StorageBucket struct {
	Name          string `json:"name"`
	Table         string `json:"table"`
	RetentionDays int    `json:"retention_days"`
	// IncludedQueryDays is how many days can be queried with no query
	// charge. Zero when every query is billed by what it scans.
	IncludedQueryDays int   `json:"included_query_days"`
	Records           int64 `json:"records"`
	StoredBytes       int64 `json:"stored_bytes"`
	// IngestGiB, RetainGiBDays and QueryGiB are the billed usage of the
	// window, with their cost at the scan's price card (0 unpriced).
	IngestGiB     float64 `json:"ingest_gib"`
	RetainGiBDays float64 `json:"retain_gib_days"`
	QueryGiB      float64 `json:"query_gib"`
	IngestCost    float64 `json:"ingest_cost"`
	RetainCost    float64 `json:"retain_cost"`
	QueryCost     float64 `json:"query_cost"`
	// Reads is how many logged runs read the bucket's table, tvt's own
	// left out, and LastRead the newest. The query log names the table
	// and masks the values a query filtered on, so a read of the table
	// is taken as a possible read of every bucket in it.
	Reads    int64     `json:"reads"`
	LastRead time.Time `json:"last_read"`
	// Finding is what tvt concludes, empty when nothing. Question is
	// true when it is one for the owner and not a recommendation.
	Finding  string `json:"finding,omitempty"`
	Question bool   `json:"question,omitempty"`
	// Levers are the changes that would lower the bucket's cost, least
	// lossy first.
	Levers []Lever `json:"levers,omitempty"`
}

// Cost is the bucket's billed cost in the window.
func (b StorageBucket) Cost() float64 { return b.IngestCost + b.RetainCost + b.QueryCost }

// Lever is one change a user could make in config they already run.
// tvt never applies it.
type Lever struct {
	// Name says what the change is, Where where it lives.
	Name  string `json:"name"`
	Where string `json:"where"`
	// Reduces and Keeps say which billed capability the change lowers
	// and which it leaves as it is.
	Reduces string `json:"reduces"`
	Keeps   string `json:"keeps"`
	// Irreversible says what the change destroys, empty when nothing.
	Irreversible string `json:"irreversible,omitempty"`
	// Schema is the settings schema the snippet is an object of, and
	// Snippet the object's value as JSON. Checked says the snippet was
	// checked against the schema the backend serves.
	Schema  string `json:"schema,omitempty"`
	Snippet string `json:"snippet,omitempty"`
	Checked bool   `json:"checked,omitempty"`
}

// LogVolume is the log records one service wrote into one bucket with
// one status, and its share of the bucket's records. Cost is that share
// of the bucket's billed ingest: an estimate by record count, since the
// backend's free view gives no bytes.
type LogVolume struct {
	Bucket  string  `json:"bucket"`
	Service string  `json:"service"`
	Status  string  `json:"status"`
	Source  string  `json:"source"`
	Records int64   `json:"records"`
	Share   float64 `json:"share"`
	Cost    float64 `json:"cost"`
}

// HostBilling is what one host's monitoring was billed. Each figure is
// in the unit its mode is billed in.
type HostBilling struct {
	Host           string  `json:"host"`
	Mode           string  `json:"mode"`
	FullStack      float64 `json:"full_stack_gib_hours"`
	Infrastructure float64 `json:"infrastructure_host_hours"`
	Foundation     float64 `json:"foundation_host_hours"`
	// Question is the owner question, empty when there is none.
	Question string  `json:"question,omitempty"`
	Levers   []Lever `json:"levers,omitempty"`
}

// QuerySpend is the billed queries of one text from one sender.
type QuerySpend struct {
	Capability string `json:"capability"`
	Key        string `json:"key,omitempty"`
	// Digest stands for the query text, which is never stored.
	Digest string `json:"digest,omitempty"`
	Table  string `json:"table,omitempty"`
	Bucket string `json:"bucket,omitempty"`
	// Sender says who ran it, in words.
	Sender  string  `json:"sender"`
	Own     bool    `json:"own,omitempty"`
	Queries int64   `json:"queries"`
	GiB     float64 `json:"gib"`
	Cost    float64 `json:"cost"`
	// Share is its part of the capability's billed bytes.
	Share float64 `json:"share"`
}

// CollectorSent is what one exporter of an OTel Collector pipeline had sent
// by a scan (S11 item 4): its otelcol_exporter_sent_* counter for one
// signal (logs, traces or metrics), from the Collector's own metrics.
type CollectorSent struct {
	Pipeline string
	Exporter string
	Signal   string
	Sent     float64
}
