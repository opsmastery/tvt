package dql

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

// render writes a tree without its offsets, one line, so a test can state
// the shape it expects. Commands are joined by " | ", an unknown command
// has a ? before its name, and " (assumed)" follows an assumed tree.
//
//	name                 field
//	key:name             metric key
//	obj:name             data object
//	id:name              identifier (a bare word that is not a field)
//	$name                variable
//	"value"              string, by its unescaped value
//	#90  dur:5m          number, duration
//	bool:true  null      boolean, null
//	f(a, b)              call
//	{a, b}  (x)  x[a]    list, group, index
//	[fetch obj:logs]     subquery
//	un[- -](x)           prefix operators
//	bin[and and](a,b,c)  one precedence level
//	name: x              named parameter
//	name = x             alias
//	x desc               sort direction
//	?<text>              opaque, ?<> for an empty slot
func render(t *Tree) string {
	out := renderCommands(t.Commands)
	if t.Assumed {
		out += " (assumed)"
	}
	return out
}

func renderCommands(cmds []Command) string {
	parts := make([]string, len(cmds))
	for i, c := range cmds {
		parts[i] = c.Name
		if c.Unknown {
			parts[i] = "?" + c.Name
		}
		if len(c.Args) > 0 {
			parts[i] += " " + renderExprs(c.Args)
		}
	}
	return strings.Join(parts, " | ")
}

func renderExprs(es []Expr) string {
	parts := make([]string, len(es))
	for i := range es {
		parts[i] = renderExpr(&es[i])
	}
	return strings.Join(parts, ", ")
}

func renderExpr(e *Expr) string {
	switch e.Kind {
	case KindField:
		return e.Name
	case KindMetricKey:
		return "key:" + e.Name
	case KindDataObject:
		return "obj:" + e.Name
	case KindIdentifier:
		return "id:" + e.Name
	case KindVariable:
		return e.Name
	case KindString:
		return `"` + e.Value + `"`
	case KindNumber:
		return "#" + e.Text
	case KindDuration:
		return "dur:" + e.Text
	case KindBoolean:
		return "bool:" + e.Value
	case KindNull:
		return "null"
	case KindCall:
		return e.Name + "(" + renderExprs(e.Args) + ")"
	case KindList:
		return "{" + renderExprs(e.Args) + "}"
	case KindGroup:
		return "(" + renderExpr(e.X) + ")"
	case KindIndex:
		return renderExpr(e.X) + "[" + renderExprs(e.Args) + "]"
	case KindSubquery:
		return "[" + renderCommands(e.Commands) + "]"
	case KindUnary:
		return "un[" + strings.Join(e.Ops, " ") + "](" + renderExpr(e.X) + ")"
	case KindBinary:
		return "bin[" + strings.Join(e.Ops, " ") + "](" + renderExprs(e.Args) + ")"
	case KindParam:
		return e.Name + ": " + renderExpr(e.X)
	case KindAlias:
		return e.Name + " = " + renderExpr(e.X)
	case KindOrder:
		return renderExpr(e.X) + " " + e.Dir
	case KindOpaque:
		return "?<" + e.Text + ">"
	}
	return "BAD KIND " + e.Kind
}

// One case per node kind, per shape a consumer translates first, and per
// shape it has to be able to refuse by name.
func TestParseTree(t *testing.T) {
	for _, tc := range []struct {
		name, in, want string
	}{
		// timeseries: the shapes translated first
		{"timeseries sum by", `timeseries sum(tvt.seed.checkout.errors), by: {region}`,
			`timeseries sum(key:tvt.seed.checkout.errors), by: {region}`},
		{"timeseries avg min max count", `timeseries avg(a.b), min(a.b), max(a.b), count(a.b)`,
			`timeseries avg(key:a.b), min(key:a.b), max(key:a.b), count(key:a.b)`},
		{"timeseries filter equality", `timeseries avg(dt.host.cpu.usage), by: {dt.entity.host}, filter: host.name == "web-1"`,
			`timeseries avg(key:dt.host.cpu.usage), by: {dt.entity.host}, filter: bin[==](host.name, "web-1")`},
		{"timeseries interval from to", `timeseries cpu = avg(dt.host.cpu.usage), interval: 5m, from: now()-2h, to: now()`,
			`timeseries cpu = avg(key:dt.host.cpu.usage), interval: dur:5m, from: bin[-](now(), dur:2h), to: now()`},
		{"timeseries arithmetic between series", `timeseries ratio = sum(a.errors) / sum(a.requests) * 100`,
			`timeseries ratio = bin[/ *](sum(key:a.errors), sum(key:a.requests), #100)`},
		{"SLO shape", `timeseries {total = sum(tvt.seed.checkout.requests), errors = sum(tvt.seed.checkout.errors)} | fieldsAdd sli = ((total[] - errors[]) / total[]) * 100 | fieldsRemove total, errors`,
			`timeseries {total = sum(key:tvt.seed.checkout.requests), errors = sum(key:tvt.seed.checkout.errors)} | fieldsAdd sli = bin[*]((bin[/]((bin[-](total[], errors[])), total[])), #100) | fieldsRemove total, errors`},
		{"timeseries aggregation parameters", `timeseries x = toLong(sum(a.b)) + avg(c.d, filter: e == "f", rollup: max, default: 0), bucket: {"b1", "b2"}, union: true`,
			`timeseries x = bin[+](toLong(sum(key:a.b)), avg(key:c.d, filter: bin[==](e, "f"), rollup: id:max, default: #0)), bucket: {"b1", "b2"}, union: bool:true`},
		{"timeseries quoted key", "timeseries sum(`my metric`), by: {`my dim`}",
			`timeseries sum(key:my metric), by: {my dim}`},
		{"timeseries percentile", `timeseries p = percentile(a.b, 99.9)`,
			`timeseries p = percentile(key:a.b, #99.9)`},

		// fetch logs with the filters translated first
		{"logs filter equality contains matchesPhrase", `fetch logs | filter loglevel == "ERROR" and contains(content, "timeout") | filter matchesPhrase(content, "connection refused")`,
			`fetch obj:logs | filter bin[and](bin[==](loglevel, "ERROR"), contains(content, "timeout")) | filter matchesPhrase(content, "connection refused")`},
		{"fetch parameters", `fetch logs, from: now()-2h@h, to: @d, scanLimitGBytes: 500, samplingRatio: 100`,
			`fetch obj:logs, from: bin[-](now(), bin[@](dur:2h, id:h)), to: un[@](id:d), scanLimitGBytes: #500, samplingRatio: #100`},
		{"fetch bucket", `fetch logs, bucket: {"default_logs", "audit_*"} | filter dt.system.bucket == "default_logs"`,
			`fetch obj:logs, bucket: {"default_logs", "audit_*"} | filter bin[==](dt.system.bucket, "default_logs")`},

		// commands a consumer refuses by name
		{"fieldsAdd with array arithmetic", `fetch logs | fieldsAdd d = arr[] * 2, e = arr[0], f = rec[name], g = m[0][1]`,
			`fetch obj:logs | fieldsAdd d = bin[*](arr[], #2), e = arr[#0], f = rec[name], g = m[#0][#1]`},
		{"join on sides", `fetch logs | join [fetch dt.system.buckets], kind:leftOuter, on: left[usage.event_bucket] == right[name]`,
			`fetch obj:logs | join [fetch obj:dt.system.buckets], kind: id:leftOuter, on: bin[==](id:left[usage.event_bucket], id:right[name])`},
		{"join on list with prefix", `fetch logs | join [fetch spans | fields trace_id, duration], on: {trace_id}, prefix: "s.", executionOrder: leftFirst | filter s.duration > 1s`,
			`fetch obj:logs | join [fetch obj:spans | fields trace_id, duration], on: {trace_id}, prefix: "s.", executionOrder: id:leftFirst | filter bin[>](s.duration, dur:1s)`},
		{"joinNested", `fetch logs | joinNested [fetch events], on: left[id] == right[id], fields: {kind}`,
			`fetch obj:logs | joinNested [fetch obj:events], on: bin[==](id:left[id], id:right[id]), fields: {kind}`},
		{"lookup", `fetch logs | lookup [fetch dt.entity.host | fields id, entity.name], sourceField: dt.entity.host, lookupField: id`,
			`fetch obj:logs | lookup [fetch obj:dt.entity.host | fields id, entity.name], sourceField: dt.entity.host, lookupField: id`},
		{"left and right are fields outside a join condition", `fetch logs | lookup [fetch x], on: left[a] == right | filter left[0] == 1`,
			`fetch obj:logs | lookup [fetch obj:x], on: bin[==](left[a], right) | filter bin[==](left[#0], #1)`},
		{"parse", `fetch logs | parse content, "LD 'status=' INT:status"`,
			`fetch obj:logs | parse content, "LD 'status=' INT:status"`},
		{"summarize", `fetch logs | summarize errors = countIf(loglevel == "ERROR"), total = count(), by: {k8s.namespace.name, slot = bin(timestamp, 5m)}`,
			`fetch obj:logs | summarize errors = countIf(bin[==](loglevel, "ERROR")), total = count(), by: {k8s.namespace.name, slot = bin(timestamp, dur:5m)}`},
		{"sort and limit", `fetch logs | sort timestamp desc, loglevel, -count() ASC | limit 100`,
			`fetch obj:logs | sort timestamp desc, loglevel, un[-](count()) asc | limit #100`},
		{"append", `fetch logs | append [fetch events | limit 1]`,
			`fetch obj:logs | append [fetch obj:events | limit #1]`},
		{"makeTimeseries", `fetch logs | makeTimeseries count(), by: {loglevel}, interval: 1m`,
			`fetch obj:logs | makeTimeseries count(), by: {loglevel}, interval: dur:1m`},
		{"fields commands", `fetch logs | fields a, b = c | fieldsKeep a | fieldsRename d = a | dedup d | expand d | fieldsFlatten d | filterOut d == 1 | search "x" | fieldsSummary d | fieldsMove d`,
			`fetch obj:logs | fields a, b = c | fieldsKeep a | fieldsRename d = a | dedup d | expand d | fieldsFlatten d | filterOut bin[==](d, #1) | search "x" | fieldsSummary d | fieldsMove d`},
		{"unknown command", `fetch logs | frobnicate a, b: 1 | limit 1`,
			`fetch obj:logs | ?frobnicate a, b: #1 | limit #1 (assumed)`},

		// the other data source commands
		{"data", `data record(a = 1, b = "x"), record(a = 2)`, `data record(a = #1, b = "x"), record(a = #2)`},
		{"describe", `describe logs`, `describe obj:logs`},
		{"fieldsSnapshot", `fieldsSnapshot logs, by: {host.name}`, `fieldsSnapshot obj:logs, by: {host.name}`},
		{"load", `load "/lookups/pricelist" | limit 1`, `load "/lookups/pricelist" | limit #1`},
		{"load without quotes", `load pricelist`, `load obj:pricelist (assumed)`},
		{"metrics", `metrics from: now()-7d | filter metric.key == "dt.host.cpu.usage" | limit 1`,
			`metrics from: bin[-](now(), dur:7d) | filter bin[==](metric.key, "dt.host.cpu.usage") | limit #1`},
		{"commands in any case", "FETCH logs | FIELDSADD a = 1 | Filter a == 1 AND NOT b OR c XOR d",
			`fetch obj:logs | fieldsAdd a = #1 | filter bin[or](bin[and](bin[==](a, #1), un[not](b)), bin[xor](c, d))`},
		{"no data source first", `filter a == 1`, `filter bin[==](a, #1) (assumed)`},
		{"empty query", ``, ``},
		{"only comments", "// nothing\n/* at all */", ``},
		{"comments between tokens", "fetch logs // the source\n| limit /* rows */ 1", `fetch obj:logs | limit #1`},

		// literals keep their kind
		{"strings", `data record(s = "a\"b", raw = """x"y""", empty = "")`, `data record(s = "a"b", raw = "x"y", empty = "")`},
		{"numbers", `data record(a = 90, b = 99.9, c = 2.4e2, d = 0x1F, e = .5)`, `data record(a = #90, b = #99.9, c = #2.4e2, d = #0x1F, e = #.5)`},
		{"durations", `data record(a = 10ns, b = 5us, c = 500ms, d = 5s, e = 1m, f = 1h, g = 30d, h = 2w, i = 1M, j = 3q, k = 1y)`,
			`data record(a = dur:10ns, b = dur:5us, c = dur:500ms, d = dur:5s, e = dur:1m, f = dur:1h, g = dur:30d, h = dur:2w, i = dur:1M, j = dur:3q, k = dur:1y)`},
		{"what is no number or duration is opaque", `data record(a = 1x, b = 1e, c = 1h30m, d = 1_000, e = 0x, f = 1H)`,
			`data record(a = ?<1x>, b = ?<1e>, c = ?<1h30m>, d = ?<1_000>, e = ?<0x>, f = ?<1H>)`},
		{"booleans and null", `fetch logs | filter a == true and b == FALSE and isNull(c) or d == Null`,
			`fetch obj:logs | filter bin[or](bin[and and](bin[==](a, bool:true), bin[==](b, bool:false), isNull(c)), bin[==](d, null))`},
		{"variable", `fetch logs | filter host.name == $host`, `fetch obj:logs | filter bin[==](host.name, $host)`},
		{"quoted field", "fetch logs | filter `my field` == 1 | fields `a\\`b`", "fetch obj:logs | filter bin[==](my field, #1) | fields a`b"},

		// operators, by the precedence of the DQL reference
		{"arithmetic precedence", `fetch logs | fieldsAdd x = -a * b + c / d - e % f`,
			`fetch obj:logs | fieldsAdd x = bin[+ -](bin[*](un[-](a), b), bin[/](c, d), bin[%](e, f))`},
		{"one level is one flat node", `fetch logs | filter a or b or c | fieldsAdd x = a - b + c - d, y = a / b * c % d`,
			`fetch obj:logs | filter bin[or or](a, b, c) | fieldsAdd x = bin[- + -](a, b, c, d), y = bin[/ * %](a, b, c, d)`},
		{"comparisons", `fetch logs | filter a != 1 and b < 2 and c <= 3 and d > 4 and e >= 5`,
			`fetch obj:logs | filter bin[and and and and](bin[!=](a, #1), bin[<](b, #2), bin[<=](c, #3), bin[>](d, #4), bin[>=](e, #5))`},
		{"arithmetic binds tighter than comparison", `fetch logs | filter a + 1 > b * 2`,
			`fetch obj:logs | filter bin[>](bin[+](a, #1), bin[*](b, #2))`},
		{"search operator", `fetch logs | filter content ~ "err" and a == 1`,
			`fetch obj:logs | filter bin[and](bin[~](content, "err"), bin[==](a, #1))`},
		{"in with a subquery", `fetch logs | filter not host in [fetch dt.entity.host | fields id]`,
			`fetch obj:logs | filter un[not](bin[in](host, [fetch obj:dt.entity.host | fields id]))`},
		{"in as a function", `fetch logs | filter in(loglevel, "ERROR", "WARN")`,
			`fetch obj:logs | filter in(loglevel, "ERROR", "WARN")`},
		{"not, once and twice", `fetch logs | filter not a == 1 and not not b`,
			`fetch obj:logs | filter bin[and](un[not](bin[==](a, #1)), un[not not](b))`},
		{"negation runs", `fetch logs | fieldsAdd x = - -a, y = 1 - -2`,
			`fetch obj:logs | fieldsAdd x = un[- -](a), y = bin[-](#1, un[-](#2))`},
		{"time alignment", `fetch logs, from: -2h@h, to: now()@d - 1h | fieldsAdd t = timestamp@3h, u = @d@h`,
			`fetch obj:logs, from: bin[@](un[-](dur:2h), id:h), to: bin[-](bin[@](now(), id:d), dur:1h) | fieldsAdd t = bin[@](timestamp, dur:3h), u = bin[@](un[@](id:d), id:h)`},
		{"parentheses", `fetch logs | filter (a or b) and (c)`,
			`fetch obj:logs | filter bin[and]((bin[or](a, b)), (c))`},
		{"lists", `fetch logs | fieldsKeep {a, b}, {} | summarize count(), by: {a, alias = b}`,
			`fetch obj:logs | fieldsKeep {a, b}, {} | summarize count(), by: {a, alias = b}`},
		{"index after a call or a parenthesis", `fetch logs | fieldsAdd a = splitString(content, " ")[0], b = (x)[1]`,
			`fetch obj:logs | fieldsAdd a = splitString(content, " ")[#0], b = (x)[#1]`},

		// what the parser does not understand stays, as text
		{"empty slots", `fetch logs | fields a,, b, | filter f(a,,b)`,
			`fetch obj:logs | fields a, ?<>, b, ?<> | filter f(a, ?<>, b)`},
		{"parameter and alias without a value", `fetch logs, from: | fieldsAdd a =`,
			`fetch obj:logs, from: ?<> | fieldsAdd a = ?<>`},
		{"an operator without an operand", `fetch logs | filter a == | limit 1`,
			`fetch obj:logs | filter ?<a ==> | limit #1`},
		{"two operands without an operator", `fetch logs | filter f(a b, c) and d`,
			`fetch obj:logs | filter bin[and](f(?<a b>, c), d)`},
		{"opaque inside a parenthesis", `fetch logs | filter (a, b) or c`,
			`fetch obj:logs | filter bin[or]((?<a, b>), c)`},
		{"a subscript is not a parameter list", `fetch logs | fieldsAdd x = a[b: c]`,
			`fetch obj:logs | fieldsAdd x = a[?<b: c>]`},
		{"a subscript after a literal", `fetch logs | fieldsAdd x = "s"[frobnicate]`,
			`fetch obj:logs | fieldsAdd x = ?<"s"[frobnicate]> (assumed)`},
		{"more subscripts than the parser reads", `fetch logs | fieldsAdd x = a` + strings.Repeat("[]", maxSubscripts) + `, y = a` + strings.Repeat("[]", maxSubscripts+1),
			`fetch obj:logs | fieldsAdd x = a` + strings.Repeat("[]", maxSubscripts) + `, y = ?<a` + strings.Repeat("[]", maxSubscripts+1) + `>`},
		{"metric key that is not a plain name", `timeseries avg($metric), by: {host}`,
			`timeseries avg(?<$metric>), by: {host} (assumed)`},
		{"metric key wrapped in a function", `timeseries sum(toLong(a.b))`,
			`timeseries sum(?<toLong(a.b)>) (assumed)`},
		{"aggregation the reference does not list", `timeseries median(a.b)`,
			`timeseries median(key:a.b) (assumed)`},
		{"a parameter where the key belongs", `timeseries sum(filter: x == 1)`,
			`timeseries sum(filter: bin[==](x, #1)) (assumed)`},
		{"timeseries item that is no expression", `timeseries {a: sum(a.b)}`,
			`timeseries {?<a: sum(a.b)>}`},
		{"data object that is not a plain name", `fetch $table | limit 1`,
			`fetch ?<$table> | limit #1 (assumed)`},
		{"data object with something behind it", `fetch logs from:-1h`,
			`fetch ?<logs from:-1h> (assumed)`},
		{"data object after an empty name", "fetch ``, logs",
			"fetch ?<``>, obj:logs (assumed)"},
		{"a bare-word parameter that is no bare word", `fetch logs | join [fetch x], on: {a}, kind: 5 + 1`,
			`fetch obj:logs | join [fetch obj:x], on: {a}, kind: ?<5 + 1>`},
		{"kind in a data source command is an expression", `fetch logs, kind: a`,
			`fetch obj:logs, kind: a`},
		{"a block that is no pipeline, where the parser does not look", `fetch logs, bucket: [ | ] | limit 1`,
			`fetch obj:logs, bucket: ?<[ | ]> | limit #1`},
		{"keyword where an operand belongs", `fetch logs | filter a == and`,
			`fetch obj:logs | filter ?<a == and>`},
		{"a subscript on a block that is no pipeline", `fetch logs, bucket: [000][]`,
			`fetch obj:logs, bucket: ?<[000]>[]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree, err := ParseTree(tc.in)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got := render(tree); got != tc.want {
				t.Errorf("query: %s\n got: %s\nwant: %s", tc.in, got, tc.want)
			}
			checkTree(t, tc.in)
		})
	}
}

// Every opaque node says why.
func TestParseTreeOpaqueReasons(t *testing.T) {
	for _, tc := range []struct {
		in, text, reason string
	}{
		{`fetch logs | fields a,, b`, ``, reasonEmpty},
		{`fetch logs | filter a ==`, `a ==`, reasonExpression},
		{`data record(a = 1x)`, `1x`, reasonNumber},
		{`fetch logs | join [fetch x], on: {a}, kind: 5`, `5`, reasonWord},
		{`timeseries avg($metric)`, `$metric`, reasonMetricKey},
		{`fetch $table`, `$table`, reasonDataObject},
		{`fetch logs, bucket: [ | ]`, `[ | ]`, reasonPipeline},
	} {
		tree, err := ParseTree(tc.in)
		if err != nil {
			t.Errorf("%s: %v", tc.in, err)
			continue
		}
		var found []Expr
		tree.Walk(nil, func(e *Expr) {
			if e.Kind == KindOpaque {
				found = append(found, *e)
			}
		})
		if len(found) != 1 || found[0].Text != tc.text || found[0].Reason != tc.reason {
			t.Errorf("%s: opaque nodes %+v, want one with text %q and reason %q", tc.in, found, tc.text, tc.reason)
		}
	}
}

// The JSON form, field for field, on one small query.
func TestParseTreeJSON(t *testing.T) {
	tree, err := ParseTree("fetch logs | filter `a b` == \"x\\\"\" and not c[0] > -1h | zap k: true")
	if err != nil {
		t.Fatal(err)
	}
	// Without HTML escaping, so > reads as itself. A decoder takes either.
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(tree); err != nil {
		t.Fatal(err)
	}
	got := strings.TrimSpace(buf.String())
	want := `{"commands":[` +
		`{"name":"fetch","pos":0,"end":10,"args":[{"kind":"dataObject","pos":6,"end":10,"name":"logs"}]},` +
		`{"name":"filter","pos":13,"end":53,"args":[{"kind":"binary","pos":20,"end":53,"ops":["and"],"args":[` +
		`{"kind":"binary","pos":20,"end":34,"ops":["=="],"args":[` +
		`{"kind":"field","pos":20,"end":25,"name":"a b"},` +
		`{"kind":"string","pos":29,"end":34,"text":"\"x\\\"\"","value":"x\""}]},` +
		`{"kind":"unary","pos":39,"end":53,"ops":["not"],"x":{"kind":"binary","pos":43,"end":53,"ops":[">"],"args":[` +
		`{"kind":"index","pos":43,"end":47,"x":{"kind":"field","pos":43,"end":44,"name":"c"},"args":[{"kind":"number","pos":45,"end":46,"text":"0"}]},` +
		`{"kind":"unary","pos":50,"end":53,"ops":["-"],"x":{"kind":"duration","pos":51,"end":53,"text":"1h"}}]}}]}]},` +
		`{"name":"zap","unknown":true,"pos":56,"end":67,"args":[{"kind":"param","pos":60,"end":67,"name":"k","x":{"kind":"boolean","pos":63,"end":67,"text":"true","value":"true"}}]}],` +
		`"assumed":true}`
	if got != want {
		t.Errorf("JSON form changed:\n got: %s\nwant: %s", got, want)
	}
}

func TestParam(t *testing.T) {
	tree, err := ParseTree(`timeseries avg(a.b, Rollup: max), BY: {region}, interval: 5m`)
	if err != nil {
		t.Fatal(err)
	}
	args := tree.Commands[0].Args
	if by := Param(args, "by"); by == nil || by.Kind != KindList || len(by.Args) != 1 || by.Args[0].Name != "region" {
		t.Errorf("by: got %+v", by)
	}
	if iv := Param(args, "Interval"); iv == nil || iv.Kind != KindDuration || iv.Text != "5m" {
		t.Errorf("interval: got %+v", iv)
	}
	if r := Param(args[0].Args, "rollup"); r == nil || r.Kind != KindIdentifier || r.Name != "max" {
		t.Errorf("rollup: got %+v", r)
	}
	if f := Param(args, "filter"); f != nil {
		t.Errorf("filter: got %+v, want nil", f)
	}
	if p := Param(nil, "by"); p != nil {
		t.Errorf("no arguments: got %+v", p)
	}
}

func TestWalk(t *testing.T) {
	tree, err := ParseTree(`fetch logs | join [fetch spans | limit 1], on: {id} | sort a desc`)
	if err != nil {
		t.Fatal(err)
	}
	var seen []string
	tree.Walk(
		func(c *Command) { seen = append(seen, c.Name) },
		func(e *Expr) { seen = append(seen, e.Kind) },
	)
	want := "fetch dataObject join subquery fetch dataObject limit number param list field sort order field"
	if got := strings.Join(seen, " "); got != want {
		t.Errorf("walk order:\n got: %s\nwant: %s", got, want)
	}
	var nilTree *Tree
	nilTree.Walk(func(*Command) { t.Error("a nil tree has no command") }, nil)
}

// What Parse rejects, ParseTree rejects with the same words and no tree.
func TestParseTreeRejectsWhatParseRejects(t *testing.T) {
	sources := `fetch logs`
	for i := 0; i < maxLive; i++ {
		sources += ` | append [fetch t` + fmt.Sprint(i) + `]`
	}
	for _, in := range []string{
		`fetch logs | filter content == "abc`,
		"fetch logs | filter `abc == 1",
		`fetch logs /* no end`,
		`fetch logs | filter a ! b`,
		`fetch logs | filter (a == 1`,
		`fetch logs | filter a == 1)`,
		`fetch logs | filter f(a]`,
		`fetch logs |`,
		`| fetch logs`,
		`fetch logs || limit 1`,
		`"logs" | limit 1`,
		`fetch`,
		`fetch , from: now()`,
		`fetch logs | join on: {a}`,
		`fetch logs | lookup sourceField: a`,
		`fetch logs | filter a in []`,
		`fetch logs | append [ | ]`,
		`fetch logs | append [5]`,
		`fetch logs | filter ` + strings.Repeat("(", maxDepth+1) + "a" + strings.Repeat(")", maxDepth+1),
		`fetch logs` + strings.Repeat(" | append [fetch logs", maxSubqueryDepth+1) + strings.Repeat("]", maxSubqueryDepth+1),
		sources,
		`fetch logs | filter a == "` + strings.Repeat("x", maxQueryBytes) + `"`,
	} {
		tree, err := ParseTree(in)
		_, perr := Parse(in)
		if err == nil || perr == nil {
			t.Errorf("%.60q: ParseTree error %v, Parse error %v, want both", in, err, perr)
			continue
		}
		if err.Error() != perr.Error() {
			t.Errorf("%.60q: ParseTree says %q, Parse says %q", in, err, perr)
		}
		if tree != nil {
			t.Errorf("%.60q: a tree came back with the error", in)
		}
	}
}

// A long expression is flat, deep brackets nest exactly as written, and
// neither is a problem to encode.
func TestParseTreeBounds(t *testing.T) {
	long := `fetch logs | filter a == 1` + strings.Repeat(` or a == 1`, 20000)
	tree, err := ParseTree(long)
	if err != nil {
		t.Fatal(err)
	}
	if or := tree.Commands[1].Args[0]; or.Kind != KindBinary || len(or.Args) != 20001 || exprDepth(&or) != 3 {
		t.Errorf("long or: kind %q with %d operands, depth %d", or.Kind, len(or.Args), exprDepth(&or))
	}
	checkTree(t, long)

	// The limit is on depth, not on length: many commands, many arguments.
	wide := `fetch logs` + strings.Repeat(` | fields a, b, c`, 20000)
	tree, err = ParseTree(wide)
	if err != nil {
		t.Fatal(err)
	}
	if len(tree.Commands) != 20001 {
		t.Errorf("wide: %d commands", len(tree.Commands))
	}
	checkTree(t, wide)

	deep := `fetch logs | filter ` + strings.Repeat("(", maxDepth) + "a" + strings.Repeat(")", maxDepth)
	tree, err = ParseTree(deep)
	if err != nil {
		t.Fatal(err)
	}
	if d := exprDepth(&tree.Commands[1].Args[0]); d != maxDepth+1 {
		t.Errorf("deep parentheses: depth %d, want %d", d, maxDepth+1)
	}
	checkTree(t, deep)

	// Every level the grammar has, inside every bracket: as deep as a
	// tree gets. It still encodes and decodes.
	worst := "a"
	for i := 0; i < maxDepth; i++ {
		worst = "k: a = not -f(" + worst + ")" + strings.Repeat("[]", maxSubscripts) + " * 1 @ h + 1 ~ 1 == 1 in 1 and 1 xor 1 or z desc"
	}
	worst = `fetch logs | fields ` + worst
	tree, err = ParseTree(worst)
	if err != nil {
		t.Fatal(err)
	}
	if d := exprDepth(&tree.Commands[1].Args[0]); d != levelDepth*maxDepth+1 {
		t.Errorf("worst case: depth %d, want %d", d, levelDepth*maxDepth+1)
	}
	checkTree(t, worst)

	subs := `fetch logs` + strings.Repeat(" | append [fetch logs", maxSubqueryDepth) + strings.Repeat("]", maxSubqueryDepth)
	if _, err = ParseTree(subs); err != nil {
		t.Fatal(err)
	}
	checkTree(t, subs)

	// A megabyte of prefix operators is one node.
	signs := `fetch logs | fieldsAdd x = ` + strings.Repeat("-", maxQueryBytes-64) + "a"
	tree, err = ParseTree(signs)
	if err != nil {
		t.Fatal(err)
	}
	if x := tree.Commands[1].Args[0].X; x.Kind != KindUnary || len(x.Ops) != maxQueryBytes-64 || x.X.Kind != KindField {
		t.Errorf("minus signs: kind %q with %d ops", x.Kind, len(x.Ops))
	}
}

// levelDepth is how deep expressions can nest under one bracket: a
// parameter, an alias, a sort direction, one node for each of the eleven
// operator levels, maxSubscripts subscripts and the operand itself.
// Brackets nest maxDepth deep, which bounds the whole tree.
const (
	levelDepth   = 3 + 11 + maxSubscripts + 1
	maxTreeDepth = levelDepth * (maxDepth + 1)
)

func exprDepth(e *Expr) int {
	d := 0
	if e.X != nil {
		d = exprDepth(e.X)
	}
	for i := range e.Args {
		d = max(d, exprDepth(&e.Args[i]))
	}
	for i := range e.Commands {
		for j := range e.Commands[i].Args {
			d = max(d, exprDepth(&e.Commands[i].Args[j]))
		}
	}
	return d + 1
}

// checkTree holds ParseTree to its contract on one input. The tests and
// the fuzz target share it.
//
//   - ParseTree and Parse accept and reject the same queries, with the
//     same error, and agree on Assumed.
//   - Every metric key, dimension, table, field, bucket and unknown
//     command Parse reports is in the tree: as a node of that kind, or
//     inside the text of an opaque node.
//   - Every node has a known kind, only the fields of that kind, and a
//     span that lies inside its parent's and reads back as the node.
//   - An operator that binds weaker than the one above it stands in
//     brackets, and a run of one level is one node.
//   - The tree nests no deeper than the parser's own limits allow.
//   - The JSON form is the same on a second run, and decodes back to the
//     same tree when the query is valid UTF-8.
func checkTree(t *testing.T, q string) {
	t.Helper()
	tree, err := ParseTree(q)
	res, perr := Parse(q)
	if (err == nil) != (perr == nil) {
		t.Fatalf("%.80q: ParseTree error %v, Parse error %v", q, err, perr)
	}
	if err != nil {
		if err.Error() != perr.Error() {
			t.Fatalf("%.80q: ParseTree says %q, Parse says %q", q, err, perr)
		}
		if tree != nil {
			t.Fatalf("%.80q: a tree came back with an error", q)
		}
		return
	}
	if tree == nil {
		t.Fatalf("%.80q: no tree and no error", q)
	}
	if tree.Assumed != res.Assumed {
		t.Fatalf("%.80q: tree assumed %v, Parse assumed %v", q, tree.Assumed, res.Assumed)
	}

	c := &treeChecker{t: t, q: q}
	for _, m := range []*map[string]bool{&c.fields, &c.keys, &c.objects, &c.strings, &c.unknown, &c.commandNames, &c.words} {
		*m = map[string]bool{}
	}
	c.commands(tree.Commands, 0, len(q))
	for i := range tree.Commands {
		for j := range tree.Commands[i].Args {
			if d := exprDepth(&tree.Commands[i].Args[j]); d > maxTreeDepth {
				t.Fatalf("%.80q: tree is %d deep, over %d", q, d, maxTreeDepth)
			}
		}
	}

	for _, m := range res.Metrics {
		// A key is the argument of an aggregation, or a string compared
		// to metric.key.
		c.covered("metric key", m.Key, c.keys, c.strings)
		for _, name := range m.By {
			c.covered("dimension of "+m.Key, name, c.fields)
		}
		for _, name := range m.Filtered {
			c.covered("filter field of "+m.Key, name, c.fields)
		}
		for _, name := range m.Buckets {
			c.covered("bucket of "+m.Key, name, c.strings)
		}
	}
	for _, tb := range res.Tables {
		if tb.Command == "metrics" && tb.Table == "metrics" {
			c.covered("command", tb.Table, c.commandNames)
		} else {
			// load names its file in a string.
			c.covered("table", tb.Table, c.objects, c.strings)
		}
		for _, name := range tb.Fields {
			c.coveredField(tb.Table, name)
		}
		for _, name := range tb.Buckets {
			c.covered("bucket of "+tb.Table, name, c.strings)
		}
	}
	for _, name := range res.Unknown {
		c.covered("unknown command", name, c.unknown)
	}

	first, err := json.Marshal(tree)
	if err != nil {
		t.Fatalf("%.80q: %v", q, err)
	}
	var back Tree
	if err := json.Unmarshal(first, &back); err != nil {
		t.Fatalf("%.80q: the JSON form does not decode: %v", q, err)
	}
	// JSON can't carry a byte that is not UTF-8: encoding replaces it
	// with U+FFFD. Only a query that is valid UTF-8 comes back whole.
	if utf8.ValidString(q) && !reflect.DeepEqual(&back, tree) {
		t.Fatalf("%.80q: the tree changed in a JSON round trip", q)
	}
	again, _ := ParseTree(q)
	second, _ := json.Marshal(again)
	if !bytes.Equal(first, second) {
		t.Fatalf("%.80q: a second run gave a different tree", q)
	}

	cmds, exprs := 0, 0
	tree.Walk(func(*Command) { cmds++ }, func(*Expr) { exprs++ })
	if cmds != c.cmds || exprs != c.exprs {
		t.Fatalf("%.80q: Walk visited %d commands and %d nodes, the tree has %d and %d", q, cmds, exprs, c.cmds, c.exprs)
	}
}

type treeChecker struct {
	t           *testing.T
	q           string
	cmds, exprs int
	// What the tree names, by the kind of node that names it.
	fields, keys, objects, strings, unknown, commandNames map[string]bool
	// words are the names and strings inside opaque text, and opaque the
	// texts themselves.
	words  map[string]bool
	opaque []string
}

func (c *treeChecker) fail(format string, args ...any) {
	c.t.Helper()
	c.t.Fatalf("%.80q: %s", c.q, fmt.Sprintf(format, args...))
}

// covered: the tree holds name in one of sets, or in opaque text.
func (c *treeChecker) covered(what, name string, sets ...map[string]bool) {
	c.t.Helper()
	if !c.has(name, sets...) {
		c.fail("Parse reports %s %q, the tree does not hold it", what, name)
	}
}

func (c *treeChecker) has(name string, sets ...map[string]bool) bool {
	for _, s := range sets {
		if s[name] {
			return true
		}
	}
	if c.words[name] {
		return true
	}
	// A name that is not one token (a metric key Parse returns as
	// written) is in one opaque node, whole.
	for _, text := range c.opaque {
		if strings.Contains(text, name) {
			return true
		}
	}
	return false
}

// coveredField: Parse reports a field read after a join or lookup twice,
// as written and with the prefix of the joined side removed.
func (c *treeChecker) coveredField(table, name string) {
	c.t.Helper()
	if c.has(name, c.fields) {
		return
	}
	for _, set := range []map[string]bool{c.fields, c.words} {
		for full := range set {
			if len(full) <= len(name) || !strings.HasSuffix(full, name) {
				continue
			}
			prefix := full[:len(full)-len(name)]
			if prefix == "right." || prefix == "lookup." || c.strings[prefix] || c.words[prefix] {
				return
			}
		}
	}
	c.fail("Parse reports field %q of %s, the tree does not hold it", name, table)
}

func (c *treeChecker) commands(cmds []Command, lo, hi int) {
	for i := range cmds {
		cmd := &cmds[i]
		c.cmds++
		if cmd.Pos < lo || cmd.End > hi || cmd.Pos >= cmd.End {
			c.fail("command %q spans %d to %d, outside %d to %d", cmd.Name, cmd.Pos, cmd.End, lo, hi)
		}
		lo = cmd.End
		text := c.q[cmd.Pos:cmd.End]
		n := len(cmd.Name)
		if n == 0 || n > len(text) || !strings.EqualFold(text[:n], cmd.Name) || n < len(text) && isIdentPart(text[n]) {
			c.fail("command %q does not read back from %q", cmd.Name, text)
		}
		known, ok := commands[strings.ToLower(cmd.Name)]
		switch {
		case ok && (cmd.Unknown || known.name != cmd.Name):
			c.fail("command %q: unknown %v, the parser calls it %q", cmd.Name, cmd.Unknown, known.name)
		case !ok && (!cmd.Unknown || text[:n] != cmd.Name):
			c.fail("command %q is not known and reads %q", cmd.Name, text[:n])
		}
		c.commandNames[cmd.Name] = true
		if cmd.Unknown {
			c.unknown[cmd.Name] = true
		}
		c.exprsIn(cmd.Args, cmd.Pos+n, cmd.End)
	}
}

func (c *treeChecker) exprsIn(es []Expr, lo, hi int) {
	for i := range es {
		c.expr(&es[i], lo, hi)
		lo = es[i].End
	}
}

// What each kind may set: n Name, t Text, v Value, o Ops, d Dir, x X,
// a Args, c Commands, r Reason. Upper case: must set.
var kindFields = map[string]string{
	KindField: "N", KindMetricKey: "N", KindDataObject: "N", KindIdentifier: "N", KindVariable: "N",
	KindString: "Tv", KindNumber: "T", KindDuration: "T", KindBoolean: "TV", KindNull: "T",
	KindCall: "Na", KindList: "a", KindGroup: "X", KindIndex: "Xa", KindSubquery: "C",
	KindUnary: "OX", KindBinary: "OA", KindParam: "NX", KindAlias: "NX", KindOrder: "DX",
	KindOpaque: "tR",
}

// level orders the operators from the weakest to the strongest.
func level(op string) int {
	switch op {
	case "or":
		return 0
	case "xor":
		return 1
	case "and":
		return 2
	case "not":
		return 3
	case "in":
		return 4
	case "==", "!=", "<", "<=", ">", ">=":
		return 5
	case "~":
		return 6
	case "+", "-":
		return 7
	case "@":
		return 8
	case "*", "/", "%":
		return 9
	}
	return -1
}

// binds is the level of e as an operand: the level of its operators, and
// above all of them for a node that needs no brackets.
func binds(e *Expr) int {
	switch e.Kind {
	case KindBinary:
		return level(e.Ops[0])
	case KindUnary:
		if e.Ops[0] == "not" {
			return 3
		}
		if e.Ops[0] == "@" {
			return 8
		}
		return 10 // negation
	}
	return 11
}

func (c *treeChecker) expr(e *Expr, lo, hi int) {
	c.exprs++
	if e.Pos < lo || e.End > hi || e.Pos > e.End {
		c.fail("%s node spans %d to %d, outside %d to %d", e.Kind, e.Pos, e.End, lo, hi)
	}
	text := c.q[e.Pos:e.End]
	spec, ok := kindFields[e.Kind]
	if !ok {
		c.fail("unknown kind %q at %d", e.Kind, e.Pos)
	}
	if e.Pos == e.End && (e.Kind != KindOpaque || e.Reason != reasonEmpty) {
		c.fail("%s node at %d is empty", e.Kind, e.Pos)
	}
	for _, f := range []struct {
		code  string
		isSet bool
	}{
		{"n", e.Name != ""}, {"t", e.Text != ""}, {"v", e.Value != ""}, {"o", e.Ops != nil}, {"d", e.Dir != ""},
		{"x", e.X != nil}, {"a", e.Args != nil}, {"c", e.Commands != nil}, {"r", e.Reason != ""},
	} {
		switch {
		case strings.Contains(spec, strings.ToUpper(f.code)):
			if !f.isSet {
				c.fail("%s node %q: field %s is not set", e.Kind, text, f.code)
			}
		case !strings.Contains(spec, f.code) && f.isSet:
			c.fail("%s node %q: field %s is set", e.Kind, text, f.code)
		}
	}

	name := func() {
		if text == e.Name {
			return
		}
		if v, end, ok := quoted(text, 0); text[0] != '`' || !ok || end != len(text) || v != e.Name {
			c.fail("%s node %q has name %q", e.Kind, text, e.Name)
		}
	}
	switch e.Kind {
	case KindField:
		name()
		c.fields[e.Name] = true
	case KindMetricKey:
		name()
		c.keys[e.Name] = true
	case KindDataObject:
		name()
		c.objects[e.Name] = true
	case KindIdentifier:
		if text != e.Name || !isIdentStart(text[0]) {
			c.fail("identifier node %q has name %q", text, e.Name)
		}
	case KindVariable:
		if text != e.Name || text[0] != '$' {
			c.fail("variable node %q has name %q", text, e.Name)
		}
	case KindString:
		value := ""
		if strings.HasPrefix(text, `"""`) && len(text) >= 6 {
			value = text[3 : len(text)-3]
		} else if v, end, ok := quoted(text, 0); ok && end == len(text) && text[0] == '"' {
			value = v
		} else {
			c.fail("string node %q is no string", text)
		}
		if e.Text != text || e.Value != value {
			c.fail("string node %q has text %q and value %q", text, e.Text, e.Value)
		}
		c.strings[e.Value] = true
	case KindNumber:
		if e.Text != text || !isNumber(text) {
			c.fail("number node %q has text %q", text, e.Text)
		}
	case KindDuration:
		if e.Text != text || !isDuration(text) {
			c.fail("duration node %q has text %q", text, e.Text)
		}
	case KindBoolean:
		if e.Text != text || e.Value != strings.ToLower(text) || e.Value != "true" && e.Value != "false" {
			c.fail("boolean node %q has text %q and value %q", text, e.Text, e.Value)
		}
	case KindNull:
		if e.Text != text || strings.ToLower(text) != "null" {
			c.fail("null node %q has text %q", text, e.Text)
		}
	case KindCall:
		n := len(e.Name)
		if !strings.HasPrefix(text, e.Name) || text[len(text)-1] != ')' || !isIdentStart(text[0]) {
			c.fail("call node %q has name %q", text, e.Name)
		}
		c.exprsIn(e.Args, e.Pos+n+1, e.End-1)
	case KindList:
		if text[0] != '{' || text[len(text)-1] != '}' {
			c.fail("list node %q", text)
		}
		c.exprsIn(e.Args, e.Pos+1, e.End-1)
	case KindGroup:
		if text[0] != '(' || text[len(text)-1] != ')' {
			c.fail("group node %q", text)
		}
		c.expr(e.X, e.Pos+1, e.End-1)
	case KindIndex:
		if e.X.Pos != e.Pos || text[len(text)-1] != ']' || binds(e.X) != 11 {
			c.fail("index node %q on a %s node at %d", text, e.X.Kind, e.X.Pos)
		}
		switch e.X.Kind {
		case KindField, KindIdentifier, KindCall, KindGroup, KindList, KindSubquery, KindIndex:
		case KindOpaque:
			// A [...] block that is no pipeline, with a subscript.
			if e.X.Reason != reasonPipeline {
				c.fail("index node %q on an opaque node: %s", text, e.X.Reason)
			}
		default:
			c.fail("index node %q on a %s node", text, e.X.Kind)
		}
		c.expr(e.X, e.Pos, e.End-2)
		c.exprsIn(e.Args, e.X.End+1, e.End-1)
	case KindSubquery:
		if text[0] != '[' || text[len(text)-1] != ']' || len(e.Commands) == 0 {
			c.fail("subquery node %q with %d commands", text, len(e.Commands))
		}
		c.commands(e.Commands, e.Pos+1, e.End-1)
	case KindUnary:
		op := e.Ops[0]
		for _, o := range e.Ops {
			if o != op || op != "-" && op != "not" && op != "@" {
				c.fail("unary node %q has operators %q", text, e.Ops)
			}
		}
		if !strings.EqualFold(text[:len(op)], op) || op == "@" && len(e.Ops) != 1 || e.X.End != e.End {
			c.fail("unary node %q has operators %q", text, e.Ops)
		}
		// not takes anything that binds tighter. Negation and @ take one
		// operand.
		if b := binds(e.X); op == "not" && b <= 3 || op != "not" && b != 11 {
			c.fail("unary node %q holds a %s node without brackets", text, e.X.Kind)
		}
		if op == "@" {
			switch e.X.Kind {
			case KindIdentifier, KindNumber, KindDuration, KindOpaque:
			default:
				c.fail("alignment %q to a %s node", text, e.X.Kind)
			}
		}
		c.expr(e.X, e.Pos+len(op)*len(e.Ops), e.End)
	case KindBinary:
		if len(e.Args) < 2 || len(e.Ops) != len(e.Args)-1 || e.Pos != e.Args[0].Pos || e.End != e.Args[len(e.Args)-1].End {
			c.fail("binary node %q has %d operands and %d operators", text, len(e.Args), len(e.Ops))
		}
		lv := level(e.Ops[0])
		for i, op := range e.Ops {
			if level(op) != lv || lv < 0 || lv == 3 {
				c.fail("binary node %q mixes operators %q", text, e.Ops)
			}
			// The operator stands between its operands in the text.
			between := strings.ToLower(c.q[e.Args[i].End:e.Args[i+1].Pos])
			if !strings.Contains(between, op) {
				c.fail("binary node %q: operator %q is not between operands %d and %d", text, op, i, i+1)
			}
		}
		for i := range e.Args {
			a := &e.Args[i]
			// @h@d is (@h)@d: an alignment with nothing before it can
			// only start a run of alignments.
			lone := lv == 8 && i == 0 && a.Kind == KindUnary && a.Ops[0] == "@"
			if binds(a) <= lv && !lone {
				c.fail("binary node %q of %q holds a %s node of %q without brackets", text, e.Ops[0], a.Kind, a.Ops)
			}
			if lv == 8 && i > 0 {
				switch a.Kind {
				case KindIdentifier, KindNumber, KindDuration, KindOpaque:
				default:
					c.fail("alignment %q to a %s node", text, a.Kind)
				}
			}
		}
		c.exprsIn(e.Args, e.Pos, e.End)
	case KindParam:
		n := len(e.Name)
		if !strings.HasPrefix(text, e.Name) || !isIdentStart(text[0]) || n < len(text) && isIdentPart(text[n]) {
			c.fail("param node %q has name %q", text, e.Name)
		}
		c.expr(e.X, e.Pos+n+1, e.End)
	case KindAlias:
		if !strings.HasPrefix(text, e.Name) && text[0] != '`' {
			c.fail("alias node %q has name %q", text, e.Name)
		}
		c.expr(e.X, e.Pos+1, e.End)
	case KindOrder:
		if e.Dir != "asc" && e.Dir != "desc" || !strings.EqualFold(text[len(text)-len(e.Dir):], e.Dir) || e.X.Pos != e.Pos {
			c.fail("order node %q has direction %q", text, e.Dir)
		}
		c.expr(e.X, e.Pos, e.End-len(e.Dir))
	case KindOpaque:
		if e.Text != text || (e.Reason == reasonEmpty) != (text == "") {
			c.fail("opaque node %q has text %q and reason %q", text, e.Text, e.Reason)
		}
		// The names inside, for the test that nothing Parse reports is
		// lost: lexed with the parser's own lexer.
		c.opaque = append(c.opaque, text)
		toks, _ := lex(text)
		for _, tok := range toks {
			if tok.kind == tIdent || tok.kind == tQuoted || tok.kind == tString {
				c.words[tok.text] = true
			}
		}
	}
	// A parameter, an alias and a sort direction stand at the top of an
	// argument, never inside an expression.
	for _, kid := range e.Args {
		switch {
		case kid.Kind == KindParam && e.Kind != KindCall && e.Kind != KindList,
			(kid.Kind == KindAlias || kid.Kind == KindOrder) && e.Kind == KindBinary:
			c.fail("%s node %q holds a %s node", e.Kind, text, kid.Kind)
		}
	}
	if e.X != nil {
		switch k := e.X.Kind; {
		case k == KindParam,
			k == KindAlias && e.Kind != KindParam,
			k == KindOrder && e.Kind != KindParam && e.Kind != KindAlias:
			c.fail("%s node %q holds a %s node", e.Kind, text, k)
		}
	}
}

// Longer queries, of the shapes the Dynatrace fixtures hold, pass the
// contract check too.
func TestParseTreeOnLongerQueries(t *testing.T) {
	for _, q := range []string{
		`fetch dt.system.events, from: now()-24h | filter event.kind == "BILLING_USAGE_EVENT" | summarize billed = sum(billed_bytes), by: {event.type, usage.event_bucket}`,
		`fetch logs, from: now()-1h, samplingRatio: 100 | fieldsAdd len = stringLength(content) | summarize records = count(), bytes = sum(len), by: {log.source, k8s.namespace.name} | sort bytes desc | limit 1000`,
		`FETCH dt.system.events | FILTER event.kind == "QUERY_EXECUTION_EVENT" AND (status == "SUCCEEDED" OR status == "FAILED") | fields timestamp, query_string, scanned_bytes`,
		`fetch dt.davis.problems | filter not(dt.davis.is_duplicate) | summarize count()`,
		`timeseries ingest_size=sum(dt.sfm.spans.ingest.size), interval:1m, filter:in(licensing_type, "*", "*")| fields res= arrayAvg(ingest_size)`,
		`fetch dt.system.events | join [fetch dt.system.buckets], kind:leftOuter, on: left[usage.event_bucket] == right[name]`,
		`timeseries { fullstack_gib_hours = sum(dt.billing.full_stack_monitoring.usage, default: 0), infra = sum(dt.billing.infrastructure_monitoring.usage, default: 0) }, from: "2026-12-01T00:00:00Z", to: "2026-12-24T00:00:00Z", interval: 15m, union: true | fieldsAdd fullstack_gib = fullstack_gib_hours[] * 4`,
		`fetch dt.system.events | filter bin(usage.start, 1h) == toTimestamp("2026-12-20T10:00:00Z")`,
		`fetch dt.system.events | filter event.kind == "QUERY_EXECUTION_EVENT" | summarize q = count(), by: {query_id} | join [fetch dt.system.events | fields query_id, scanned_bytes], on: {query_id}, kind: leftOuter, prefix: "q." | fields query_id, q, q.scanned_bytes`,
		`fetch logs | lookup [fetch dt.entity.host | fields id, entity.name], sourceField: dt.entity.host, lookupField: id | fields lookup.entity.name, content`,
		`fetch logs | join [fetch spans | join [fetch events], on: {id}, prefix: "e."], on: {trace_id} | fields right.e.kind, right.span_id`,
		`metrics | filter metric.key == "dt.host.cpu.usage" or in(metric.key, "a.b", "c.d")`,
		`fetch logs, bucket: {"default_logs"} | filter matchesValue(dt.system.bucket, "custom_*") | fieldsSnapshot spans`,
	} {
		checkTree(t, q)
	}
}

// goldenInputs are the inputs of the golden file's cases for this
// parser: the corpus of pkg/parse/syntaxtree, the contract a consumer of
// the trees tests against.
func goldenInputs(t testing.TB) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "syntaxtree", "testdata", "golden.json"))
	if err != nil {
		t.Fatal(err)
	}
	var golden struct {
		Cases []struct {
			Language, Input string
		}
	}
	if err := json.Unmarshal(data, &golden); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, c := range golden.Cases {
		if c.Language == "dql" {
			out = append(out, c.Input)
		}
	}
	if len(out) == 0 {
		t.Fatal("the golden file has no dql case")
	}
	return out
}

// Every query of the golden file keeps the tree's contract.
func TestParseTreeOnTheGoldenCorpus(t *testing.T) {
	for _, in := range goldenInputs(t) {
		checkTree(t, in)
	}
}
