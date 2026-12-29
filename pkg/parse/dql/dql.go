// Package dql extracts what a Dynatrace Query Language (DQL) query reads
// from Grail: metric keys, tables, buckets and fields. It is a reference
// extractor, not an evaluator: it reads the shape of the pipeline and the
// names in it, and never computes a result.
//
// tvt uses it on dashboard tiles, notebook sections and logged queries
// (dt.system.events) to learn which telemetry has a reader. The rule that
// shapes every choice here: a query the extractor cannot read is never
// taken as "reads nothing". See Parse.
//
// Grammar notes. The extractor follows the public DQL reference:
// commands separated by |, comma-separated parameters, named parameters
// (name: value), {...} lists, [...] execution blocks (subqueries), //
// comments, double-quoted strings and backtick-quoted field names. It
// also accepts /* */ comments and """raw""" strings. Command, function
// and keyword names are matched without regard to case, which can only
// make the extractor report more reads, never fewer.
package dql

import (
	"errors"
	"sort"
	"strings"
)

const (
	// maxQueryBytes caps the query text Parse reads, the same 1 MiB cap
	// pkg/parse uses. No real query comes near it.
	maxQueryBytes = 1 << 20
	// maxDepth bounds how deep (), {} and [] may nest in total.
	maxDepth = 64
	// maxSubqueryDepth bounds how deep [...] subqueries may nest.
	maxSubqueryDepth = 16
	// maxLive bounds how many data sources feed one pipeline (through
	// append, join, joinNested and lookup). It keeps the work of
	// attributing fields to sources linear in the query size.
	maxLive = 32
)

// Result is what a DQL query references.
type Result struct {
	// Metrics are the metric keys read by timeseries commands, one entry
	// per key, sorted by key. A key read by several commands is merged
	// into one entry.
	Metrics []MetricRef
	// Tables are the data objects read by fetch, load, describe,
	// fieldsSnapshot and metrics commands, including those in
	// subqueries. One entry per command and table, sorted by table then
	// command.
	Tables []TableRef
	// Unknown are the command names the extractor does not understand,
	// as written, sorted and deduped.
	Unknown []string
	// Assumed is true when any part of the query was not understood: an
	// unknown command, a syntax error, a metric key or table name that
	// is not a plain name, or a pipeline that does not start with a data
	// source command. The caller must then treat every named metric and
	// table as read in full (every dimension, every field, every
	// bucket), and must not take a name missing from the lists as proof
	// that the query does not read it.
	Assumed bool
}

// MetricRef is one metric key read by a timeseries command.
type MetricRef struct {
	// Key is the metric key, for example "dt.host.cpu.usage". A
	// backtick-quoted key is returned without the backticks.
	Key string
	// By are the dimensions named in by:, sorted and deduped.
	By []string
	// Filtered are the field names used in filter: of the timeseries
	// command or of the aggregation itself, sorted and deduped.
	Filtered []string
	// Buckets are the bucket names or patterns in the command's bucket:
	// parameter, sorted and deduped. Empty means the parameter was not
	// given.
	Buckets []string
	// AllDims: the query's result keeps every dimension of the metric,
	// so dropping any dimension can change it.
	//
	// A timeseries command without by: leaves this false. The reference
	// describes each aggregation as running across all series in a time
	// slot and its examples without by: return a single series, so the
	// dimensions are aggregated away and only those in By and Filtered
	// are read. The reference does not state this in so many words.
	//
	// It is set only for a key matched by a filter on metric.key after
	// a metrics command (or fetch metrics), which lists series with all
	// their dimensions.
	AllDims bool
}

// TableRef is one data object read by a data source command.
type TableRef struct {
	// Command is the command that reads it: "fetch", "load", "describe",
	// "fieldsSnapshot" or "metrics". describe reads only the schema, and
	// load reads a tabular file, so a caller counting telemetry reads
	// may want to skip those.
	Command string
	// Table is the data object: "logs", "spans", "events", "bizevents",
	// "dt.system.events", "dt.entity.host" and so on. For load it is the
	// file path, for example "/lookups/pricelist". For the metrics
	// command it is "metrics".
	Table string
	// Buckets are the bucket names named for this table, sorted and
	// deduped: the values of the bucket: parameter (which may hold *
	// wildcards) and the string literals compared to dt.system.bucket
	// downstream with ==, in() or matchesValue().
	//
	// It lists the buckets the query names. It is not proof that only
	// these are read: `filter dt.system.bucket == "a" or x == 1` names
	// "a" and reads every bucket. Empty means no bucket was named, which
	// means every bucket the caller may read.
	Buckets []string
	// Fields are the field names referenced by the commands after this
	// data source in its pipeline (filters, fields, summarize, sort, the
	// parse source and so on), sorted and deduped. Fields the pipeline
	// creates and later reads (an alias from summarize or fieldsAdd)
	// are listed too: the extractor does not track which names are
	// computed. For a subquery in join, joinNested or lookup, the outer
	// pipeline's later fields are attributed to the subquery's tables
	// as well, both as written and with the join prefix removed.
	Fields []string
}

// Parse reads a DQL query and returns what it references.
//
// Unparseable is never "no reader". A command the extractor does not
// know sets Assumed and lists the name in Unknown. A syntax error sets
// Assumed and also returns a non-nil error, with a best-effort Result:
// every metric key and table name Parse could still find, including
// those a plain scan of the text turns up after the bad spot. In both
// cases the caller must treat every named metric and table as read in
// full, and the lists as a lower bound on what the query reads.
//
// A query over 1 MiB is not read at all: Parse returns an error and a
// Result with only Assumed set. An empty query, or one holding only
// comments, reads nothing and returns a zero Result.
//
// Output is deterministic: every slice is sorted and deduped. Parse
// does not panic on any input.
func Parse(query string) (Result, error) {
	res, _, err := read(query)
	return res, err
}

// read is the one reading of a query behind Parse and ParseTree: the
// lexer, the bracket nesting and the extractor. Besides what Parse
// returns it hands back the nested tokens the extractor walked, which
// ParseTree turns into a syntax tree. They are nil for an empty query and
// for one over the size limit.
func read(query string) (Result, []node, error) {
	if len(query) > maxQueryBytes {
		return Result{Assumed: true}, nil, errors.New("dql: query is over the 1 MiB limit")
	}
	toks, err := lex(query)
	if len(toks) == 0 {
		return Result{Assumed: err != nil}, nil, err
	}
	b := &treeBuilder{toks: toks}
	nodes := b.seq("", 0)
	if err == nil {
		err = b.err
	}
	x := &extractor{src: query, unknown: set{}}
	x.pipeline(nodes, 0)
	if err == nil {
		err = x.err
	}
	if err != nil {
		x.assumed = true
		x.flatScan(toks)
	}
	return x.result(), nodes, err
}

type set map[string]struct{}

// add ignores the empty name (an empty pair of backticks).
func (s set) add(v string) {
	if v != "" {
		s[v] = struct{}{}
	}
}

func (s set) addAll(o set) {
	for v := range o {
		s[v] = struct{}{}
	}
}

func (s set) sorted() []string {
	if len(s) == 0 {
		return nil
	}
	out := make([]string, 0, len(s))
	for v := range s {
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

type tableAcc struct {
	command, table  string
	buckets, fields set
}

type metricAcc struct {
	key                   string
	by, filtered, buckets set
	allDims               bool
}

// result merges the collected references into sorted, deduped output.
func (x *extractor) result() Result {
	res := Result{Unknown: x.unknown.sorted(), Assumed: x.assumed}

	tables := map[[2]string]*tableAcc{}
	for _, t := range x.tables {
		if t.table == "" {
			continue
		}
		k := [2]string{t.table, t.command}
		m := tables[k]
		if m == nil {
			m = &tableAcc{command: t.command, table: t.table, buckets: set{}, fields: set{}}
			tables[k] = m
		}
		m.buckets.addAll(t.buckets)
		m.fields.addAll(t.fields)
	}
	for _, t := range tables {
		res.Tables = append(res.Tables, TableRef{Command: t.command, Table: t.table, Buckets: t.buckets.sorted(), Fields: t.fields.sorted()})
	}
	sort.Slice(res.Tables, func(i, j int) bool {
		a, b := res.Tables[i], res.Tables[j]
		if a.Table != b.Table {
			return a.Table < b.Table
		}
		return a.Command < b.Command
	})

	metrics := map[string]*metricAcc{}
	for _, m := range x.metrics {
		if m.key == "" {
			continue
		}
		g := metrics[m.key]
		if g == nil {
			g = &metricAcc{key: m.key, by: set{}, filtered: set{}, buckets: set{}}
			metrics[m.key] = g
		}
		g.by.addAll(m.by)
		g.filtered.addAll(m.filtered)
		g.buckets.addAll(m.buckets)
		g.allDims = g.allDims || m.allDims
	}
	for _, m := range metrics {
		res.Metrics = append(res.Metrics, MetricRef{Key: m.key, By: m.by.sorted(), Filtered: m.filtered.sorted(), Buckets: m.buckets.sorted(), AllDims: m.allDims})
	}
	sort.Slice(res.Metrics, func(i, j int) bool { return res.Metrics[i].Key < res.Metrics[j].Key })
	return res
}

// flatScan finds metric keys and table names in the raw token stream,
// ignoring brackets. Parse runs it after a syntax error, when the tree
// may have lost names behind the bad spot. It reports names only (no
// dimensions, fields or buckets): the result is Assumed anyway.
func (x *extractor) flatScan(toks []token) {
	inTimeseries := false
	for i, t := range toks {
		if t.kind == tOp && t.text == "|" {
			inTimeseries = false
			continue
		}
		if t.kind != tIdent {
			continue
		}
		var next, after token
		if i+1 < len(toks) {
			next = toks[i+1]
		}
		if i+2 < len(toks) {
			after = toks[i+2]
		}
		lower := strings.ToLower(t.text)
		if inTimeseries && aggregations[lower] && next.kind == tOp && next.text == "(" &&
			(after.kind == tIdent || after.kind == tQuoted) && i+2 < len(toks) {
			x.metrics = append(x.metrics, &metricAcc{key: after.text})
		}
		if i > 0 && !(toks[i-1].kind == tOp && strings.Contains("|[({", toks[i-1].text)) {
			continue // not where a command starts
		}
		switch lower {
		case "fetch", "describe", "fieldssnapshot":
			if i+1 < len(toks) && (next.kind == tIdent || next.kind == tQuoted) {
				x.tables = append(x.tables, &tableAcc{command: commands[lower].name, table: next.text})
			}
		case "load":
			if i+1 < len(toks) && next.kind == tString {
				x.tables = append(x.tables, &tableAcc{command: "load", table: next.text})
			}
		case "metrics":
			x.tables = append(x.tables, &tableAcc{command: "metrics", table: "metrics"})
		case "timeseries":
			inTimeseries = true
		}
	}
}
