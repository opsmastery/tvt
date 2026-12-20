package dql

import (
	"reflect"
	"sort"
	"strings"
	"testing"
)

// FuzzParse: never panics; output is deterministic, sorted and deduped;
// an error or an unknown command always sets Assumed; an oversized query
// is refused; and names never come back empty.
func FuzzParse(f *testing.F) {
	for _, s := range []string{
		`timeseries sum(tvt.seed.checkout.requests), by: {region}`,
		`timeseries avg(tvt.seed.checkout.cart_value), by: {region}`,
		`timeseries avg(tvt.seed.notebook_only.latency_ms), by: {region}`,
		`fetch dt.system.events | filter event.kind == "QUERY_EXECUTION_EVENT" | fields timestamp, query_string, user.email | limit 1000`,
		`fetch dt.system.events | filter event.kind == "BILLING_USAGE_EVENT" | summarize sum(billed_bytes), by:{event.type}`,
		`timeseries {a = avg(m1), b = sum(m2, rate:1s, default:0)}, by:{k}, filter:{region == "us"}, bucket:{"b"}`,
		"timeseries p=percentile(`my-key`, 99), start(), end(), by:dt.entity.host, filter:x in [fetch dt.entity.host | fields id]",
		`fetch logs, bucket:{"default_logs"}, from:-2h@h | filter in(dt.system.bucket, {"a","b"}) or dt.system.bucket == "c"`,
		`fetch logs | lookup [load "/lookups/p"], sourceField:a, lookupField:b, prefix:"p." | fields p.c`,
		`fetch logs | join [fetch spans], on:{left[a] == right[b], c}, kind:leftOuter | joinNested n = [fetch events], on:{id}`,
		`fetch logs | append [timeseries max(m)] | sort a desc | dedup b | expand c | parse content, """LD:x"""`,
		`metrics | filter metric.key == "a.b" | zzUnknown [fetch bizevents]`,
		"// c\nfetch logs /* c */ | filter `a b` == \"x\\\"y\" and arr[][f] > 1.5",
		`data record(a = 1) | describe logs | fieldsSnapshot logs, by:{a}`,
		`fetch logs | filter (a == "x`, `timeseries sum(m]`, `fetch`, `|`, `[`, `"""`, "`", `$x`, `fetch $t`, `'`, "timeseries perCentile(``", "fetch `` | fields ``",
		strings.Repeat("[", 100) + "fetch logs", strings.Repeat("fetch a|append[", 30),
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, q string) {
		got, err := Parse(q)
		again, err2 := Parse(q)
		if !reflect.DeepEqual(got, again) || (err == nil) != (err2 == nil) {
			t.Fatalf("%q: not deterministic:\n%+v\n%+v", q, got, again)
		}
		if err != nil && !got.Assumed {
			t.Fatalf("%q: error %v without Assumed", q, err)
		}
		if len(got.Unknown) > 0 && !got.Assumed {
			t.Fatalf("%q: unknown commands %q without Assumed", q, got.Unknown)
		}
		if len(q) > maxQueryBytes && err == nil {
			t.Fatalf("oversized query (%d bytes) accepted", len(q))
		}
		strict := func(what string, s []string) {
			if !sort.StringsAreSorted(s) {
				t.Fatalf("%q: %s not sorted: %q", q, what, s)
			}
			for i := 1; i < len(s); i++ {
				if s[i] == s[i-1] {
					t.Fatalf("%q: %s has a duplicate: %q", q, what, s)
				}
			}
		}
		strict("Unknown", got.Unknown)
		for i, m := range got.Metrics {
			if m.Key == "" {
				t.Fatalf("%q: empty metric key", q)
			}
			if i > 0 && got.Metrics[i-1].Key >= m.Key {
				t.Fatalf("%q: Metrics not sorted or deduped: %+v", q, got.Metrics)
			}
			strict("By", m.By)
			strict("Filtered", m.Filtered)
			strict("Metric.Buckets", m.Buckets)
		}
		for i, tb := range got.Tables {
			if tb.Command == "" {
				t.Fatalf("%q: table without a command: %+v", q, tb)
			}
			if i > 0 {
				p := got.Tables[i-1]
				if p.Table > tb.Table || (p.Table == tb.Table && p.Command >= tb.Command) {
					t.Fatalf("%q: Tables not sorted or deduped: %+v", q, got.Tables)
				}
			}
			strict("Table.Buckets", tb.Buckets)
			strict("Fields", tb.Fields)
		}
	})
}
