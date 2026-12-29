package dtselector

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
// the shape it expects:
//
//	metric[key]:name(args)   a metric key and its chain (~[a b] lists Hyphenated)
//	num(100)                 a number operand
//	group(a, b):name         parentheses, with the chain behind them
//	neg[- -](x)              negation
//	bin[+ -](a, b, c)        one precedence level
//
// and for arguments: "string", #number, dur:5m, id:word, name(args), ?opaque.
func render(t *Tree) string {
	parts := make([]string, len(t.Selectors))
	for i := range t.Selectors {
		parts[i] = renderExpr(&t.Selectors[i])
	}
	return strings.Join(parts, " , ")
}

func renderExpr(e *Expr) string {
	var b strings.Builder
	switch e.Kind {
	case KindMetric:
		b.WriteString("metric[" + strings.Join(e.Keys, " ") + "]")
		if len(e.Hyphenated) > 0 {
			b.WriteString("~[" + strings.Join(e.Hyphenated, " ") + "]")
		}
	case KindNumber:
		b.WriteString("num(" + e.Text + ")")
	case KindGroup, KindBinary:
		name := "group"
		if e.Kind == KindBinary {
			name = "bin[" + strings.Join(e.Ops, " ") + "]"
		}
		args := make([]string, len(e.Args))
		for i := range e.Args {
			args[i] = renderExpr(&e.Args[i])
		}
		b.WriteString(name + "(" + strings.Join(args, ", ") + ")")
	case KindUnary:
		b.WriteString("neg[" + strings.Join(e.Ops, " ") + "](" + renderExpr(e.X) + ")")
	default:
		b.WriteString("BAD KIND " + e.Kind)
	}
	for _, tr := range e.Transforms {
		b.WriteString(":" + tr.Name)
		if len(tr.Args) > 0 {
			b.WriteString("(" + renderArgs(tr.Args) + ")")
		}
	}
	return b.String()
}

func renderArgs(args []Arg) string {
	parts := make([]string, len(args))
	for i, a := range args {
		switch a.Kind {
		case KindString:
			parts[i] = `"` + a.Value + `"`
		case KindNumber:
			parts[i] = "#" + a.Text
		case KindDuration:
			parts[i] = "dur:" + a.Text
		case KindIdentifier:
			parts[i] = "id:" + a.Text
		case KindCall:
			parts[i] = a.Name + "(" + renderArgs(a.Args) + ")"
		case KindOpaque:
			parts[i] = "?" + a.Text
		default:
			parts[i] = "BAD KIND " + a.Kind
		}
	}
	return strings.Join(parts, ", ")
}

// One case per node kind and per shape a consumer translates first.
func TestParseTree(t *testing.T) {
	for _, tc := range []struct {
		name, in, want string
	}{
		// keys
		{"bare key", `builtin:host.cpu.usage`, `metric[builtin:host.cpu.usage]`},
		{"key without a prefix", `tvt.seed.checkout.requests`, `metric[tvt.seed.checkout.requests]`},
		{"quoted key section", `custom."5xx_errors":splitBy():auto`, `metric[custom.5xx_errors]:splitBy:auto`},
		{"key group", `builtin:host.cpu.(idle, user):splitBy()`, `metric[builtin:host.cpu.idle builtin:host.cpu.user]:splitBy`},
		{"hyphenated key", `ext:my-ext.queue_depth.p-99:splitBy()`, `metric[ext:my-ext.queue_depth.p-99]~[ext:my ext.queue_depth.p]:splitBy`},
		{"hyphenated key, a part repeated", `a-b-a`, `metric[a-b-a]~[a b]`},

		// the chain, in source order, with arguments
		{"splitBy unquoted then aggregation", `tvt.seed.checkout.errors:splitBy(region):sum`, `metric[tvt.seed.checkout.errors]:splitBy(id:region):sum`},
		{"splitBy quoted, order and duplicates kept", `m.x:splitBy("b","a", b)`, `metric[m.x]:splitBy("b", "a", id:b)`},
		{"splitBy without parentheses", `m.x:splitBy:avg`, `metric[m.x]:splitBy:avg`},
		{"filter eq", `m.x:filter(eq("dt.entity.host","HOST-1")):avg`, `metric[m.x]:filter(eq("dt.entity.host", "HOST-1")):avg`},
		{"filter ne", `m.x:filter(ne(region,"eu")):splitBy()`, `metric[m.x]:filter(ne(id:region, "eu")):splitBy`},
		{"filter in entitySelector", `m.x:filter(in("dt.entity.host",entitySelector("type(host),tag(prod)")))`, `metric[m.x]:filter(in("dt.entity.host", entitySelector("type(host),tag(prod)")))`},
		{"filter and or not", `m.x:filter(and(or(eq("a","1"),not(eq("b","2"))),existsKey("c")))`, `metric[m.x]:filter(and(or(eq("a", "1"), not(eq("b", "2"))), existsKey("c")))`},
		{"filter with several conditions", `m.x:filter(prefix("c","3"),suffix("d","4"),contains("e","5"),remainder("g"),series(avg,gt(5)))`, `metric[m.x]:filter(prefix("c", "3"), suffix("d", "4"), contains("e", "5"), remainder("g"), series(id:avg, gt(#5)))`},
		{"aggregations", `m.x:avg, m.x:sum, m.x:min, m.x:max, m.x:count, m.x:median, m.x:value, m.x:auto`, `metric[m.x]:avg , metric[m.x]:sum , metric[m.x]:min , metric[m.x]:max , metric[m.x]:count , metric[m.x]:median , metric[m.x]:value , metric[m.x]:auto`},
		{"percentile", `m.x:splitBy():percentile(99.9)`, `metric[m.x]:splitBy:percentile(#99.9)`},
		{"rate", `m.x:splitBy():sum:rate(5m)`, `metric[m.x]:splitBy:sum:rate(dur:5m)`},
		{"rate without an argument", `m.x:rate`, `metric[m.x]:rate`},
		{"other transformations keep their name and arguments", `m.x:sort(value(avg,descending)):limit(10):timeshift(-1d):default(0,always):rollup(avg,15m):fold(max):names:parents:last(avg):lastReal:delta:smooth(skipfirst):setUnit(Byte):toUnit(Byte,MegaByte):merge("a"):histogram`,
			`metric[m.x]:sort(value(id:avg, id:descending)):limit(#10):timeshift(dur:-1d):default(#0, id:always):rollup(id:avg, dur:15m):fold(id:max):names:parents:last(id:avg):lastReal:delta:smooth(id:skipfirst):setUnit(id:Byte):toUnit(id:Byte, id:MegaByte):merge("a"):histogram`},
		{"partition", `m.x:avg:partition("Action duration",value("slow",gt(200)),value("normal",otherwise)):splitBy("Action duration")`, `metric[m.x]:avg:partition("Action duration", value("slow", gt(#200)), value("normal", id:otherwise)):splitBy("Action duration")`},
		{"chain on lines of its own", "builtin:host.cpu.usage\n:filter(\n  eq(\"dt.entity.host\",\"HOST-001\")\n)\n:splitBy()\n:avg", `metric[builtin:host.cpu.usage]:filter(eq("dt.entity.host", "HOST-001")):splitBy:avg`},

		// argument kinds
		{"string with tilde escapes", `m.x:filter(eq("k8s.cluster.name","Server ~"North~" ~~1"))`, `metric[m.x]:filter(eq("k8s.cluster.name", "Server "North" ~1"))`},
		{"empty string", `m.x:filter(eq("a",""))`, `metric[m.x]:filter(eq("a", ""))`},
		{"numbers", `m.x:limit(10):percentile(99.9):default(-5):default(.5):default(1e3):default(+2)`, `metric[m.x]:limit(#10):percentile(#99.9):default(#-5):default(#.5):default(#1e3):default(#+2)`},
		{"durations", `m.x:rate(1s):rate(5m):rate(1h):rate(1d):rate(1w):rate(1M):rate(1y):timeshift(-30m)`, `metric[m.x]:rate(dur:1s):rate(dur:5m):rate(dur:1h):rate(dur:1d):rate(dur:1w):rate(dur:1M):rate(dur:1y):timeshift(dur:-30m)`},
		{"identifiers", `m.x:splitBy(dt.entity.host,k8s_pod-name):sort(value(avg,descending))`, `metric[m.x]:splitBy(id:dt.entity.host, id:k8s_pod-name):sort(value(id:avg, id:descending))`},
		{"what is no number, duration or identifier is opaque", `m.x:limit(1x):rate(5q):default(1e):splitBy(%%,5.m,-)`, `metric[m.x]:limit(?1x):rate(?5q):default(?1e):splitBy(?%%, ?5.m, ?-)`},

		// expressions
		{"number operands", `a.b * 100 + 0.5 - .5 / 1.5e3`, `bin[+ -](bin[*](metric[a.b], num(100)), num(0.5), bin[/](num(.5), num(1.5e3)))`},
		{"negation", `-a.b`, `neg[-](metric[a.b])`},
		{"negation twice, of a number and of a parenthesis", `--a.b * -2 + -(c.d)`, `bin[+](bin[*](neg[- -](metric[a.b]), neg[-](num(2))), neg[-](group(metric[c.d])))`},
		{"multiplication binds tighter than addition", `a + b * c - d / e`, `bin[+ -](metric[a], bin[*](metric[b], metric[c]), bin[/](metric[d], metric[e]))`},
		{"one level is one flat node", `a - b + c - d`, `bin[- + -](metric[a], metric[b], metric[c], metric[d])`},
		{"parentheses", `(a + b) * c`, `bin[*](group(bin[+](metric[a], metric[b])), metric[c])`},
		{"chain on a parenthesis", `(a.b + c.d:splitBy("x")):splitBy("y"):sort(value(auto,descending))`, `group(bin[+](metric[a.b], metric[c.d]:splitBy("x"))):splitBy("y"):sort(value(id:auto, id:descending))`},
		{"list in parentheses", `(a.b, c.d):splitBy("x")`, `group(metric[a.b], metric[c.d]):splitBy("x")`},
		{"comma-separated selectors", "a.b:avg,\n c.d:splitBy() + 1", `metric[a.b]:avg , bin[+](metric[c.d]:splitBy, num(1))`},
		{"lab: SLO ratio", `100*(tvt.seed.checkout.requests:splitBy():sum-tvt.seed.checkout.errors:splitBy():sum)/(tvt.seed.checkout.requests:splitBy():sum)`,
			`bin[* /](num(100), group(bin[-](metric[tvt.seed.checkout.requests]:splitBy:sum, metric[tvt.seed.checkout.errors]:splitBy:sum)), group(metric[tvt.seed.checkout.requests]:splitBy:sum))`},
		{"classic SLO form", `((builtin:service.errors.server.successCount:splitBy())/(builtin:service.requestCount.server:splitBy()))*(100)`,
			`bin[*](group(bin[/](group(metric[builtin:service.errors.server.successCount]:splitBy), group(metric[builtin:service.requestCount.server]:splitBy))), group(num(100)))`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree, err := ParseTree(tc.in)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got := render(tree); got != tc.want {
				t.Errorf("selector: %s\n got: %s\nwant: %s", tc.in, got, tc.want)
			}
			checkTree(t, tc.in)
		})
	}
}

// The JSON form, field for field, on one small selector.
func TestParseTreeJSON(t *testing.T) {
	tree, err := ParseTree(`-a.b:filter(eq(k,"v")):rate(5m) / 2`)
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(tree)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"selectors":[{"kind":"binary","pos":0,"end":35,"ops":["/"],"args":[` +
		`{"kind":"unary","pos":0,"end":31,"ops":["-"],"x":` +
		`{"kind":"metric","pos":1,"end":31,"keys":["a.b"],"transforms":[` +
		`{"name":"filter","pos":4,"end":22,"args":[{"kind":"call","pos":12,"end":21,"name":"eq","args":[` +
		`{"kind":"identifier","pos":15,"end":16,"text":"k"},` +
		`{"kind":"string","pos":17,"end":20,"text":"\"v\"","value":"v"}]}]},` +
		`{"name":"rate","pos":22,"end":31,"args":[{"kind":"duration","pos":28,"end":30,"text":"5m"}]}]}},` +
		`{"kind":"number","pos":34,"end":35,"text":"2"}]}]}`
	if string(got) != want {
		t.Errorf("JSON form changed:\n got: %s\nwant: %s", got, want)
	}
}

// What Parse rejects, ParseTree rejects with the same words and no tree.
func TestParseTreeRejectsWhatParseRejects(t *testing.T) {
	for _, in := range []string{
		`(a.b:splitBy() + c.d:splitBy()`,
		`a.b:splitBy()) / c.d`,
		`builtin:host.cpu.usage:filter(eq("a","b") + other.metric`,
		`a.b:splitBy("region`,
		`a.b:explode(3):splitBy(), c.d`,
		`a.b:filter(regex("x","y")):splitBy()`,
		`a.b:filter(in("x","y")):splitBy()`,
		`myprefix:some.metric:splitBy()`,
		`a.b c.d`,
		`a.b:splitBy() +`,
		`a.b,`,
		`() + a.b`,
		`a.b.:avg`,
		`custom.x + 5xx.errors`,
		`sum by (job) (rate(http_requests_total[5m]))`,
		`100`,
		``,
		" \n\t",
		`-`,
		strings.Repeat("(", maxDepth+1) + "a.b" + strings.Repeat(")", maxDepth+1),
		"a.b:filter(" + strings.Repeat("not(", maxDepth) + `eq("x","y")` + strings.Repeat(")", maxDepth) + ")",
		strings.Repeat(`a.b + `, maxSelectorBytes/6+1) + `a.b`,
	} {
		tree, err := ParseTree(in)
		_, perr := Parse(in)
		if err == nil || perr == nil {
			t.Errorf("%.40q: ParseTree error %v, Parse error %v, want both", in, err, perr)
			continue
		}
		if err.Error() != perr.Error() {
			t.Errorf("%.40q: ParseTree says %q, Parse says %q", in, err, perr)
		}
		if tree != nil {
			t.Errorf("%.40q: a tree came back with the error", in)
		}
	}
}

// A long expression is flat, deep parentheses nest exactly as written,
// and neither is a problem to encode.
func TestParseTreeBounds(t *testing.T) {
	long := "a.b" + strings.Repeat(" + a.b:splitBy()", 20000)
	tree, err := ParseTree(long)
	if err != nil {
		t.Fatal(err)
	}
	if len(tree.Selectors) != 1 || tree.Selectors[0].Kind != KindBinary || len(tree.Selectors[0].Args) != 20001 {
		t.Errorf("long sum: want one flat node of 20001 operands, got kind %q with %d", tree.Selectors[0].Kind, len(tree.Selectors[0].Args))
	}
	if d := exprDepth(&tree.Selectors[0]); d != 2 {
		t.Errorf("long sum: depth %d, want 2", d)
	}
	checkTree(t, long)

	deep := strings.Repeat("(", maxDepth) + "a.b" + strings.Repeat(")", maxDepth)
	tree, err = ParseTree(deep)
	if err != nil {
		t.Fatal(err)
	}
	if d := exprDepth(&tree.Selectors[0]); d != maxDepth+1 {
		t.Errorf("deep parentheses: depth %d, want %d", d, maxDepth+1)
	}
	checkTree(t, deep)

	// Every level of every kind at once: the deepest tree there is.
	worst := strings.Repeat("1+1*-(", maxDepth) + "1+1*-a.b" + strings.Repeat(")", maxDepth)
	tree, err = ParseTree(worst)
	if err != nil {
		t.Fatal(err)
	}
	if d := exprDepth(&tree.Selectors[0]); d != maxTreeDepth {
		t.Errorf("worst case: depth %d, want maxTreeDepth %d", d, maxTreeDepth)
	}
	checkTree(t, worst)

	// Arguments nested to the limit: filter( opens the first list and eq(
	// the last one the parser allows.
	nested := "a.b:filter(" + strings.Repeat("not(", maxDepth-2) + `eq("x","y")` + strings.Repeat(")", maxDepth-2) + ")"
	tree, err = ParseTree(nested)
	if err != nil {
		t.Fatal(err)
	}
	if d := argDepth(&tree.Selectors[0].Transforms[0].Args[0]); d != maxDepth {
		t.Errorf("nested arguments: depth %d, want %d", d, maxDepth)
	}
	checkTree(t, nested)

	// A million minus signs before a key parse: one node, a long Ops.
	signs := strings.Repeat("-", maxSelectorBytes-8) + "a.b"
	tree, err = ParseTree(signs)
	if err != nil {
		t.Fatal(err)
	}
	if e := tree.Selectors[0]; e.Kind != KindUnary || len(e.Ops) != maxSelectorBytes-8 || e.X.Kind != KindMetric {
		t.Errorf("minus signs: kind %q with %d ops", e.Kind, len(e.Ops))
	}
}

// maxTreeDepth is how deep an Expr tree can nest: a + run, a * run and a
// negation above each of the maxDepth parentheses, and the same again
// above the key inside the last one.
const maxTreeDepth = 4 * (maxDepth + 1)

func exprDepth(e *Expr) int {
	d := 0
	if e.X != nil {
		d = exprDepth(e.X)
	}
	for i := range e.Args {
		d = max(d, exprDepth(&e.Args[i]))
	}
	return d + 1
}

func argDepth(a *Arg) int {
	d := 0
	for i := range a.Args {
		d = max(d, argDepth(&a.Args[i]))
	}
	return d + 1
}

// checkTree holds ParseTree to its contract on one input. The tests and
// the fuzz target share it.
//
//   - ParseTree and Parse accept and reject the same selectors, with the
//     same error.
//   - Every key and dimension Parse reports is in the tree.
//   - Every node has a known kind, the fields of that kind, and a span
//     that lies inside its parent's and reads back as the node.
//   - The tree nests no deeper than the parser's own limits allow.
//   - The JSON form is the same on a second run, and decodes back to the
//     same tree when the selector is valid UTF-8.
func checkTree(t *testing.T, sel string) {
	t.Helper()
	tree, err := ParseTree(sel)
	res, perr := Parse(sel)
	if (err == nil) != (perr == nil) {
		t.Fatalf("%.80q: ParseTree error %v, Parse error %v", sel, err, perr)
	}
	if err != nil {
		if err.Error() != perr.Error() {
			t.Fatalf("%.80q: ParseTree says %q, Parse says %q", sel, err, perr)
		}
		if tree != nil {
			t.Fatalf("%.80q: a tree came back with an error", sel)
		}
		return
	}
	if tree == nil || len(tree.Selectors) == 0 {
		t.Fatalf("%.80q: parsed with no selector in the tree", sel)
	}

	c := &treeChecker{t: t, sel: sel, keys: map[string]bool{}, names: map[string]bool{}}
	prev := 0
	for i := range tree.Selectors {
		e := &tree.Selectors[i]
		if e.Pos < prev {
			t.Fatalf("%.80q: selector %d starts at %d, before the end of the one before it", sel, i, e.Pos)
		}
		prev = e.End
		c.expr(e, 0, len(sel))
		if d := exprDepth(e); d > maxTreeDepth {
			t.Fatalf("%.80q: tree is %d deep, over %d", sel, d, maxTreeDepth)
		}
	}

	for _, m := range res.Metrics {
		if !c.keys[m.Key] {
			t.Fatalf("%.80q: Parse reports key %q, the tree does not hold it", sel, m.Key)
		}
		for _, list := range [][]string{m.Filtered, m.SplitBy, m.Merged, m.Created, m.EntitySelectors} {
			for _, name := range list {
				if !c.names[name] {
					t.Fatalf("%.80q: Parse reports %q for key %q, the tree has no argument with that text", sel, name, m.Key)
				}
			}
		}
	}

	first, err := json.Marshal(tree)
	if err != nil {
		t.Fatalf("%.80q: %v", sel, err)
	}
	var back Tree
	if err := json.Unmarshal(first, &back); err != nil {
		t.Fatalf("%.80q: the JSON form does not decode: %v", sel, err)
	}
	// JSON can't carry a byte that is not UTF-8: encoding replaces it
	// with U+FFFD. Only a selector that is valid UTF-8 comes back whole.
	if utf8.ValidString(sel) && !reflect.DeepEqual(&back, tree) {
		t.Fatalf("%.80q: the tree changed in a JSON round trip", sel)
	}
	again, _ := ParseTree(sel)
	second, _ := json.Marshal(again)
	if !bytes.Equal(first, second) {
		t.Fatalf("%.80q: a second run gave a different tree", sel)
	}

	visited := 0
	tree.Walk(func(*Expr) { visited++ })
	if visited != c.exprs {
		t.Fatalf("%.80q: Walk visited %d nodes, the tree has %d", sel, visited, c.exprs)
	}
}

type treeChecker struct {
	t     *testing.T
	sel   string
	exprs int
	// keys are the metric keys in the tree, Hyphenated parts included.
	// names are the texts and string values of every argument.
	keys, names map[string]bool
}

func (c *treeChecker) fail(format string, args ...any) {
	c.t.Helper()
	c.t.Fatalf("%.80q: %s", c.sel, fmt.Sprintf(format, args...))
}

func (c *treeChecker) expr(e *Expr, lo, hi int) {
	c.exprs++
	if e.Pos < lo || e.End > hi || e.Pos >= e.End {
		c.fail("%s node spans %d to %d, outside %d to %d", e.Kind, e.Pos, e.End, lo, hi)
	}
	text := c.sel[e.Pos:e.End]
	unset := func(what string, isSet bool) {
		if isSet {
			c.fail("%s node %q has %s set", e.Kind, text, what)
		}
	}
	if e.Kind != KindMetric {
		unset("Keys", e.Keys != nil)
		unset("Hyphenated", e.Hyphenated != nil)
	}
	if e.Kind != KindMetric && e.Kind != KindGroup {
		unset("Transforms", e.Transforms != nil)
	}
	if e.Kind != KindNumber {
		unset("Text", e.Text != "")
	}
	if e.Kind != KindUnary && e.Kind != KindBinary {
		unset("Ops", e.Ops != nil)
	}
	if e.Kind != KindUnary {
		unset("X", e.X != nil)
	}
	if e.Kind != KindBinary && e.Kind != KindGroup {
		unset("Args", e.Args != nil)
	}

	switch e.Kind {
	case KindMetric:
		if len(e.Keys) == 0 {
			c.fail("metric node %q has no key", text)
		}
		for _, k := range e.Keys {
			if k == "" {
				c.fail("metric node %q has an empty key", text)
			}
			c.keys[k] = true
		}
		for _, part := range e.Hyphenated {
			if !strings.Contains(text, part) {
				c.fail("hyphenated part %q is not in %q", part, text)
			}
			c.keys[part] = true
		}
	case KindNumber:
		if e.Text != text || !isDigit(text[len(text)-1]) && text[len(text)-1] != '.' {
			c.fail("number node has text %q, the selector has %q", e.Text, text)
		}
	case KindGroup:
		if text[0] != '(' || len(e.Args) == 0 {
			c.fail("group node %q: want a parenthesis with something in it", text)
		}
	case KindUnary:
		if len(e.Ops) == 0 || e.X == nil || text[0] != '-' {
			c.fail("unary node %q has %d ops", text, len(e.Ops))
		}
		for _, op := range e.Ops {
			if op != "-" {
				c.fail("unary node %q has operator %q", text, op)
			}
		}
		if e.X.Kind == KindUnary || e.X.Kind == KindBinary {
			c.fail("unary node %q holds a %s node directly", text, e.X.Kind)
		}
		c.expr(e.X, e.Pos+len(e.Ops), e.End)
	case KindBinary:
		if len(e.Args) < 2 || len(e.Ops) != len(e.Args)-1 {
			c.fail("binary node %q has %d operands and %d operators", text, len(e.Args), len(e.Ops))
		}
		level := strings.ContainsAny(e.Ops[0], "*/")
		for i, op := range e.Ops {
			if len(op) != 1 || !strings.Contains("+-*/", op) || strings.ContainsAny(op, "*/") != level {
				c.fail("binary node %q mixes operators %q", text, e.Ops)
			}
			// The operator stands between its operands in the text.
			if between := c.sel[e.Args[i].End:e.Args[i+1].Pos]; !strings.Contains(between, op) {
				c.fail("binary node %q: operator %q is not between operands %d and %d", text, op, i, i+1)
			}
		}
		// A + run holds * runs and operands, a * run holds operands only.
		for i := range e.Args {
			if e.Args[i].Kind == KindBinary && (level || strings.ContainsAny(e.Args[i].Ops[0], "*/") == level) {
				c.fail("binary node %q nests a node of its own level or a weaker one", text)
			}
		}
	default:
		c.fail("unknown kind %q", e.Kind)
	}

	inner, end := e.Pos, e.End
	if len(e.Transforms) > 0 {
		end = e.Transforms[0].Pos
	}
	for i := range e.Args {
		a := &e.Args[i]
		if a.Pos < inner {
			c.fail("%s node %q: operand %d overlaps the one before it", e.Kind, text, i)
		}
		c.expr(a, inner, end)
		inner = a.End
	}
	at := end
	for _, tr := range e.Transforms {
		if tr.Pos < at || tr.End > e.End || c.sel[tr.Pos] != ':' || !transformations[tr.Name] {
			c.fail("transformation %q spans %d to %d in %q", tr.Name, tr.Pos, tr.End, text)
		}
		if !strings.HasPrefix(strings.TrimLeft(c.sel[tr.Pos+1:tr.End], " \t\r\n"), tr.Name) {
			c.fail("transformation %q does not read back from %q", tr.Name, c.sel[tr.Pos:tr.End])
		}
		at = tr.End
		c.args(tr.Args, tr.Pos, tr.End)
		for i := range tr.Args {
			if d := argDepth(&tr.Args[i]); d > maxDepth {
				c.fail("arguments of %q nest %d deep, over %d", tr.Name, d, maxDepth)
			}
		}
	}
	if len(e.Transforms) > 0 && at != e.End {
		c.fail("%s node %q ends at %d, its chain at %d", e.Kind, text, e.End, at)
	}
}

func (c *treeChecker) args(args []Arg, lo, hi int) {
	for i := range args {
		a := &args[i]
		if a.Pos < lo || a.End > hi || a.Pos >= a.End {
			c.fail("%s argument spans %d to %d, outside %d to %d", a.Kind, a.Pos, a.End, lo, hi)
		}
		lo = a.End
		text := c.sel[a.Pos:a.End]
		switch a.Kind {
		case KindString:
			if a.Text != text || text[0] != '"' || text[len(text)-1] != '"' || a.Value != unescape(text[1:len(text)-1]) {
				c.fail("string argument %q has text %q and value %q", text, a.Text, a.Value)
			}
			c.names[a.Value] = true
		case KindNumber, KindDuration, KindIdentifier, KindOpaque:
			if a.Text != text || a.Value != "" || wordKind(text) != a.Kind {
				c.fail("%s argument %q has text %q", a.Kind, text, a.Text)
			}
			c.names[a.Text] = true
		case KindCall:
			if a.Name == "" || !strings.HasPrefix(text, a.Name+"(") || text[len(text)-1] != ')' || a.Text != "" || a.Value != "" {
				c.fail("call argument %q has name %q", text, a.Name)
			}
			c.args(a.Args, a.Pos+len(a.Name), a.End)
		default:
			c.fail("unknown argument kind %q", a.Kind)
		}
		if a.Kind != KindCall && (a.Name != "" || a.Args != nil) {
			c.fail("%s argument %q has call fields set", a.Kind, text)
		}
	}
}

// The selectors of TestParse all pass the contract check too.
func TestParseTreeOnTheParseCorpus(t *testing.T) {
	for _, sel := range []string{
		`func:slo.name, calc:service.x:avg, ext:cloud.aws.ec2_cpu`,
		`tvt.seed.classic_only.queue_depth:splitBy(region):avg`,
		`builtin:host.cpu.usage:filter(and(eq("dt.entity.host","HOST-1"),in("dt.entity.host",entitySelector("type(host),tag(prod)")))):splitBy("dt.entity.host"):avg:sort(value(avg,descending)):limit(10)`,
		`m.x:filter(eq(a,"1"),ne("b","2"),prefix("c","3"),suffix("d","4"),contains("e","5"),existsKey("f"),remainder("g"),series(avg,gt(5)),or(eq("h","6"),not(eq("i","7")))):splitBy()`,
		`m.x:filter(or(eq("k8s.cluster.name","Server ~"North~""),in("dt.entity.host",entitySelector("type(~"HOST~"),tag(~"easy~~Travel~")")))):splitBy()`,
		`m.x:count:merge("dt.entity.geolocation")`,
		`m.x:names:parents:splitBy("a"):sort(dimension("a",ascending,natural),value(percentile(90),descending))`,
		`m.x:partition("tier",dimension("gold",or(prefix("plan","g"),eq(region,"eu"))),dimension("rest",otherwise),otherwise("none")):splitBy(tier)`,
		"builtin:host.cpu.user:sort(value(max,descending)):limit(10),\n builtin:host.cpu.idle:splitBy()",
		`m.x:splitBy("a"), m.x:filter(eq("b","1")):splitBy("c")`,
		`-(a.b:splitBy():sum - 1.5e3) / .5 * 100 + c.d:splitBy()`,
		"(\n  builtin:host.cpu.usage:filter(eq(\"dt.entity.host\",\"HOST-001\")):splitBy()\n  +\n  builtin:host.cpu.usage:filter(eq(\"dt.entity.host\",\"HOST-002\")):splitBy()\n)\n/2",
		"(\n builtin:host.cpu.usage\n +\n builtin:host.cpu.idle\n)\n:sort(value(auto,descending))\n:limit(10)",
		`(a.b):filter(eq("x","1")):splitBy("y")`,
		`(a.b * 100):splitBy()`,
		"(\nbuiltin:tech.jvm.memory.gc.collectionTime\n/\nbuiltin:tech.jvm.memory.pool.collectionCount:splitBy(\"dt.entity.process_group_instance\")\n):sort(value(max,descending))",
		`a.b : splitBy( "x" , y ) : avg`,
	} {
		checkTree(t, sel)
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
		if c.Language == "dtselector" {
			out = append(out, c.Input)
		}
	}
	if len(out) == 0 {
		t.Fatal("the golden file has no dtselector case")
	}
	return out
}

// Every selector of the golden file keeps the tree's contract.
func TestParseTreeOnTheGoldenCorpus(t *testing.T) {
	for _, in := range goldenInputs(t) {
		checkTree(t, in)
	}
}
