package syntaxtree

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/opsmastery/tvt/pkg/parse/dql"
	"github.com/opsmastery/tvt/pkg/parse/dtselector"
)

// go test ./pkg/parse/syntaxtree -update rewrites the trees and errors of
// testdata/golden.json from what the parsers return now. To add a case,
// add its name, language, origin and input to the file, then run it.
var update = flag.Bool("update", false, "rewrite testdata/golden.json from the parsers")

const goldenPath = "testdata/golden.json"

// repoRoot is the root of the tvt repository, which origins are relative
// to.
var repoRoot = filepath.Join("..", "..", "..")

// encode writes a golden file in its one form: what encoding/json makes
// of it, without HTML escaping (so > and & read as themselves), laid out
// one node to a line.
func encode(t *testing.T, g *Golden) []byte {
	t.Helper()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(g); err != nil {
		t.Fatal(err)
	}
	return layout(bytes.TrimSpace(buf.Bytes()), 3)
}

func load(t *testing.T) (*Golden, []byte) {
	t.Helper()
	data, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatal(err)
	}
	if *update {
		// The trees in the file may be stale or missing: read the inputs
		// only, and write the file again before anything is checked.
		g, err := unmarshal(data)
		if err != nil {
			t.Fatal(err)
		}
		for i, c := range g.Cases {
			if g.Cases[i], err = c.Regenerate(); err != nil {
				t.Fatal(err)
			}
		}
		data = encode(t, g)
		if err := os.WriteFile(goldenPath, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	g, err := Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	return g, data
}

// The contract test: the parsers return, for every input of the golden
// file, the tree or the error the file holds, and the file is in its one
// form, byte for byte.
func TestGolden(t *testing.T) {
	g, data := load(t)
	if g.Format != Format {
		t.Fatalf("format %q, want %q", g.Format, Format)
	}
	if err := g.Verify(); err != nil {
		t.Fatalf("%v\nIf the change is meant, run: go test ./pkg/parse/syntaxtree -update", err)
	}
	if !bytes.Equal(encode(t, g), data) {
		t.Errorf("%s is not as this test writes it. Run: go test ./pkg/parse/syntaxtree -update", goldenPath)
	}
	// The layout is white space only: compacted, the file is what
	// encoding/json writes.
	var compact, plain bytes.Buffer
	enc := json.NewEncoder(&plain)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(g); err != nil {
		t.Fatal(err)
	}
	if err := json.Compact(&compact, data); err != nil || !bytes.Equal(compact.Bytes(), bytes.TrimSpace(plain.Bytes())) {
		t.Errorf("%s, compacted, is not the JSON encoding of its content (%v)", goldenPath, err)
	}
}

// An origin is the word synthetic, or a file in this repository that
// holds the input: a Dynatrace fixture, where the input is one of the
// file's JSON strings, or a parser test, where it is in the source.
func TestOrigins(t *testing.T) {
	g, _ := load(t)
	fixtures := map[string]map[string]bool{}
	sources := map[string]string{}
	for _, c := range g.Cases {
		switch {
		case c.Origin == Synthetic:
		case strings.HasPrefix(c.Origin, "testdata/dynatrace/") && strings.HasSuffix(c.Origin, ".json"):
			if fixtures[c.Origin] == nil {
				data, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(c.Origin)))
				if err != nil {
					t.Fatalf("%s: %v", c.Name, err)
				}
				var doc any
				if err := json.Unmarshal(data, &doc); err != nil {
					t.Fatalf("%s: %s: %v", c.Name, c.Origin, err)
				}
				fixtures[c.Origin] = map[string]bool{}
				collectStrings(doc, fixtures[c.Origin])
			}
			if !fixtures[c.Origin][c.Input] {
				t.Errorf("%s: no string in %s is this input", c.Name, c.Origin)
			}
		case strings.HasPrefix(c.Origin, "pkg/parse/") && strings.HasSuffix(c.Origin, "_test.go"):
			if _, ok := sources[c.Origin]; !ok {
				data, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(c.Origin)))
				if err != nil {
					t.Fatalf("%s: %v", c.Name, err)
				}
				sources[c.Origin] = string(data)
			}
			// The parser tests write their inputs in raw strings.
			if !strings.Contains(sources[c.Origin], "`"+c.Input+"`") {
				t.Errorf("%s: %s does not hold this input", c.Name, c.Origin)
			}
		default:
			t.Errorf("%s: origin %q is not %q, a Dynatrace fixture or a parser test", c.Name, c.Origin, Synthetic)
		}
	}
}

func collectStrings(v any, into map[string]bool) {
	switch v := v.(type) {
	case string:
		into[v] = true
	case []any:
		for _, x := range v {
			collectStrings(x, into)
		}
	case map[string]any:
		for _, x := range v {
			collectStrings(x, into)
		}
	}
}

// The corpus covers what a reader of the trees has to handle. A case
// removed from the file, or a shape no case shows any more, fails here.
func TestCorpusCoverage(t *testing.T) {
	g, _ := load(t)
	names := map[string]bool{}
	for _, c := range g.Cases {
		names[c.Name] = true
	}
	for _, name := range []string{
		// The seeded lab tenant: detector, SLO, dashboard tiles, notebook.
		"dql-seed-detector", "dql-seed-slo", "dql-seed-dashboard-tile-requests", "dql-seed-dashboard-tile-cart-value",
		"dql-seed-notebook-latency", "selector-seed-splitby-sum", "selector-seed-classic-only", "selector-seed-slo-ratio",
		// The DQL shapes a translation handles first.
		"dql-timeseries-sum", "dql-timeseries-avg", "dql-timeseries-min", "dql-timeseries-max", "dql-timeseries-count",
		"dql-timeseries-by", "dql-timeseries-filter-equality", "dql-timeseries-interval-from", "dql-timeseries-ratio",
		"dql-logs-filter-equality", "dql-logs-filter-contains", "dql-logs-filter-matches-phrase",
		// Commands it refuses by name.
		"dql-fieldsadd-array-arithmetic", "dql-join-on-list", "dql-lookup", "dql-parse", "dql-summarize", "dql-sort-limit",
		"dql-unknown-command",
		// One case for each thing the DQL parser accepts and does not
		// understand, or reads on a guess.
		"dql-opaque-empty-argument", "dql-opaque-missing-operand", "dql-opaque-missing-operator", "dql-opaque-number",
		"dql-opaque-bare-word-parameter", "dql-opaque-metric-key-variable", "dql-opaque-metric-key-expression",
		"dql-opaque-data-object-variable", "dql-opaque-data-object-trailing", "dql-opaque-not-a-pipeline",
		"dql-opaque-subscript", "dql-opaque-too-many-subscripts", "dql-opaque-keyword-operand", "dql-opaque-timeseries-item",
		"dql-assumed-aggregation-not-listed", "dql-assumed-parameter-as-key", "dql-assumed-load-unquoted", "dql-no-data-source",
		// The selector shapes: key, chain, arguments, expressions.
		"selector-key", "selector-splitby", "selector-filter-eq", "selector-filter-ne", "selector-filter-in-entity-selector",
		"selector-filter-and-or-not", "selector-aggregation-avg", "selector-aggregation-sum", "selector-aggregation-min",
		"selector-aggregation-max", "selector-aggregation-count", "selector-aggregation-percentile", "selector-rate",
		"selector-other-transformations", "selector-opaque-argument", "selector-arithmetic-precedence",
		// What each parser rejects.
		"dql-error-unterminated-string", "dql-error-unbalanced-bracket", "dql-error-empty-command",
		"dql-error-missing-data-object", "dql-error-join-without-subquery",
		"selector-error-unknown-transformation", "selector-error-unknown-filter-condition",
		"selector-error-unbalanced-parenthesis", "selector-error-unterminated-string",
	} {
		if !names[name] {
			t.Errorf("case %s is gone from the corpus", name)
		}
	}

	// Every node kind, every DQL command and every selector transformation
	// shows up in at least one tree.
	dqlKinds, reasons, cmds := map[string]bool{}, map[string]bool{}, map[string]bool{}
	selKinds, transforms := map[string]bool{}, map[string]bool{}
	for _, c := range g.Cases {
		c.DQL.Walk(
			func(cmd *dql.Command) { cmds[cmd.Name] = true },
			func(e *dql.Expr) {
				dqlKinds[e.Kind] = true
				if e.Kind == dql.KindOpaque {
					reasons[e.Reason] = true
				}
			})
		c.Selector.Walk(func(e *dtselector.Expr) {
			selKinds[e.Kind] = true
			for _, tr := range e.Transforms {
				transforms[tr.Name] = true
				walkArgs(tr.Args, func(a *dtselector.Arg) { selKinds["arg:"+a.Kind] = true })
			}
		})
	}
	missing := func(what string, have map[string]bool, want ...string) {
		t.Helper()
		for _, w := range want {
			if !have[w] {
				t.Errorf("no case in the corpus has the %s %q", what, w)
			}
		}
	}
	missing("DQL kind", dqlKinds,
		dql.KindField, dql.KindMetricKey, dql.KindDataObject, dql.KindIdentifier, dql.KindVariable,
		dql.KindString, dql.KindNumber, dql.KindDuration, dql.KindBoolean, dql.KindNull,
		dql.KindCall, dql.KindList, dql.KindGroup, dql.KindIndex, dql.KindSubquery,
		dql.KindUnary, dql.KindBinary, dql.KindParam, dql.KindAlias, dql.KindOrder, dql.KindOpaque)
	if len(reasons) < 7 {
		t.Errorf("the corpus shows %d reasons for an opaque DQL node, the parser has 7: %v", len(reasons), keys(reasons))
	}
	missing("DQL command", cmds,
		"append", "data", "dedup", "describe", "expand", "fetch", "fields", "fieldsAdd", "fieldsFlatten", "fieldsKeep",
		"fieldsMove", "fieldsRemove", "fieldsRename", "fieldsSnapshot", "fieldsSummary", "filter", "filterOut", "join",
		"joinNested", "limit", "load", "lookup", "makeTimeseries", "metrics", "parse", "search", "sort", "summarize",
		"timeseries")
	missing("selector kind", selKinds,
		dtselector.KindMetric, dtselector.KindGroup, dtselector.KindUnary, dtselector.KindBinary, dtselector.KindNumber,
		"arg:"+dtselector.KindString, "arg:"+dtselector.KindNumber, "arg:"+dtselector.KindDuration,
		"arg:"+dtselector.KindIdentifier, "arg:"+dtselector.KindCall, "arg:"+dtselector.KindOpaque)
	missing("selector transformation", transforms,
		"auto", "avg", "count", "max", "median", "min", "percentile", "sum", "value", "histogram",
		"splitBy", "merge", "filter", "names", "parents", "partition", "sort", "limit",
		"default", "delta", "fold", "last", "lastReal", "rate", "rollup", "smooth", "timeshift", "setUnit", "toUnit")

	for _, lang := range []string{DQL, Selector} {
		fromFiles, synthetic, rejected := 0, 0, 0
		for _, c := range g.Cases {
			if c.Language != lang {
				continue
			}
			switch {
			case c.Error != "":
				rejected++
			case c.Origin == Synthetic:
				synthetic++
			default:
				fromFiles++
			}
		}
		if fromFiles == 0 || synthetic == 0 || rejected == 0 {
			t.Errorf("%s: %d cases from files, %d synthetic, %d rejected: want some of each", lang, fromFiles, synthetic, rejected)
		}
	}
}

func keys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func walkArgs(args []dtselector.Arg, visit func(*dtselector.Arg)) {
	for i := range args {
		visit(&args[i])
		walkArgs(args[i].Args, visit)
	}
}

// Nothing Parse reports is missing from the tree: for every case the
// parsers accept, each metric key, dimension, table and field Parse
// returns is a node of that kind in the tree. Where the tree holds an
// opaque node, a name may be inside its text instead.
func TestParseNamesAreInTheTree(t *testing.T) {
	g, _ := load(t)
	for _, c := range g.Cases {
		switch {
		case c.DQL != nil:
			checkDQLNames(t, c)
		case c.Selector != nil:
			checkSelectorNames(t, c)
		}
	}
}

func checkDQLNames(t *testing.T, c Case) {
	t.Helper()
	res, err := dql.Parse(c.Input)
	if err != nil {
		t.Errorf("%s: has a tree, and Parse returns %v", c.Name, err)
		return
	}
	if res.Assumed != c.DQL.Assumed {
		t.Errorf("%s: Parse assumed %v, the tree %v", c.Name, res.Assumed, c.DQL.Assumed)
	}
	fields, metricKeys, objects, strs, cmds, unknown := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	var opaque []string
	c.DQL.Walk(
		func(cmd *dql.Command) {
			cmds[cmd.Name] = true
			if cmd.Unknown {
				unknown[cmd.Name] = true
			}
		},
		func(e *dql.Expr) {
			switch e.Kind {
			case dql.KindField:
				fields[e.Name] = true
			case dql.KindMetricKey:
				metricKeys[e.Name] = true
			case dql.KindDataObject:
				objects[e.Name] = true
			case dql.KindString:
				strs[e.Value] = true
			case dql.KindOpaque:
				opaque = append(opaque, e.Text)
			}
		})
	want := func(what, name string, sets ...map[string]bool) {
		t.Helper()
		for _, s := range sets {
			if s[name] {
				return
			}
		}
		for _, text := range opaque {
			if strings.Contains(text, name) {
				return
			}
		}
		t.Errorf("%s: Parse reports %s %q, the tree does not hold it", c.Name, what, name)
	}
	for _, m := range res.Metrics {
		// A key is the argument of an aggregation, or a string compared
		// to metric.key.
		want("metric key", m.Key, metricKeys, strs)
		for _, name := range m.By {
			want("dimension", name, fields)
		}
		for _, name := range m.Filtered {
			want("filter field", name, fields)
		}
		for _, name := range m.Buckets {
			want("bucket", name, strs)
		}
	}
	for _, tb := range res.Tables {
		if tb.Command == "metrics" && tb.Table == "metrics" {
			want("command", "metrics", cmds)
		} else {
			want("table", tb.Table, objects, strs) // load names its file in a string
		}
		for _, name := range tb.Buckets {
			want("bucket", name, strs)
		}
		for _, name := range tb.Fields {
			// Parse reports a field read after a join or lookup twice: as
			// written, and with the prefix of the joined side removed.
			stripped := false
			for full := range fields {
				if prefix, ok := strings.CutSuffix(full, name); ok && (prefix == "right." || prefix == "lookup." || strs[prefix]) {
					stripped = true
				}
			}
			if !stripped {
				want("field of "+tb.Table, name, fields)
			}
		}
	}
	for _, name := range res.Unknown {
		want("unknown command", name, unknown)
	}
}

func checkSelectorNames(t *testing.T, c Case) {
	t.Helper()
	res, err := dtselector.Parse(c.Input)
	if err != nil {
		t.Errorf("%s: has a tree, and Parse returns %v", c.Name, err)
		return
	}
	metricKeys, args := map[string]bool{}, map[string]bool{}
	c.Selector.Walk(func(e *dtselector.Expr) {
		for _, k := range e.Keys {
			metricKeys[k] = true
		}
		// Parse reports the parts of a hyphenated key as keys too.
		for _, k := range e.Hyphenated {
			metricKeys[k] = true
		}
		for _, tr := range e.Transforms {
			walkArgs(tr.Args, func(a *dtselector.Arg) {
				if a.Kind == dtselector.KindString {
					args[a.Value] = true
				} else if a.Kind != dtselector.KindCall {
					args[a.Text] = true
				}
			})
		}
	})
	for _, m := range res.Metrics {
		if !metricKeys[m.Key] {
			t.Errorf("%s: Parse reports key %q, the tree does not hold it", c.Name, m.Key)
		}
		for _, list := range [][]string{m.Filtered, m.SplitBy, m.Merged, m.Created, m.EntitySelectors} {
			for _, name := range list {
				if !args[name] {
					t.Errorf("%s: Parse reports %q for key %q, the tree has no argument with that text", c.Name, name, m.Key)
				}
			}
		}
	}
}

func TestDecodeRefuses(t *testing.T) {
	tree := `{"commands":[{"name":"limit","pos":0,"end":7,"args":[{"kind":"number","pos":6,"end":7,"text":"1"}]}],"assumed":true}`
	valid := `{"name":"a","language":"dql","origin":"synthetic","input":"limit 1","dql":` + tree + `}`
	if _, err := Decode([]byte(`{"format":"` + Format + `","cases":[` + valid + `]}`)); err != nil {
		t.Fatalf("a valid file: %v", err)
	}
	for name, doc := range map[string]string{
		"not JSON":                  `{`,
		"another format":            `{"format":"tvt.syntaxtree/v2","cases":[]}`,
		"no format":                 `{"cases":[]}`,
		"unknown field":             `{"format":"` + Format + `","cases":[],"extra":1}`,
		"unknown tree field":        `{"format":"` + Format + `","cases":[{"name":"a","language":"dql","origin":"synthetic","input":"","dql":{"nodes":[]}}]}`,
		"data after the file":       `{"format":"` + Format + `","cases":[]} {}`,
		"no name":                   `{"format":"` + Format + `","cases":[{"language":"dql","origin":"synthetic","input":"","dql":{}}]}`,
		"name used twice":           `{"format":"` + Format + `","cases":[` + valid + `,` + valid + `]}`,
		"no origin":                 `{"format":"` + Format + `","cases":[{"name":"a","language":"dql","input":"","dql":{}}]}`,
		"unknown language":          `{"format":"` + Format + `","cases":[{"name":"a","language":"promql","origin":"synthetic","input":"up","error":"x"}]}`,
		"no tree and no error":      `{"format":"` + Format + `","cases":[{"name":"a","language":"dql","origin":"synthetic","input":""}]}`,
		"a tree and an error":       `{"format":"` + Format + `","cases":[{"name":"a","language":"dql","origin":"synthetic","input":"","dql":{},"error":"x"}]}`,
		"the other language's tree": `{"format":"` + Format + `","cases":[{"name":"a","language":"dql","origin":"synthetic","input":"a.b","selector":{"selectors":[]}}]}`,
	} {
		if g, err := Decode([]byte(doc)); err == nil {
			t.Errorf("%s: decoded to %+v, want an error", name, g)
		}
	}
}

func TestVerifyAndRegenerate(t *testing.T) {
	c, err := Case{Name: "a", Language: DQL, Origin: Synthetic, Input: `fetch logs | limit 1`}.Regenerate()
	if err != nil || c.DQL == nil || c.Error != "" || len(c.DQL.Commands) != 2 {
		t.Fatalf("regenerate: %+v, %v", c, err)
	}
	bad, err := Case{Name: "b", Language: Selector, Origin: Synthetic, Input: `a.b:explode(3)`}.Regenerate()
	if err != nil || bad.Selector != nil || bad.Error == "" {
		t.Fatalf("regenerate a rejected selector: %+v, %v", bad, err)
	}
	if _, err := (Case{Name: "c", Language: "promql", Input: "up"}).Regenerate(); err == nil {
		t.Error("regenerate: an unknown language is not an error")
	}

	g := &Golden{Format: Format, Cases: []Case{c, bad}}
	if err := g.Verify(); err != nil {
		t.Fatalf("verify: %v", err)
	}
	// A tree that is not what the parser returns.
	stale := c
	other := *c.DQL
	other.Assumed = true
	stale.DQL = &other
	// An error where the parser has a tree, and the other way round.
	wrong := c
	wrong.DQL, wrong.Error = nil, "dql: nothing"
	accepted, err := Case{Name: "d", Language: Selector, Origin: Synthetic, Input: `a.b:avg`}.Regenerate()
	if err != nil {
		t.Fatal(err)
	}
	accepted.Input = `a.b:explode(3)`
	reworded := bad
	reworded.Error = "dtselector: something else"
	for name, c := range map[string]Case{"stale tree": stale, "error for a tree": wrong, "tree for an error": accepted, "another error": reworded, "unknown language": {Name: "e", Language: "x"}} {
		g := &Golden{Format: Format, Cases: []Case{c}}
		if err := g.Verify(); err == nil {
			t.Errorf("verify, %s: no error", name)
		}
	}
}

// Decode, Verify and the walks never panic, whatever the bytes, and a
// file Decode accepts is well formed: every case has a name, an origin, a
// language this package knows, and exactly one of a tree of that language
// and an error.
func FuzzDecode(f *testing.F) {
	for _, seed := range []string{
		``, `{`, `null`, `{"format":"` + Format + `","cases":[]}`, `{"format":"tvt.syntaxtree/v2","cases":[]}`,
		`{"format":"` + Format + `","cases":[{"name":"a","language":"dql","origin":"synthetic","input":"limit 1","dql":{"commands":[{"name":"limit","pos":0,"end":7,"args":[{"kind":"number","pos":6,"end":7,"text":"1"}]}]}}]}`,
		`{"format":"` + Format + `","cases":[{"name":"a","language":"dql","origin":"synthetic","input":"fetch","error":"dql: fetch needs a data object at offset 5"}]}`,
		`{"format":"` + Format + `","cases":[{"name":"a","language":"dtselector","origin":"synthetic","input":"a.b:avg","selector":{"selectors":[{"kind":"metric","pos":0,"end":7,"keys":["a.b"],"transforms":[{"name":"avg","pos":3,"end":7}]}]}}]}`,
		`{"format":"` + Format + `","cases":[{"name":"a","language":"dtselector","origin":"synthetic","input":"-(a.b)","selector":{"selectors":[{"kind":"unary","pos":0,"end":6,"ops":["-"],"x":{"kind":"group","pos":1,"end":6,"args":[{"kind":"metric","pos":2,"end":5,"keys":["a.b"]}]}}]}}]}`,
		`{"format":"` + Format + `","cases":[{"name":"a","language":"dql","origin":"synthetic","input":"","dql":{},"selector":{"selectors":null}}]}`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		g, err := Decode(data)
		if err != nil {
			if g != nil {
				t.Fatalf("Decode returned an error and a file: %v", err)
			}
			return
		}
		if g.Format != Format {
			t.Fatalf("Decode accepted format %q", g.Format)
		}
		names := map[string]bool{}
		for _, c := range g.Cases {
			if c.Name == "" || names[c.Name] || c.Origin == "" {
				t.Fatalf("Decode accepted case %+v", c)
			}
			names[c.Name] = true
			switch {
			case c.Language == DQL && c.Selector == nil && (c.DQL != nil) != (c.Error != ""):
			case c.Language == Selector && c.DQL == nil && (c.Selector != nil) != (c.Error != ""):
			default:
				t.Fatalf("Decode accepted case %s: language %q, dql %v, selector %v, error %q",
					c.Name, c.Language, c.DQL != nil, c.Selector != nil, c.Error)
			}
			c.DQL.Walk(func(*dql.Command) {}, func(*dql.Expr) {})
			c.Selector.Walk(func(*dtselector.Expr) {})
		}
		// The trees are whatever the bytes say, so Verify mostly fails. It
		// must not panic.
		_ = g.Verify()
	})
}
