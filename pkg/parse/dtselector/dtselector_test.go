package dtselector

import (
	"reflect"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	const entity = `type(host),tag(prod)`
	for _, tc := range []struct {
		name string
		in   string
		want []Metric
	}{
		{"bare key", `builtin:host.cpu.usage`, []Metric{{Key: "builtin:host.cpu.usage", AllDims: true}}},
		{"custom key, no prefix", `tvt.seed.checkout.requests`, []Metric{{Key: "tvt.seed.checkout.requests", AllDims: true}}},
		{"calculated keys", `func:slo.name, calc:service.x:avg, ext:cloud.aws.ec2_cpu`, []Metric{
			{Key: "calc:service.x", AllDims: true},
			{Key: "ext:cloud.aws.ec2_cpu", AllDims: true},
			{Key: "func:slo.name", AllDims: true},
		}},
		{"aggregation only keeps every dimension", `builtin:host.cpu.usage:avg`, []Metric{{Key: "builtin:host.cpu.usage", AllDims: true}}},
		{"lab: splitBy unquoted", `tvt.seed.checkout.errors:splitBy(region):sum`, []Metric{
			{Key: "tvt.seed.checkout.errors", SplitBy: []string{"region"}},
		}},
		{"lab: classic only", `tvt.seed.classic_only.queue_depth:splitBy(region):avg`, []Metric{
			{Key: "tvt.seed.classic_only.queue_depth", SplitBy: []string{"region"}},
		}},
		{"lab: SLO ratio", `100*(tvt.seed.checkout.requests:splitBy():sum-tvt.seed.checkout.errors:splitBy():sum)/(tvt.seed.checkout.requests:splitBy():sum)`, []Metric{
			{Key: "tvt.seed.checkout.errors"},
			{Key: "tvt.seed.checkout.requests"},
		}},
		{"empty splitBy reads no dimension", `builtin:host.cpu.usage:splitBy()`, []Metric{{Key: "builtin:host.cpu.usage"}}},
		{"splitBy quoted, sorted, deduped", `m.x:splitBy("b","a", b)`, []Metric{{Key: "m.x", SplitBy: []string{"a", "b"}}}},
		{"full chain", `builtin:host.cpu.usage:filter(and(eq("dt.entity.host","HOST-1"),in("dt.entity.host",entitySelector("type(host),tag(prod)")))):splitBy("dt.entity.host"):avg:sort(value(avg,descending)):limit(10)`, []Metric{{
			Key: "builtin:host.cpu.usage", Filtered: []string{"dt.entity.host"}, SplitBy: []string{"dt.entity.host"},
			EntitySelectors: []string{entity},
		}}},
		{"every filter condition", `m.x:filter(eq(a,"1"),ne("b","2"),prefix("c","3"),suffix("d","4"),contains("e","5"),existsKey("f"),remainder("g"),series(avg,gt(5)),or(eq("h","6"),not(eq("i","7")))):splitBy()`, []Metric{{
			Key: "m.x", Filtered: []string{"a", "b", "c", "d", "e", "f", "g", "h", "i"},
		}}},
		{"filter alone keeps every dimension", `m.x:filter(eq("a","1"))`, []Metric{{Key: "m.x", Filtered: []string{"a"}, AllDims: true}}},
		{"tilde escapes", `m.x:filter(or(eq("k8s.cluster.name","Server ~"North~""),in("dt.entity.host",entitySelector("type(~"HOST~"),tag(~"easy~~Travel~")")))):splitBy()`, []Metric{{
			Key: "m.x", Filtered: []string{"dt.entity.host", "k8s.cluster.name"},
			EntitySelectors: []string{`type("HOST"),tag("easy~Travel")`},
		}}},
		{"merge alone still reads the other dimensions", `m.x:count:merge("dt.entity.geolocation")`, []Metric{{
			Key: "m.x", Merged: []string{"dt.entity.geolocation"}, AllDims: true,
		}}},
		{"merge after splitBy", `m.x:splitBy("a","b"):merge("b")`, []Metric{{Key: "m.x", SplitBy: []string{"a", "b"}, Merged: []string{"b"}}}},
		{"names, parents, sort by dimension", `m.x:names:parents:splitBy("a"):sort(dimension("a",ascending,natural),value(percentile(90),descending))`, []Metric{{
			Key: "m.x", Filtered: []string{"a"}, SplitBy: []string{"a"},
		}}},
		{"value transformations", `m.x:splitBy():percentile(99.9):fold(max):timeshift(-1d):rate(5m):default(0,always):rollup(avg,15m):last(avg):lastReal:delta:smooth(skipfirst):setUnit(Byte):toUnit(Byte,MegaByte):median:min:max:count:value:auto:histogram:fold:last:rate`, []Metric{{Key: "m.x"}}},
		{"partition by value", `m.x:avg:partition("Action duration",value("slow",gt(200)),value("fast",lt(100)),value("normal",otherwise)):splitBy("Action duration")`, []Metric{{
			Key: "m.x", SplitBy: []string{"Action duration"}, Created: []string{"Action duration"},
		}}},
		{"partition by dimension", `m.x:partition("tier",dimension("gold",or(prefix("plan","g"),eq(region,"eu"))),dimension("rest",otherwise),otherwise("none")):splitBy(tier)`, []Metric{{
			Key: "m.x", Filtered: []string{"plan", "region"}, SplitBy: []string{"tier"}, Created: []string{"tier"},
		}}},
		{"quoted key section", `custom."5xx_errors":splitBy():auto`, []Metric{{Key: "custom.5xx_errors"}}},
		{"dashes and underscores in a key", `ext:my-ext.queue_depth.p-99:splitBy()`, []Metric{
			{Key: "ext.queue_depth.p", AllDims: true},
			{Key: "ext:my", AllDims: true},
			{Key: "ext:my-ext.queue_depth.p-99"},
		}},
		{"comma-separated selectors", "builtin:host.cpu.user:sort(value(max,descending)):limit(10),\n builtin:host.cpu.idle:splitBy()", []Metric{
			{Key: "builtin:host.cpu.idle"},
			{Key: "builtin:host.cpu.user", AllDims: true},
		}},
		{"same key twice merges", `m.x:splitBy("a"), m.x:filter(eq("b","1")):splitBy("c")`, []Metric{{
			Key: "m.x", Filtered: []string{"b"}, SplitBy: []string{"a", "c"},
		}}},
		{"same key, one occurrence unsplit", `m.x:splitBy("a") / m.x`, []Metric{{Key: "m.x", SplitBy: []string{"a"}, AllDims: true}}},
		{"arithmetic with numbers and negation", `-(a.b:splitBy():sum - 1.5e3) / .5 * 100 + c.d:splitBy()`, []Metric{{Key: "a.b"}, {Key: "c.d"}}},
		{"multi-line expression", "(\n  builtin:host.cpu.usage:filter(eq(\"dt.entity.host\",\"HOST-001\")):splitBy()\n  +\n  builtin:host.cpu.usage:filter(eq(\"dt.entity.host\",\"HOST-002\")):splitBy()\n)\n/2", []Metric{{
			Key: "builtin:host.cpu.usage", Filtered: []string{"dt.entity.host"},
		}}},
		{"chain on a line of its own", "builtin:host.cpu.usage\n:filter(\n  or(\n    eq(\"dt.entity.host\",\"HOST-001\"),\n    eq(\"dt.entity.host\",\"HOST-002\")\n  )\n)\n:splitBy()\n:avg", []Metric{{
			Key: "builtin:host.cpu.usage", Filtered: []string{"dt.entity.host"},
		}}},
		{"chain on a parenthesised expression", "(\n builtin:host.cpu.usage\n +\n builtin:host.cpu.idle\n)\n:sort(value(auto,descending))\n:limit(10)", []Metric{
			{Key: "builtin:host.cpu.idle", AllDims: true},
			{Key: "builtin:host.cpu.usage", AllDims: true},
		}},
		{"splitBy after arithmetic comes too late", `(a.b + c.d:splitBy("x")):splitBy("y")`, []Metric{
			{Key: "a.b", SplitBy: []string{"y"}, AllDims: true},
			{Key: "c.d", SplitBy: []string{"x", "y"}},
		}},
		{"chain on a parenthesised key", `(a.b):filter(eq("x","1")):splitBy("y")`, []Metric{{Key: "a.b", Filtered: []string{"x"}, SplitBy: []string{"y"}}}},
		{"scalar arithmetic then splitBy", `(a.b * 100):splitBy()`, []Metric{{Key: "a.b"}}},
		{"parenthesised list", `(a.b, c.d):splitBy("x")`, []Metric{{Key: "a.b", SplitBy: []string{"x"}}, {Key: "c.d", SplitBy: []string{"x"}}}},
		{"key group", `builtin:host.cpu.(idle, user):splitBy()`, []Metric{{Key: "builtin:host.cpu.idle"}, {Key: "builtin:host.cpu.user"}}},
		{"doc example: gc duration", "(\nbuiltin:tech.jvm.memory.gc.collectionTime\n/\nbuiltin:tech.jvm.memory.pool.collectionCount:splitBy(\"dt.entity.process_group_instance\")\n):sort(value(max,descending))", []Metric{
			{Key: "builtin:tech.jvm.memory.gc.collectionTime", AllDims: true},
			{Key: "builtin:tech.jvm.memory.pool.collectionCount", SplitBy: []string{"dt.entity.process_group_instance"}},
		}},
		{"classic SLO form, every operand parenthesised", `((builtin:service.errors.server.successCount:splitBy())/(builtin:service.requestCount.server:splitBy()))*(100)`, []Metric{
			{Key: "builtin:service.errors.server.successCount"},
			{Key: "builtin:service.requestCount.server"},
		}},
	} {
		got, err := Parse(tc.in)
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if !reflect.DeepEqual(got.Metrics, tc.want) {
			t.Errorf("%s:\n got  %+v\n want %+v", tc.name, got.Metrics, tc.want)
		}
	}
}

// A selector that can't be read is an error plus every token that could
// be a metric key, each reading every dimension: never "no reader".
func TestParseMalformed(t *testing.T) {
	for _, tc := range []struct {
		name    string
		in      string
		errText string
		keys    []string
	}{
		{"unclosed parenthesis", `(a.b:splitBy() + c.d:splitBy()`, "unclosed", []string{"a.b", "c.d"}},
		{"stray closing parenthesis", `a.b:splitBy()) / c.d`, "without a matching", []string{"a.b", "c.d"}},
		{"unclosed arguments", `builtin:host.cpu.usage:filter(eq("a","b") + other.metric`, "transformation arguments", []string{"a", "b", "builtin:host.cpu.usage", "eq", "other.metric"}},
		{"unterminated string", `a.b:filter(eq("x,"y")):splitBy() + c.d`, "", []string{"a.b", "c.d", "eq", "x", "y"}},
		{"unterminated string at the end", `a.b:splitBy("region`, "unterminated string", []string{"a.b", "region"}},
		{"unknown transformation", `a.b:explode(3):splitBy(), c.d`, `unknown transformation "explode"`, []string{"a.b", "a.b:explode", "c.d", "explode"}},
		{"unknown filter condition", `a.b:filter(regex("x","y")):splitBy()`, `unknown filter condition "regex"`, []string{"a.b"}},
		{"in without entitySelector", `a.b:filter(in("x","y")):splitBy()`, "entitySelector", []string{"a.b"}},
		{"unknown key prefix", `myprefix:some.metric:splitBy()`, "unknown transformation", []string{"myprefix", "myprefix:some.metric", "some.metric"}},
		{"missing operator", `a.b c.d`, "expected an operator", []string{"a.b", "c.d"}},
		{"dangling operator", `a.b:splitBy() +`, "ends where", []string{"a.b"}},
		{"trailing comma", `a.b,`, "ends where", []string{"a.b"}},
		{"empty parentheses", `() + a.b`, "expected a metric key", []string{"a.b"}},
		{"key ends with a dot", `a.b.:avg`, "expected a metric key section", []string{"a.b"}},
		{"subtraction without spaces behind a prefix", `builtin:a.b-builtin:c.d`, "unknown transformation", []string{"builtin", "builtin:a.b", "builtin:a.b-builtin", "builtin:c.d"}},
		{"key section starting with a digit", `custom.x + 5xx.errors`, "runs into", []string{"custom.x"}},
		{"quoted section in a broken selector", `custom."5xx_errors":nope`, "unknown transformation", []string{"custom.5xx_errors", "nope"}},
		{"key group in a broken selector", `builtin:host.cpu.(idle,user):nope`, "unknown transformation", []string{"builtin:host.cpu.idle", "builtin:host.cpu.user", "nope"}},
		{"garbage", `%%% {up} [5m] @@`, "expected a metric key", []string{"up"}},
		{"PromQL is not a selector", `sum by (job) (rate(http_requests_total[5m]))`, "expected an operator", []string{"by", "http_requests_total", "job", "rate", "sum"}},
		{"only a number", `100`, "no metric key", nil},
		{"empty", "", "empty selector", nil},
		{"whitespace", " \n\t", "empty selector", nil},
		{"too deep", strings.Repeat("(", maxDepth+1) + "a.b" + strings.Repeat(")", maxDepth+1), "nested deeper", []string{"a.b"}},
		{"arguments too deep", "a.b:filter(" + strings.Repeat("not(", maxDepth) + `eq("x","y")` + strings.Repeat(")", maxDepth) + ")", "nested deeper", []string{"a.b"}},
	} {
		got, err := Parse(tc.in)
		if err == nil {
			t.Errorf("%s: no error, got %+v", tc.name, got)
			continue
		}
		if !strings.HasPrefix(err.Error(), "dtselector: ") || !strings.Contains(err.Error(), tc.errText) {
			t.Errorf("%s: error %q, want it to contain %q", tc.name, err, tc.errText)
		}
		var keys []string
		for _, m := range got.Metrics {
			keys = append(keys, m.Key)
			if !m.AllDims || m.Filtered != nil || m.SplitBy != nil || m.Merged != nil {
				t.Errorf("%s: best-effort metric %+v, want only the key and AllDims", tc.name, m)
			}
		}
		if !reflect.DeepEqual(keys, tc.keys) {
			t.Errorf("%s:\n got  %q\n want %q", tc.name, keys, tc.keys)
		}
	}
}

// Nesting at the limit parses; the limit is on depth, not on length.
func TestParseBounds(t *testing.T) {
	deep := strings.Repeat("(", maxDepth) + "a.b" + strings.Repeat(")", maxDepth)
	if _, err := Parse(deep); err != nil {
		t.Errorf("depth %d: %v", maxDepth, err)
	}
	long := "a.b" + strings.Repeat(" + a.b:splitBy()", 20000)
	got, err := Parse(long)
	if err != nil || len(got.Metrics) != 1 || !got.Metrics[0].AllDims {
		t.Errorf("long expression: %+v, %v", got, err)
	}
	// Hostile inputs: every byte opens something, to the size limit. Each
	// must fail, and fast: a scan that looks ahead to the end from every
	// opener would not finish.
	n := maxSelectorBytes / 8
	for _, hostile := range []string{
		strings.Repeat("(", 8*n),
		"a:filter(" + strings.Repeat("not(", 2*n),
		strings.Repeat("-", 8*n-1),
		strings.Repeat(`"`, 8*n-1),
		strings.Repeat(`"~`, 4*n),
		strings.Repeat(`a:sum(`, n),
		strings.Repeat(`a.(`, 2*n),
		strings.Repeat(`a.(b `, n),
		strings.Repeat(`a:sum("~`, n),
		strings.Repeat(`a :`, 2*n),
		strings.Repeat(`a-`, 4*n) + "a:nope",
		strings.Repeat(`0-`, 4*n) + "a:nope",
	} {
		if _, err := Parse(hostile); err == nil {
			t.Errorf("hostile input %.12q... parsed", hostile)
		}
	}
}

// A selector over the size limit isn't parsed. It gets the reading of one
// that doesn't parse: an error and assumed keys, never "reads nothing".
func TestOversizedSelectorIsConservative(t *testing.T) {
	sel := strings.Repeat(`tvt.seed.checkout.requests:splitBy():sum + `, maxSelectorBytes/40) + `tvt.seed.checkout.errors:splitBy()`
	if len(sel) <= maxSelectorBytes {
		t.Fatalf("test selector too short: %d", len(sel))
	}
	got, err := Parse(sel)
	if err == nil || !strings.Contains(err.Error(), "limit") {
		t.Errorf("err %v, want the size limit", err)
	}
	want := []Metric{{Key: "tvt.seed.checkout.errors", AllDims: true}, {Key: "tvt.seed.checkout.requests", AllDims: true}}
	if !reflect.DeepEqual(got.Metrics, want) {
		t.Errorf("got %+v, want %+v", got.Metrics, want)
	}
}

// The same selector always gives the same result, whatever order its
// parts are written in.
func TestParseDeterministic(t *testing.T) {
	a := `z.m:filter(eq("b","1"),eq("a","2")):splitBy("y","x"), a.m:merge("q","p")`
	b := `a.m:merge("p","q"), z.m:filter(eq("a","2"),eq("b","1")):splitBy("x","y")`
	ra, erra := Parse(a)
	rb, errb := Parse(b)
	if erra != nil || errb != nil {
		t.Fatal(erra, errb)
	}
	for i := 0; i < 20; i++ {
		again, _ := Parse(a)
		if !reflect.DeepEqual(ra, again) {
			t.Fatalf("run %d differs: %+v vs %+v", i, ra, again)
		}
	}
	if !reflect.DeepEqual(ra, rb) {
		t.Errorf("order changed the result:\n %+v\n %+v", ra, rb)
	}
}
