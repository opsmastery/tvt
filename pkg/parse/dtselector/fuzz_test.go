package dtselector

import (
	"sort"
	"strings"
	"testing"
)

// FuzzParse: never panics; every slice is sorted with no duplicates; a
// selector that parses names at least one metric; one that doesn't gives
// only assumed keys (every dimension read); and a key that parsed exactly
// is one the best-effort scan would also have found, unless it came from
// a key group.
func FuzzParse(f *testing.F) {
	for _, s := range []string{
		`tvt.seed.checkout.errors:splitBy(region):sum`,
		`100*(tvt.seed.checkout.requests:splitBy():sum-tvt.seed.checkout.errors:splitBy():sum)/(tvt.seed.checkout.requests:splitBy():sum)`,
		`tvt.seed.classic_only.queue_depth:splitBy(region):avg`,
		`builtin:host.cpu.usage:filter(and(eq("dt.entity.host","HOST-1"),in("dt.entity.host",entitySelector("type(host),tag(prod)")))):splitBy("dt.entity.host"):avg:sort(value(avg,descending)):limit(10)`,
		`(a:splitBy():sum - b:splitBy():sum) / (a:splitBy():sum) * 100`,
		`custom."5xx_errors":splitBy():auto`,
		`m.x:filter(or(eq("k","Server ~"North~""),not(existsKey(z)))):merge("a")`,
		`m.x:avg:partition("d",value("slow",gt(200)),dimension("x",prefix("p","q")),otherwise("o"))`,
		`builtin:host.cpu.(idle,user):names:parents`,
		`func:slo.name, calc:service.x:timeshift(-1d):rollup(avg,15m)`,
		"(\n a.b\n +\n c.d\n)\n:sort(value(auto,descending))\n:limit(10)",
		`a-b`, `0-A`, `0-a0-0`, `0-0-A-0`, `A-00-.0`, `a.b:`, `a:b:c`, `((`, `"`, `a."`, `a.(`, `a.(b`, `:sum`, `1e`, `-`, `a:filter(`, `builtin:`, ``,
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, sel string) {
		got, err := Parse(sel)
		if err == nil && len(got.Metrics) == 0 {
			t.Fatalf("%q: parsed with no metric", sel)
		}
		keys := make([]string, len(got.Metrics))
		for i, m := range got.Metrics {
			keys[i] = m.Key
			if m.Key == "" {
				t.Fatalf("%q: empty key", sel)
			}
			if err != nil && (!m.AllDims || len(m.Filtered)+len(m.SplitBy)+len(m.Merged)+len(m.Created)+len(m.EntitySelectors) > 0) {
				t.Fatalf("%q: best-effort metric not assumed: %+v", sel, m)
			}
			for _, s := range [][]string{m.Filtered, m.SplitBy, m.Merged, m.Created, m.EntitySelectors} {
				if !strictlySorted(s) {
					t.Fatalf("%q: %q not sorted and deduped", sel, s)
				}
				if s != nil && len(s) == 0 {
					t.Fatalf("%q: empty non-nil slice", sel)
				}
			}
		}
		if !strictlySorted(keys) {
			t.Fatalf("%q: keys %q not sorted and deduped", sel, keys)
		}
		if err == nil && !strings.Contains(sel, ".(") {
			scanned := scanKeys(sel)
			for _, k := range keys {
				if i := sort.SearchStrings(scanned, k); i == len(scanned) || scanned[i] != k {
					t.Fatalf("%q: key %q parsed but the best-effort scan finds only %q", sel, k, scanned)
				}
			}
		}
		again, err2 := Parse(sel)
		if (err == nil) != (err2 == nil) || len(again.Metrics) != len(got.Metrics) {
			t.Fatalf("%q: second parse differs", sel)
		}
	})
}

func strictlySorted(s []string) bool {
	for i := 1; i < len(s); i++ {
		if s[i-1] >= s[i] {
			return false
		}
	}
	return true
}

// FuzzParseTree: the tree export never panics and keeps its contract on
// any input (see checkTree): it accepts and rejects what Parse does, with
// the same error, holds every key and dimension Parse reports, keeps
// every span inside its parent's, and nests no deeper than the parser's
// limits allow.
func FuzzParseTree(f *testing.F) {
	for _, s := range []string{
		`tvt.seed.checkout.errors:splitBy(region):sum`,
		`100*(tvt.seed.checkout.requests:splitBy():sum-tvt.seed.checkout.errors:splitBy():sum)/(tvt.seed.checkout.requests:splitBy():sum)`,
		`tvt.seed.classic_only.queue_depth:splitBy(region):avg`,
		`builtin:host.cpu.usage:filter(and(eq("dt.entity.host","HOST-1"),in("dt.entity.host",entitySelector("type(host),tag(prod)")))):splitBy("dt.entity.host"):avg:sort(value(avg,descending)):limit(10)`,
		`-(a.b:splitBy():sum - 1.5e3) / .5 * 100 + c.d:splitBy()`,
		`a + b * c - d / e, --f`,
		`custom."5xx_errors":splitBy():auto`,
		`m.x:filter(or(eq("k","Server ~"North~""),not(existsKey(z)))):merge("a")`,
		`m.x:avg:partition("d",value("slow",gt(200)),dimension("x",prefix("p","q")),otherwise("o"))`,
		`builtin:host.cpu.(idle,user):names:parents`,
		`func:slo.name, calc:service.x:timeshift(-1d):rollup(avg,15m):rate(5m):percentile(99.9)`,
		"(\n a.b\n +\n c.d\n)\n:sort(value(auto,descending))\n:limit(10)",
		`(a.b, c.d):splitBy("x")`,
		`m.x:limit(1x):default(1e):splitBy(%%,5.m,-)`,
		`a-b`, `0-A`, `a-b-a:splitBy()`, `a.b:`, `a:b:c`, `((`, `"`, `a."`, `a.(`, `a.(b`, `:sum`, `1e`, `-`, `--a`, `a:filter(`, `builtin:`, ``,
		"(A):sort(0(0\xaa))", // not UTF-8: parses, and JSON can't carry the byte
	} {
		f.Add(s)
	}
	for _, s := range goldenInputs(f) {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, sel string) {
		checkTree(t, sel)
	})
}
