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

// FuzzParseTree: the tree export never panics and keeps its contract on
// any input (see checkTree): it accepts and rejects what Parse does, with
// the same error and the same Assumed, holds every key, dimension, table
// and field Parse reports, keeps every span inside its parent's, and
// nests no deeper than the parser's limits allow.
func FuzzParseTree(f *testing.F) {
	for _, s := range []string{
		`timeseries sum(tvt.seed.checkout.errors), by: {region}`,
		`timeseries {total = sum(tvt.seed.checkout.requests), errors = sum(tvt.seed.checkout.errors)} | fieldsAdd sli = ((total[] - errors[]) / total[]) * 100 | fieldsRemove total, errors`,
		`timeseries avg(tvt.seed.notebook_only.latency_ms), by: {region}`,
		`timeseries cpu = avg(dt.host.cpu.usage, filter: host == "a", rollup: max), interval: 5m, from: now()-2h@h, to: @d, bucket: {"b"}`,
		`fetch logs | filter loglevel == "ERROR" and contains(content, "timeout") or not matchesPhrase(content, "connection refused")`,
		`fetch logs | join [fetch dt.system.buckets], kind:leftOuter, on: left[usage.event_bucket] == right[name], prefix: "q." | fields q.name`,
		`fetch logs | lookup [load "/lookups/p"], sourceField:a, lookupField:b | fields lookup.c, arr[0][1], rec[name]`,
		`fetch logs | summarize c = count(), by: {k8s.namespace.name, bin(timestamp, 5m)} | sort c desc, -d asc | limit 10`,
		`fetch logs | fieldsAdd x = -a * b + c / d - e % f, y = a in [fetch x | fields a], z = content ~ "err"`,
		"fetch logs | filter `a b` == \"x\\\"y\" and t == true or n == null xor v == $var | frobnicate k: 0x1F, .5, 2.4e2, 500ms, 1x",
		`metrics | filter metric.key == "a.b" or in(metric.key, "c.d")`,
		`data record(a = 1) | describe logs | fieldsSnapshot logs, by:{a}`,
		`fetch logs, bucket: [ | ], kind: [fetch x] | fields a,, b, | filter f(a b, c) and (d, e) or g[h: i]`,
		`timeseries avg($metric), median(a.b), sum(toLong(c.d)), sum(filter: x), {a: sum(e.f)}`,
		"fetch `` , logs from:-1h | load pricelist | filter a == and",
		`fetch logs | fieldsAdd x = a` + strings.Repeat("[]", maxSubscripts+1) + ` | filter "s"[zap]`,
		`fetch logs | filter (a == "x`, `timeseries sum(m]`, `fetch`, `|`, `[`, `"""`, "`", `$x`, `fetch $t`, `'`, `a = `, `a: `, `@`, `@h`, `- -`, `not`, `in`, `a in`, `a asc`, `asc`, `1 desc`, `left[a]`, `{}`, `()`, `[]`, `a[]`, `f()`, `,`, `a,`, `:`, `=`, ``,
		"fetch logs | filter a == \"\xaa\"", // not UTF-8: parses, and JSON can't carry the byte
		`fetCh 0000,BuCket:[000][]`, `A@0@0`,
		strings.Repeat("(", 70) + "a", strings.Repeat("fetch a|append[", 20),
	} {
		f.Add(s)
	}
	for _, s := range goldenInputs(f) {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, q string) {
		checkTree(t, q)
	})
}
