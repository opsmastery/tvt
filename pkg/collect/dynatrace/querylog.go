package dynatrace

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/opsmastery/tvt/pkg/parse/dql"
)

// Who sent a logged query (ADR 0015, decisions 5 and 6).
const (
	// ClassOwn is tvt itself, found by its client context. Never use.
	ClassOwn = "own"
	// ClassSystem is Dynatrace running a stored query: an anomaly
	// detector's evaluation, usage tracking. The event carries a
	// client.source and no application context. It is not a person's
	// read: the stored reader, when there is one, is what keeps the
	// telemetry.
	ClassSystem = "system"
	// ClassApp is a query sent from a Dynatrace app (Dashboards,
	// Notebooks, Problems): the event carries a
	// client.application_context. The Dashboards app also sets
	// client.source, to the URL of the dashboard that ran the query, so
	// the application context is checked first.
	ClassApp = "app"
	// ClassAPI is a query sent with a token and neither marker.
	ClassAPI = "api"
)

// captureContext is the client context of scripts/capture-dynatrace-
// fixtures.sh. Its queries are tvt's too.
const captureContext = "tvt-capture"

// QueryLogLimits bound the query log read. It reads dt.system.events,
// which scanned no bytes on the tenant ADR 0015 was written from.
var QueryLogLimits = Limits{ScanGiB: 1, Records: 100000}

// LoggedQuery is one distinct query text from one kind of sender, with
// how often it ran in the window. Dynatrace masks string literals in the
// text ("*"), so it shows which metrics, tables and fields a query read
// and never which values it filtered on.
type LoggedQuery struct {
	// Query is the text as logged. Empty when Dynatrace recorded none,
	// as for a query that failed to parse.
	Query string
	// Table is the Grail table the event names. It can be empty for a
	// query that did read one.
	Table string
	// Source and App are the event's client.source and
	// client.application_context.
	Source, App string
	Class       string
	// Dashboard is the document ID of the dashboard that ran the query,
	// when the Dashboards app sent it. Empty otherwise.
	Dashboard string
	// Runs is how many times it ran, Failed how many of those did not
	// succeed, Users how many distinct users sent it. No user is named:
	// the read asks Grail for the count only.
	Runs, Failed, Users int64
	First, Last         time.Time
	ScannedBytes        int64
}

// QueryLog reads the last days days of query execution events, grouped
// by query text and sender, sorted by text. tvt's own queries are
// included, classed ClassOwn, so the caller can show they were dropped.
func (c *Client) QueryLog(ctx context.Context, days int) ([]LoggedQuery, int64, error) {
	if days <= 0 {
		return nil, 0, fmt.Errorf("dynatrace: query log window must be at least a day, got %d", days)
	}
	q := fmt.Sprintf(`fetch dt.system.events, from: now()-%dd, scanLimitGBytes: %d`+
		` | filter event.kind == "QUERY_EXECUTION_EVENT"`+
		` | fieldsAdd tvt_context = if(client.client_context == %q or client.client_context == %q, client.client_context)`+
		` | summarize {runs = count(), first = min(timestamp), last = max(timestamp), users = countDistinct(user),`+
		` failed = countIf(status != "SUCCEEDED"), scanned_bytes = sum(scanned_bytes)},`+
		` by: {query_string, table, client.source, client.application_context, tvt_context}`+
		` | sort runs desc | limit %d`,
		days, QueryLogLimits.ScanGiB, ClientContext, captureContext, QueryLogLimits.Records)
	res, err := c.Query(ctx, q, QueryLogLimits)
	if err != nil {
		return nil, 0, fmt.Errorf("query log: %w", err)
	}
	out := make([]LoggedQuery, 0, len(res.Records))
	for i, r := range res.Records {
		l := LoggedQuery{Query: str(r["query_string"]), Table: str(r["table"]),
			Source: str(r["client.source"]), App: str(r["client.application_context"])}
		switch {
		case str(r["tvt_context"]) != "":
			l.Class = ClassOwn
		case l.App != "":
			l.Class = ClassApp
			l.Dashboard = dashboardID(l.App, l.Source)
		case l.Source != "":
			l.Class = ClassSystem
		default:
			l.Class = ClassAPI
		}
		for _, f := range []struct {
			name string
			dst  *int64
		}{{"runs", &l.Runs}, {"failed", &l.Failed}, {"users", &l.Users}, {"scanned_bytes", &l.ScannedBytes}} {
			n, err := asInt(r[f.name])
			if err != nil {
				return nil, 0, fmt.Errorf("dynatrace: query log: record %d: %s: %w", i, f.name, err)
			}
			*f.dst = n
		}
		for _, f := range []struct {
			name string
			dst  *time.Time
		}{{"first", &l.First}, {"last", &l.Last}} {
			t, err := time.Parse(time.RFC3339Nano, str(r[f.name]))
			if err != nil {
				return nil, 0, fmt.Errorf("dynatrace: query log: record %d: %s: %w", i, f.name, err)
			}
			*f.dst = t.UTC()
		}
		out = append(out, l)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Query != b.Query {
			return a.Query < b.Query
		}
		if a.Class != b.Class {
			return a.Class < b.Class
		}
		if a.Source != b.Source {
			return a.Source < b.Source
		}
		if a.App != b.App {
			return a.App < b.App
		}
		return a.Table < b.Table
	})
	return out, res.ScannedBytes, nil
}

// dashboardsApp is the application context of the Dashboards app, and
// dashboardPath the path its client.source URL ends in, before the
// document ID (seen on the tenant ADR 0015 was written from).
const (
	dashboardsApp = "dynatrace.dashboards"
	dashboardPath = "/ui/dashboard/"
)

// dashboardID is the document ID in a Dashboards app query's source URL,
// or "" when the query is not from that app or the URL has another shape.
func dashboardID(app, source string) string {
	if app != dashboardsApp {
		return ""
	}
	i := strings.LastIndex(source, dashboardPath)
	if i < 0 {
		return ""
	}
	id := source[i+len(dashboardPath):]
	if id == "" || strings.ContainsAny(id, "/?#") {
		return ""
	}
	return id
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

// ObservedRead is one metric as the query log saw it read by one class
// of sender.
type ObservedRead struct {
	Metric string
	// Class is ClassSystem, ClassApp or ClassAPI. Never ClassOwn.
	Class string
	// Runs counts successful and failed runs alike: a failed query still
	// shows someone wanted the metric.
	Runs        int64
	First, Last time.Time
	// By and Filtered are the dimensions read across the queries.
	// AllDims means at least one query read every dimension.
	By, Filtered []string
	AllDims      bool
	// Assumed means at least one query was not fully understood.
	Assumed bool
}

// TableRead is a Grail table other than metrics read by one class of
// sender. Because literals are masked, a read of a table is taken as a
// possible read of everything in it.
type TableRead struct {
	Table, Class string
	Runs         int64
	First, Last  time.Time
}

// DashboardView is a dashboard the query log shows opened: the
// Dashboards app ran its tiles' queries.
type DashboardView struct {
	// ID is the dashboard's document ID.
	ID string
	// Runs is how many tile queries ran, across every opening.
	Runs        int64
	First, Last time.Time
}

// Observed is what the query log proves was read.
type Observed struct {
	// Views are the dashboards opened in the window, sorted by ID.
	Views []DashboardView
	// Metrics is sorted by metric then class, Tables by table then
	// class.
	Metrics []ObservedRead
	Tables  []TableRead
	// OwnRuns is how many runs were tvt's own and dropped.
	OwnRuns int64
	// Gaps are queries that could not be turned into reads: no text was
	// logged, or the text could not be read. Each may have read anything.
	Gaps []Gap
}

// ObservedReads turns logged queries into reads. tvt's own queries are
// dropped. A system-run query is kept under ClassSystem so the caller
// can attribute it to a stored reader and not count it as a person's
// use.
func ObservedReads(logged []LoggedQuery) Observed {
	type mkey struct{ metric, class string }
	type tkey struct{ table, class string }
	metrics := map[mkey]*ObservedRead{}
	tables := map[tkey]*TableRead{}
	var o Observed
	views := map[string]*DashboardView{}
	var noText, unread int64
	span := func(first, last *time.Time, l LoggedQuery) {
		if first.IsZero() || l.First.Before(*first) {
			*first = l.First
		}
		if l.Last.After(*last) {
			*last = l.Last
		}
	}
	for _, l := range logged {
		if l.Class == ClassOwn {
			o.OwnRuns += l.Runs
			continue
		}
		if l.Dashboard != "" {
			v := views[l.Dashboard]
			if v == nil {
				v = &DashboardView{ID: l.Dashboard}
				views[l.Dashboard] = v
			}
			v.Runs += l.Runs
			span(&v.First, &v.Last, l)
		}
		if l.Query == "" {
			noText += l.Runs
			continue
		}
		res, err := dql.Parse(l.Query)
		if err != nil {
			unread += l.Runs
		}
		assumed := res.Assumed || err != nil
		for _, m := range res.Metrics {
			k := mkey{m.Key, l.Class}
			r := metrics[k]
			if r == nil {
				r = &ObservedRead{Metric: m.Key, Class: l.Class}
				metrics[k] = r
			}
			r.Runs += l.Runs
			span(&r.First, &r.Last, l)
			r.By = union(r.By, m.By)
			r.Filtered = union(r.Filtered, m.Filtered)
			r.AllDims = r.AllDims || m.AllDims || assumed
			r.Assumed = r.Assumed || assumed
		}
		for _, t := range res.Tables {
			if t.Command == "describe" || t.Command == "load" {
				continue
			}
			k := tkey{t.Table, l.Class}
			r := tables[k]
			if r == nil {
				r = &TableRead{Table: t.Table, Class: l.Class}
				tables[k] = r
			}
			r.Runs += l.Runs
			span(&r.First, &r.Last, l)
		}
	}
	for _, v := range views {
		o.Views = append(o.Views, *v)
	}
	sort.Slice(o.Views, func(i, j int) bool { return o.Views[i].ID < o.Views[j].ID })
	for _, r := range metrics {
		o.Metrics = append(o.Metrics, *r)
	}
	sort.Slice(o.Metrics, func(i, j int) bool {
		if o.Metrics[i].Metric != o.Metrics[j].Metric {
			return o.Metrics[i].Metric < o.Metrics[j].Metric
		}
		return o.Metrics[i].Class < o.Metrics[j].Class
	})
	for _, r := range tables {
		o.Tables = append(o.Tables, *r)
	}
	sort.Slice(o.Tables, func(i, j int) bool {
		if o.Tables[i].Table != o.Tables[j].Table {
			return o.Tables[i].Table < o.Tables[j].Table
		}
		return o.Tables[i].Class < o.Tables[j].Class
	})
	if noText > 0 {
		o.Gaps = append(o.Gaps, Gap{Source: "query log", Reason: fmt.Sprintf("%d query run(s) were logged with no text and may have read anything", noText)})
	}
	if unread > 0 {
		o.Gaps = append(o.Gaps, Gap{Source: "query log", Reason: fmt.Sprintf("%d query run(s) could not be read in full and may have read anything", unread)})
	}
	return o
}

func union(a, b []string) []string {
	if len(b) == 0 {
		return a
	}
	seen := map[string]bool{}
	for _, s := range a {
		seen[s] = true
	}
	for _, s := range b {
		if !seen[s] {
			seen[s] = true
			a = append(a, s)
		}
	}
	sort.Strings(a)
	return a
}
