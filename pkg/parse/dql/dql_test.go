package dql

import (
	"reflect"
	"strings"
	"testing"
)

func metric(key string, by ...string) MetricRef { return MetricRef{Key: key, By: by} }

func table(name string, fields ...string) TableRef {
	return TableRef{Command: "fetch", Table: name, Fields: fields}
}

func TestParse(t *testing.T) {
	for _, tc := range []struct {
		name, q string
		want    Result
		err     string // substring of the error, empty for none
	}{
		// Real queries from the tvt seed and the usage readers.
		{
			name: "seed requests",
			q:    `timeseries sum(tvt.seed.checkout.requests), by: {region}`,
			want: Result{Metrics: []MetricRef{metric("tvt.seed.checkout.requests", "region")}},
		},
		{
			name: "seed cart value",
			q:    `timeseries avg(tvt.seed.checkout.cart_value), by: {region}`,
			want: Result{Metrics: []MetricRef{metric("tvt.seed.checkout.cart_value", "region")}},
		},
		{
			name: "seed notebook only",
			q:    `timeseries avg(tvt.seed.notebook_only.latency_ms), by: {region}`,
			want: Result{Metrics: []MetricRef{metric("tvt.seed.notebook_only.latency_ms", "region")}},
		},
		{
			name: "query execution events",
			q:    `fetch dt.system.events | filter event.kind == "QUERY_EXECUTION_EVENT" | fields timestamp, query_string, user.email | limit 1000`,
			want: Result{Tables: []TableRef{table("dt.system.events", "event.kind", "query_string", "timestamp", "user.email")}},
		},
		{
			name: "billing usage events",
			q:    `fetch dt.system.events | filter event.kind == "BILLING_USAGE_EVENT" | summarize sum(billed_bytes), by:{event.type}`,
			want: Result{Tables: []TableRef{table("dt.system.events", "billed_bytes", "event.kind", "event.type")}},
		},

		// timeseries
		{
			name: "timeseries plain",
			q:    `timeseries avg(dt.host.cpu.usage)`,
			want: Result{Metrics: []MetricRef{metric("dt.host.cpu.usage")}},
		},
		{
			name: "timeseries alias by filter",
			q:    `timeseries x = sum(my.metric), by:{host.name}, filter:{region == "us"}`,
			want: Result{Metrics: []MetricRef{{Key: "my.metric", By: []string{"host.name"}, Filtered: []string{"region"}}}},
		},
		{
			name: "timeseries braces",
			q:    `timeseries {a = avg(m1), b = sum(m2)}, by:{z, a.b, z}`,
			want: Result{Metrics: []MetricRef{metric("m1", "a.b", "z"), metric("m2", "a.b", "z")}},
		},
		{
			name: "timeseries comma separated, by without braces, docs example",
			q: `timeseries min_cpu=min(dt.host.cpu.usage), max(dt.host.cpu.idle, default:99.9), by:dt.entity.host,
			     filter:in(dt.entity.host, "HOST-1", "HOST-2"), interval:1h, from:-7d`,
			want: Result{Metrics: []MetricRef{
				{Key: "dt.host.cpu.idle", By: []string{"dt.entity.host"}, Filtered: []string{"dt.entity.host"}},
				{Key: "dt.host.cpu.usage", By: []string{"dt.entity.host"}, Filtered: []string{"dt.entity.host"}},
			}},
		},
		{
			name: "timeseries rate",
			q:    `timeseries sum(m, rate:1s)`,
			want: Result{Metrics: []MetricRef{metric("m")}},
		},
		{
			name: "timeseries default",
			q:    `timeseries sum(m, default:0)`,
			want: Result{Metrics: []MetricRef{metric("m")}},
		},
		{
			name: "timeseries rollup is not a field",
			q:    `timeseries avg(dt.host.cpu.idle, rollup: avg, default: 0, rate: 10m), nonempty:true, union:true, shift:-7d`,
			want: Result{Metrics: []MetricRef{metric("dt.host.cpu.idle")}},
		},
		{
			name: "timeseries percentile and percentRank",
			q:    "timeseries p99=percentile(dt.service.request.response_time, 99),\n rank=percentRank(dt.service.request.count, 70000), by:{dt.entity.service}\n| limit 5",
			want: Result{Metrics: []MetricRef{
				metric("dt.service.request.count", "dt.entity.service"),
				metric("dt.service.request.response_time", "dt.entity.service"),
			}},
		},
		{
			name: "timeseries countDistinct count start end",
			q:    `timeseries countDistinct(a.b), count(c.d), start(), end()`,
			want: Result{Metrics: []MetricRef{metric("a.b"), metric("c.d")}},
		},
		{
			name: "timeseries nested functions",
			q:    `timeseries x = toLong(round(avg(dt.host.cpu.usage), decimals:1))`,
			want: Result{Metrics: []MetricRef{metric("dt.host.cpu.usage")}},
		},
		{
			name: "timeseries backtick key",
			q:    "timeseries avg(`my-app.requests:total`), by:{`k8s pod`}",
			want: Result{Metrics: []MetricRef{metric("my-app.requests:total", "k8s pod")}},
		},
		{
			name: "timeseries per aggregation filter and bucket",
			q:    `timeseries a = sum(m1, filter:{code == 503}), b = sum(m2), filter:{env == "prod"}, bucket:{"metrics_a", "metrics_b"}`,
			want: Result{Metrics: []MetricRef{
				{Key: "m1", Filtered: []string{"code", "env"}, Buckets: []string{"metrics_a", "metrics_b"}},
				{Key: "m2", Filtered: []string{"env"}, Buckets: []string{"metrics_a", "metrics_b"}},
			}},
		},
		{
			name: "timeseries same key twice merges",
			q:    `timeseries a = sum(m, filter:{x == 1}), b = avg(m), by:{k}`,
			want: Result{Metrics: []MetricRef{{Key: "m", By: []string{"k"}, Filtered: []string{"x"}}}},
		},
		{
			name: "timeseries case insensitive",
			q:    `TimeSeries AVG(m), BY:{k}`,
			want: Result{Metrics: []MetricRef{metric("m", "k")}},
		},
		{
			name: "timeseries filter with subquery",
			q:    `timeseries avg(dt.host.cpu.usage), filter:dt.entity.host in [fetch dt.entity.host | filter os == "LINUX" | fields id]`,
			want: Result{
				Metrics: []MetricRef{{Key: "dt.host.cpu.usage", Filtered: []string{"dt.entity.host"}}},
				Tables:  []TableRef{table("dt.entity.host", "id", "os")},
			},
		},
		{
			name: "timeseries then pipeline, docs example",
			q: `timeseries usage=avg(dt.host.cpu.usage), by: dt.entity.host
			| fieldsAdd entityName(dt.entity.host)
			| filter dt.entity.host.name == "EasyTrade"
			| summarize usage=avg(usage[]), by:{timeframe, interval}`,
			want: Result{Metrics: []MetricRef{metric("dt.host.cpu.usage", "dt.entity.host")}},
		},
		{
			name: "timeseries key that needs quoting is assumed",
			q:    `timeseries sum(my-metric), by:{k}`,
			want: Result{Metrics: []MetricRef{metric("my-metric", "k")}, Assumed: true},
		},
		{
			name: "timeseries variable key is assumed",
			q:    `timeseries sum($Metric)`,
			want: Result{Metrics: []MetricRef{metric("$Metric")}, Assumed: true},
		},
		{
			name: "timeseries unknown aggregation is assumed",
			q:    `timeseries median(m)`,
			want: Result{Metrics: []MetricRef{metric("m")}, Assumed: true},
		},
		{
			name: "timeseries without aggregation is assumed",
			q:    `timeseries m`,
			want: Result{Assumed: true},
		},

		{
			name: "timeseries empty backtick key is assumed",
			q:    "timeseries sum(``), by:{``, k}",
			want: Result{Assumed: true},
		},

		// metrics
		{
			name: "metrics listing",
			q:    `metrics | filter dt.entity.host == "HOST-1" | dedup metric.key`,
			want: Result{Tables: []TableRef{{Command: "metrics", Table: "metrics", Fields: []string{"dt.entity.host", "metric.key"}}}},
		},
		{
			name: "metrics listing naming keys",
			q:    `metrics, bucket:{"default_metrics"} | filter metric.key == "a.b" or in(metric.key, {"c.d", "e.f"})`,
			want: Result{
				Metrics: []MetricRef{{Key: "a.b", AllDims: true}, {Key: "c.d", AllDims: true}, {Key: "e.f", AllDims: true}},
				Tables:  []TableRef{{Command: "metrics", Table: "metrics", Buckets: []string{"default_metrics"}, Fields: []string{"metric.key"}}},
			},
		},

		// fetch and its parameters
		{
			name: "fetch parameters",
			q:    `fetch logs, from:now()-2h, to:-1h@h, samplingRatio:100, scanLimitGBytes:-1`,
			want: Result{Tables: []TableRef{table("logs")}},
		},
		{
			name: "fetch timeframe",
			q:    `fetch spans, timeframe:"2021-10-20T00:00:00Z/2021-10-28T12:00:00Z"`,
			want: Result{Tables: []TableRef{table("spans")}},
		},
		{
			name: "fetch bucket parameter",
			q:    `fetch logs, bucket:{"default_logs", "logs_365_*"} | limit 1`,
			want: Result{Tables: []TableRef{{Command: "fetch", Table: "logs", Buckets: []string{"default_logs", "logs_365_*"}}}},
		},
		{
			name: "bucket filter ==",
			q:    `fetch logs | filter dt.system.bucket == "default_logs"`,
			want: Result{Tables: []TableRef{{Command: "fetch", Table: "logs", Buckets: []string{"default_logs"}, Fields: []string{"dt.system.bucket"}}}},
		},
		{
			name: "bucket filter in list",
			q:    `fetch logs | filter in(dt.system.bucket, {"b","a"}) or "c" == dt.system.bucket`,
			want: Result{Tables: []TableRef{{Command: "fetch", Table: "logs", Buckets: []string{"a", "b", "c"}, Fields: []string{"dt.system.bucket"}}}},
		},
		{
			name: "bucket filter in values and array",
			q:    `fetch bizevents | filter in(dt.system.bucket, "a", "b") and in(dt.system.bucket, array("c")) | filterOut matchesValue(dt.system.bucket, "d*")`,
			want: Result{Tables: []TableRef{{Command: "fetch", Table: "bizevents", Buckets: []string{"a", "b", "c", "d*"}, Fields: []string{"dt.system.bucket"}}}},
		},
		{
			name: "bucket inequality names no bucket",
			q:    `fetch logs | filter dt.system.bucket != "x" and other == "y"`,
			want: Result{Tables: []TableRef{table("logs", "dt.system.bucket", "other")}},
		},
		{
			name: "fetch entity and backtick table",
			q:    "fetch dt.entity.host | append [fetch `my table`]",
			want: Result{Tables: []TableRef{table("dt.entity.host"), table("my table")}},
		},

		// other data sources
		{
			name: "data",
			q:    `data record(a = 3, b = "x"), record(a = 4) | filter a > 3 | fields b`,
			want: Result{},
		},
		{
			name: "data json raw string",
			q:    `data json:"""[{"fetch": "logs | fetch spans"}]""" | fields fetch`,
			want: Result{},
		},
		{
			name: "describe",
			q:    `describe bizevents`,
			want: Result{Tables: []TableRef{{Command: "describe", Table: "bizevents"}}},
		},
		{
			name: "load",
			q:    `load "/lookups/pricelist" | filter price > 10`,
			want: Result{Tables: []TableRef{{Command: "load", Table: "/lookups/pricelist", Fields: []string{"price"}}}},
		},
		{
			name: "fieldsSnapshot",
			q:    `fieldsSnapshot logs, bucket:{"default_logs"}, by:{k8s.namespace.name}`,
			want: Result{Tables: []TableRef{{Command: "fieldsSnapshot", Table: "logs", Buckets: []string{"default_logs"}, Fields: []string{"k8s.namespace.name"}}}},
		},

		// pipeline commands
		{
			name: "filter and filterOut",
			q:    `fetch logs | filter loglevel == "ERROR" and not contains(content, "timeout") | filterOut isNull(k8s.pod.name) or status >= 500`,
			want: Result{Tables: []TableRef{table("logs", "content", "k8s.pod.name", "loglevel", "status")}},
		},
		{
			name: "fields family",
			q: `fetch logs | fieldsAdd len = stringLength(content), up = upper(host.name) | fieldsKeep len, trace_id
			| fieldsRemove span_id | fieldsRename svc = service.name | fields svc, ` + "`weird name`" + `, alias = dt.source_entity`,
			want: Result{Tables: []TableRef{table("logs", "content", "dt.source_entity", "host.name", "len", "service.name", "span_id", "svc", "trace_id", "weird name")}},
		},
		{
			name: "summarize",
			q:    `fetch spans | summarize {c = count(), p = percentile(duration, 95)}, by:{service.name, bucket = bin(start_time, 1h)}`,
			want: Result{Tables: []TableRef{table("spans", "duration", "service.name", "start_time")}},
		},
		{
			name: "makeTimeseries",
			q:    `fetch logs | makeTimeseries count(default: 0), avg(size), interval: 30m, by:{k8s.cluster.name}, time: ingest_time`,
			want: Result{Tables: []TableRef{table("logs", "ingest_time", "k8s.cluster.name", "size")}},
		},
		{
			name: "sort and limit",
			q:    `fetch events | sort timestamp desc, event.type asc, prio | limit 10`,
			want: Result{Tables: []TableRef{table("events", "event.type", "prio", "timestamp")}},
		},
		{
			name: "parse",
			q:    `fetch logs | parse content, "LD 'status=' INT:status ' ' IPADDR:ip" | parse other, """JSON{STRING:"a|b"}:j""" | filter status > 400`,
			want: Result{Tables: []TableRef{table("logs", "content", "other", "status")}},
		},
		{
			name: "expand",
			q:    `fetch spans | expand span.events | expand e = links`,
			want: Result{Tables: []TableRef{table("spans", "links", "span.events")}},
		},
		{
			name: "search",
			q:    `fetch logs | search "error" | search content ~ "time*out"`,
			want: Result{Tables: []TableRef{table("logs", "content")}},
		},
		{
			name: "dedup",
			q:    `fetch logs | dedup {host.name, service}, sort:{timestamp desc}`,
			want: Result{Tables: []TableRef{table("logs", "host.name", "service", "timestamp")}},
		},
		{
			name: "fieldsSummary fieldsFlatten fieldsMove",
			q:    `fetch logs, samplingRatio: 10000 | fieldsSummary dt.entity.host, topValues: 10, extrapolateSamples: true | fieldsFlatten rec, prefix:"r." | fieldsMove a, after:b`,
			want: Result{Tables: []TableRef{table("logs", "a", "b", "dt.entity.host", "rec")}},
		},
		{
			name: "array access and keywords",
			q:    `fetch logs | filter tags[0] == "a" and arr[][name] == NULL or ok == TRUE xor n in [fetch spans | fields n]`,
			want: Result{Tables: []TableRef{table("logs", "arr", "n", "name", "ok", "tags"), table("spans", "n")}},
		},

		// comments and quoting
		{
			name: "comments",
			q:    "// fetch hidden1\nfetch logs // | fetch hidden2\n/* | fetch hidden3\n */ | filter a == 1 /* b */ | fields c",
			want: Result{Tables: []TableRef{table("logs", "a", "c")}},
		},
		{
			name: "strings hide syntax",
			q:    `fetch logs | filter content == "x | fetch spans // \" [ {" and a == "\\" | fields b`,
			want: Result{Tables: []TableRef{table("logs", "a", "b", "content")}},
		},
		{
			name: "backtick fields with escapes",
			q:    "fetch logs | filter `my host*` == 1 and `a\\`b` == 2 and `LOCAL\\\\Soft` == 3 | fields `fetch spans`",
			want: Result{Tables: []TableRef{table("logs", "LOCAL\\Soft", "a`b", "fetch spans", "my host*")}},
		},

		// subqueries
		{
			name: "lookup",
			q: `fetch bizevents | lookup [ load "/lookups/pricelist" ], sourceField: product.id, lookupField: id, fields:{unit = price}
			| fields lookup.price, total`,
			want: Result{Tables: []TableRef{
				{Command: "load", Table: "/lookups/pricelist", Fields: []string{"id", "lookup.price", "price", "total"}},
				table("bizevents", "lookup.price", "product.id", "total"),
			}},
		},
		{
			name: "lookup with prefix",
			q:    `fetch logs | lookup [fetch dt.entity.host | fields id, entity.name], sourceField:dt.entity.host, lookupField:id, prefix:"host." | fields host.entity.name`,
			want: Result{Tables: []TableRef{
				table("dt.entity.host", "entity.name", "host.entity.name", "id"),
				table("logs", "dt.entity.host", "host.entity.name"),
			}},
		},
		{
			name: "join",
			q: `fetch logs | join [fetch spans | filter duration > 1s], kind: leftOuter, executionOrder: leftFirst,
			on: { left[trace_id] == right[trace.id], dt.entity.host }, fields: { svc = service.name } | filter right.span_id == "x"`,
			want: Result{Tables: []TableRef{
				table("logs", "dt.entity.host", "right.span_id", "trace_id"),
				table("spans", "dt.entity.host", "duration", "right.span_id", "service.name", "span_id", "trace.id"),
			}},
		},
		{
			name: "joinNested",
			q:    `fetch dt.entity.host | joinNested services = [fetch dt.entity.service], on: { left[id] == right[runs_on] }, fields: { entity.name }`,
			want: Result{Tables: []TableRef{
				table("dt.entity.host", "id"),
				table("dt.entity.service", "entity.name", "runs_on"),
			}},
		},
		{
			name: "append sees later fields",
			q:    `fetch logs | filter a == 1 | append [fetch events | filter b == 2] | fields c`,
			want: Result{Tables: []TableRef{table("events", "b", "c"), table("logs", "a", "c")}},
		},
		{
			name: "append timeseries, docs example",
			q: `timeseries avail=avg(dt.host.disk.avail), by:{dt.entity.host}, from:-24h
			| append [ timeseries avail.7d=avg(dt.host.disk.used), by:{host.name}, shift:-7d ]`,
			want: Result{Metrics: []MetricRef{metric("dt.host.disk.avail", "dt.entity.host"), metric("dt.host.disk.used", "host.name")}},
		},
		{
			name: "join timeseries, docs example",
			q: `timeseries http_503=sum(http_requests, default:0), filter:{code==503}, nonempty:true
			| join on:interval, [timeseries http_total=sum(http_requests)], fields:{http_total}
			| fieldsadd ratio=http_503[]/http_total[]*100`,
			want: Result{Metrics: []MetricRef{{Key: "http_requests", Filtered: []string{"code"}}}},
		},
		{
			name: "nested subqueries",
			q:    `fetch logs | lookup [fetch spans | join [fetch events | append [fetch bizevents]], on:id], sourceField:a, lookupField:b`,
			want: Result{Tables: []TableRef{
				table("bizevents", "b", "id"),
				table("events", "b", "id"),
				table("logs", "a"),
				table("spans", "b", "id"),
			}},
		},
		{
			name: "same table twice merges",
			q:    `fetch logs | filter a == 1 | append [fetch logs | filter dt.system.bucket == "x"]`,
			want: Result{Tables: []TableRef{{Command: "fetch", Table: "logs", Buckets: []string{"x"}, Fields: []string{"a", "dt.system.bucket"}}}},
		},

		// not understood: never "no reader"
		{
			name: "unknown commands",
			q:    `fetch logs | zzFuture a, b | fields c | smartscapeNodes "HOST" | ZZFUTURE x | zzFuture y`,
			want: Result{Tables: []TableRef{table("logs", "a", "b", "c", "x", "y")}, Unknown: []string{"ZZFUTURE", "smartscapeNodes", "zzFuture"}, Assumed: true},
		},
		{
			name: "unknown command with subquery",
			q:    `timeseries sum(m) | traverse [fetch spans | fields a], x`,
			want: Result{Metrics: []MetricRef{metric("m")}, Tables: []TableRef{table("spans", "a")}, Unknown: []string{"traverse"}, Assumed: true},
		},
		{
			name: "unknown first command",
			q:    `smartscapeNodes "HOST" | fields id`,
			want: Result{Unknown: []string{"smartscapeNodes"}, Assumed: true},
		},
		{
			name: "pipeline without a data source",
			q:    `filter a == 1`,
			want: Result{Assumed: true},
		},
		{
			name: "fetch variable table",
			q:    `fetch $Table | fields a`,
			want: Result{Tables: []TableRef{table("$Table", "a")}, Assumed: true},
		},
		{
			name: "fetch missing comma",
			q:    `fetch logs from:-1h`,
			want: Result{Tables: []TableRef{table("logs")}, Assumed: true},
		},

		// malformed: error, Assumed, names still returned
		{
			name: "unterminated string",
			q:    "fetch logs | filter a == \"oops\n| append [fetch spans] | append [timeseries sum(m)]",
			want: Result{Metrics: []MetricRef{metric("m")}, Tables: []TableRef{table("logs", "a"), table("spans")}, Assumed: true},
			err:  "unterminated string",
		},
		{
			name: "unterminated backtick",
			q:    "timeseries sum(`a.b), by:{k}",
			want: Result{Assumed: true},
			err:  "unterminated field name",
		},
		{
			name: "unterminated comment",
			q:    "fetch logs /* | fetch spans",
			want: Result{Tables: []TableRef{table("logs")}, Assumed: true},
			err:  "unterminated comment",
		},
		{
			name: "unclosed bracket",
			q:    `fetch logs | lookup [fetch spans | filter (a == 1 | fields b`,
			want: Result{Tables: []TableRef{table("logs"), table("spans", "a", "b", "fields")}, Assumed: true},
			err:  "missing )",
		},
		{
			name: "mismatched bracket, names found by the flat scan",
			q:    `timeseries {sum(m1), avg(m2]) | append (fetch logs | join [fetch spans}, on:x`,
			want: Result{Metrics: []MetricRef{metric("m1"), metric("m2")}, Tables: []TableRef{table("logs"), table("spans")}, Assumed: true},
			err:  "expected ), found ]",
		},
		{
			name: "stray closer",
			q:    `fetch logs ] | fields a`,
			want: Result{Tables: []TableRef{table("logs", "a")}, Assumed: true},
			err:  "unexpected ]",
		},
		{
			name: "empty command",
			q:    `fetch logs | | fields a |`,
			want: Result{Tables: []TableRef{table("logs", "a")}, Assumed: true},
			err:  "empty command",
		},
		{
			name: "empty subquery",
			q:    `fetch logs | append []`,
			want: Result{Tables: []TableRef{table("logs")}, Assumed: true},
			err:  "empty command",
		},
		{
			name: "bad character",
			q:    `fetch logs | filter a == 'x' | fields b`,
			want: Result{Tables: []TableRef{table("logs", "a", "b", "x")}, Assumed: true},
			err:  `unexpected character '\''`,
		},
		{
			name: "command is not a name",
			q:    `"fetch" logs | fetch spans`,
			want: Result{Tables: []TableRef{table("spans")}, Assumed: true},
			err:  "expected a command name",
		},
		{
			name: "fetch without a table",
			q:    `fetch | filter a == 1`,
			want: Result{Assumed: true},
			err:  "fetch needs a data object",
		},
		{
			name: "join without a subquery",
			q:    `fetch logs | join spans, on:id`,
			want: Result{Tables: []TableRef{table("logs", "id", "spans")}, Assumed: true},
			err:  "join needs a subquery",
		},
		{
			name: "only an error",
			q:    `'`,
			want: Result{Assumed: true},
			err:  "unexpected character",
		},

		// nothing to read
		{name: "empty", q: "", want: Result{}},
		{name: "blank and comments", q: " \n\t// nothing\n/* at all */ ", want: Result{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Parse(tc.q)
			if tc.err == "" && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
				t.Fatalf("error %v, want one containing %q", err, tc.err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("query: %s\n got: %+v\nwant: %+v", tc.q, got, tc.want)
			}
		})
	}
}

// A syntax error always comes with Assumed, and never with fewer metric
// keys or table names than the same query cut off before the error.
func TestErrorIsAssumed(t *testing.T) {
	for _, q := range []string{
		`fetch logs | filter (`,
		`timeseries sum(m), by:{`,
		`fetch logs | lookup [fetch spans`,
		"fetch logs | fields `x",
		`fetch logs | filter a == "x`,
		`fetch logs ) | append [fetch spans]`,
		`fetch logs | append [fetch spans | append [timeseries max(a.b), by:{c}`,
	} {
		got, err := Parse(q)
		if err == nil || !got.Assumed {
			t.Errorf("%s: err %v, assumed %v, want an error and Assumed", q, err, got.Assumed)
		}
		if len(got.Metrics)+len(got.Tables) == 0 {
			t.Errorf("%s: no references, want the names before the error", q)
		}
	}
}

func TestOversizedQuery(t *testing.T) {
	q := "fetch logs | filter " + strings.Repeat(`a == "b" or `, maxQueryBytes/12) + "c == 1"
	if len(q) <= maxQueryBytes {
		t.Fatalf("test query too short: %d", len(q))
	}
	got, err := Parse(q)
	if err == nil || !strings.Contains(err.Error(), "limit") {
		t.Errorf("err %v, want the size limit", err)
	}
	if !reflect.DeepEqual(got, Result{Assumed: true}) {
		t.Errorf("got %+v, want only Assumed", got)
	}
	// Just under the limit still parses.
	q = "fetch logs | filter " + strings.Repeat(`a == "b" or `, (maxQueryBytes-64)/12) + "c == 1"
	got, err = Parse(q)
	if err != nil || got.Assumed || len(got.Tables) != 1 {
		t.Errorf("under the limit: %v, %+v", err, got.Tables)
	}
}

func TestNestingIsBounded(t *testing.T) {
	// Brackets past maxDepth: an error, and the names inside still found.
	deep := "fetch logs | filter " + strings.Repeat("(", maxDepth+5) + "a" + strings.Repeat(")", maxDepth+5) + " | append [fetch spans]"
	got, err := Parse(deep)
	if err == nil || !strings.Contains(err.Error(), "nested too deeply") || !got.Assumed {
		t.Errorf("deep brackets: err %v, assumed %v", err, got.Assumed)
	}
	if want := []TableRef{table("logs", "a"), table("spans")}; !reflect.DeepEqual(got.Tables, want) {
		t.Errorf("deep brackets: tables %+v, want %+v", got.Tables, want)
	}

	// Subqueries past maxSubqueryDepth: an error, every table still named.
	n := maxSubqueryDepth + 3
	q := "fetch t0"
	for i := 1; i <= n; i++ {
		q += " | append [fetch t" + string(rune('a'+i))
	}
	q += strings.Repeat("]", n)
	got, err = Parse(q)
	if err == nil || !strings.Contains(err.Error(), "subqueries nested too deeply") || !got.Assumed {
		t.Errorf("deep subqueries: err %v, assumed %v", err, got.Assumed)
	}
	if len(got.Tables) != n+1 {
		t.Errorf("deep subqueries: %d tables, want %d", len(got.Tables), n+1)
	}

	// A huge run of opening brackets must not overflow the stack.
	for _, open := range []string{"(", "[", "{"} {
		got, err = Parse("fetch logs | filter " + strings.Repeat(open, 200000))
		if err == nil || !got.Assumed || len(got.Tables) != 1 {
			t.Errorf("200000 x %s: err %v, %+v", open, err, got)
		}
	}
}

func TestTooManySources(t *testing.T) {
	q := "fetch t0"
	for i := 0; i < maxLive+10; i++ {
		q += " | append [fetch logs" + strings.Repeat("x", i%7) + string(rune('a'+i%26)) + "]"
	}
	q += " | fields z"
	got, err := Parse(q)
	if err == nil || !strings.Contains(err.Error(), "data sources") || !got.Assumed {
		t.Errorf("err %v, assumed %v, want the source limit", err, got.Assumed)
	}
	if len(got.Tables) < maxLive {
		t.Errorf("%d tables, want every table named", len(got.Tables))
	}
}
