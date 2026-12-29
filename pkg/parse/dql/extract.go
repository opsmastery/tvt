package dql

import (
	"fmt"
	"strings"
)

type cmdKind uint8

const (
	cmdGeneric cmdKind = iota // reads fields, adds no data source
	cmdFetch
	cmdDescribe
	cmdFieldsSnapshot
	cmdLoad
	cmdMetrics
	cmdData
	cmdTimeseries
	cmdAppend
	cmdJoin
	cmdJoinNested
	cmdLookup
)

type command struct {
	name   string // as the reference writes it
	kind   cmdKind
	source bool // may start a pipeline
}

// commands are the DQL commands the extractor understands, keyed by
// lower-case name. Anything else lands in Result.Unknown.
var commands = map[string]command{
	"data":           {"data", cmdData, true},
	"describe":       {"describe", cmdDescribe, true},
	"fetch":          {"fetch", cmdFetch, true},
	"fieldssnapshot": {"fieldsSnapshot", cmdFieldsSnapshot, true},
	"load":           {"load", cmdLoad, true},
	"metrics":        {"metrics", cmdMetrics, true},
	"timeseries":     {"timeseries", cmdTimeseries, true},

	"append":     {"append", cmdAppend, false},
	"join":       {"join", cmdJoin, false},
	"joinnested": {"joinNested", cmdJoinNested, false},
	"lookup":     {"lookup", cmdLookup, false},

	"dedup":          {"dedup", cmdGeneric, false},
	"expand":         {"expand", cmdGeneric, false},
	"fields":         {"fields", cmdGeneric, false},
	"fieldsadd":      {"fieldsAdd", cmdGeneric, false},
	"fieldsflatten":  {"fieldsFlatten", cmdGeneric, false},
	"fieldskeep":     {"fieldsKeep", cmdGeneric, false},
	"fieldsmove":     {"fieldsMove", cmdGeneric, false},
	"fieldsremove":   {"fieldsRemove", cmdGeneric, false},
	"fieldsrename":   {"fieldsRename", cmdGeneric, false},
	"fieldssummary":  {"fieldsSummary", cmdGeneric, false},
	"filter":         {"filter", cmdGeneric, false},
	"filterout":      {"filterOut", cmdGeneric, false},
	"limit":          {"limit", cmdGeneric, false},
	"maketimeseries": {"makeTimeseries", cmdGeneric, false},
	"parse":          {"parse", cmdGeneric, false},
	"search":         {"search", cmdGeneric, false},
	"sort":           {"sort", cmdGeneric, false},
	"summarize":      {"summarize", cmdGeneric, false},
}

// aggregations are the timeseries aggregation functions in the DQL
// reference, lower-case. start and end take no metric.
var aggregations = map[string]bool{
	"sum": true, "avg": true, "min": true, "max": true, "count": true,
	"percentile": true, "percentrank": true, "countdistinct": true,
	"start": true, "end": true,
}

// keywords are names that are never fields.
var keywords = map[string]bool{
	"true": true, "false": true, "null": true,
	"and": true, "or": true, "not": true, "xor": true, "in": true,
}

// enumParams are named parameters whose value is a bare word that is
// not a field (kind: leftOuter, rollup: avg, executionOrder: leftFirst).
var enumParams = map[string]bool{"kind": true, "rollup": true, "executionorder": true}

const (
	bucketField    = "dt.system.bucket"
	metricKeyField = "metric.key"
)

// live is a data source whose records flow through the current
// pipeline, so the fields later commands read are attributed to it.
type live struct {
	t *tableAcc
	// prefix is the join or lookup prefix its fields carry in the outer
	// pipeline ("right.", "lookup."), empty for none.
	prefix string
}

type extractor struct {
	src     string
	tables  []*tableAcc
	metrics []*metricAcc
	unknown set
	assumed bool
	err     error
}

func (x *extractor) fail(pos int, msg string) {
	if x.err == nil {
		x.err = fmt.Errorf("dql: %s at offset %d", msg, pos)
	}
}

func (x *extractor) newTable(command, table string) *tableAcc {
	t := &tableAcc{command: command, table: table, buckets: set{}, fields: set{}}
	x.tables = append(x.tables, t)
	return t
}

// rawText is the query text a run of nodes covers.
func rawText(src string, nodes []node) string {
	if len(nodes) == 0 {
		return ""
	}
	return strings.TrimSpace(src[nodes[0].pos:nodes[len(nodes)-1].end])
}

// name reads a metric key or table name: one plain or backtick-quoted
// name. Anything else (a variable, a key with characters that need
// quoting) marks the result Assumed and comes back as written, or as
// its leading name when leading is set (fetch logs from:-1h).
func (x *extractor) name(arg []node, leading bool) string {
	name, plain := nameOf(x.src, arg, leading)
	if !plain {
		x.assumed = true
	}
	return name
}

// nameOf is the reading behind name, shared with the syntax tree: the
// name, and whether arg is one plain or backtick-quoted name that is not
// empty.
func nameOf(src string, arg []node, leading bool) (name string, plain bool) {
	if len(arg) == 1 && arg[0].isName() && arg[0].text != "" {
		return arg[0].text, true
	}
	if len(arg) == 1 && arg[0].isName() {
		return "", false // an empty pair of backticks names nothing
	}
	if leading && arg[0].isName() {
		return arg[0].text, false
	}
	return rawText(src, arg), false
}

func (x *extractor) addLive(lv []live, more []live, prefix string, pos int) []live {
	for _, l := range more {
		if len(lv) >= maxLive {
			x.fail(pos, fmt.Sprintf("more than %d data sources feed one pipeline", maxLive))
			break
		}
		if prefix != "" {
			l.prefix = prefix
		}
		lv = append(lv, l)
	}
	return lv
}

// apply attributes what one command read to every live data source.
func (x *extractor) apply(lv []live, w *walker) {
	for _, l := range lv {
		for f := range w.fields {
			l.t.fields.add(f)
			if l.prefix != "" && len(f) > len(l.prefix) && strings.HasPrefix(f, l.prefix) {
				l.t.fields.add(f[len(l.prefix):])
			}
		}
		l.t.buckets.addAll(w.buckets)
	}
	if len(w.metricKeys) == 0 {
		return
	}
	// metric.key == "x" after a metrics listing names a metric.
	for _, l := range lv {
		if l.t.table == "metrics" && (l.t.command == "metrics" || l.t.command == "fetch") {
			for k := range w.metricKeys {
				x.metrics = append(x.metrics, &metricAcc{key: k, allDims: true})
			}
			return
		}
	}
}

// pipeline reads commands separated by | and returns the data sources
// that feed its output.
func (x *extractor) pipeline(nodes []node, depth int) []live {
	var lv []live
	for i, cmd := range split(nodes, "|") {
		if len(cmd) == 0 {
			pos := 0
			if len(nodes) > 0 {
				pos = nodes[len(nodes)-1].end
			}
			x.fail(pos, "empty command")
			continue
		}
		head := cmd[0]
		w := &walker{x: x, depth: depth, fields: set{}, buckets: set{}, metricKeys: set{}}
		if head.kind != tIdent {
			x.fail(head.pos, "expected a command name")
			w.walk(cmd)
			x.apply(lv, w)
			continue
		}
		c, ok := commands[strings.ToLower(head.text)]
		if !ok {
			x.unknown.add(head.text)
			x.assumed = true
			w.args(cmd[1:])
			x.apply(lv, w)
			continue
		}
		if i == 0 && !c.source {
			// Not valid DQL as far as the reference goes. Something
			// outside the text may supply the data, so do not trust it.
			x.assumed = true
		}
		args := nonEmpty(split(cmd[1:], ","))
		switch c.kind {
		case cmdGeneric, cmdData:
			w.args(cmd[1:])
			x.apply(lv, w)
		case cmdFetch, cmdDescribe, cmdFieldsSnapshot, cmdLoad, cmdMetrics:
			if t := x.source(c, head, args, w); t != nil && c.kind != cmdDescribe {
				lv = x.addLive(lv, []live{{t: t}}, "", head.pos)
			}
		case cmdTimeseries:
			x.timeseries(args, w)
		case cmdAppend:
			w.args(cmd[1:])
			x.apply(lv, w)
			for _, sub := range w.subs {
				lv = x.addLive(lv, sub, "", head.pos)
			}
		case cmdJoin, cmdJoinNested, cmdLookup:
			lv = x.join(c, head, args, w, lv)
		}
	}
	return lv
}

func nonEmpty(args [][]node) [][]node {
	out := args[:0:0]
	for _, a := range args {
		if len(a) > 0 {
			out = append(out, a)
		}
	}
	return out
}

// param splits a named parameter (name: value). The name comes back
// lower-case, empty for a positional argument.
func param(arg []node) (string, []node) {
	if len(arg) >= 2 && arg[0].kind == tIdent && arg[1].isOp(":") {
		return strings.ToLower(arg[0].text), arg[2:]
	}
	return "", arg
}

// source reads fetch, describe, fieldsSnapshot, load and metrics.
func (x *extractor) source(c command, head node, args [][]node, w *walker) *tableAcc {
	var t *tableAcc
	if c.kind == cmdMetrics {
		t = x.newTable("metrics", "metrics")
	}
	for _, arg := range args {
		name, val := param(arg)
		switch {
		case name == "" && t == nil:
			table := ""
			if c.kind == cmdLoad && len(arg) == 1 && arg[0].kind == tString {
				table = arg[0].text
			} else {
				table = x.name(arg, true)
				if c.kind == cmdLoad {
					x.assumed = true // load takes a quoted path
				}
			}
			if table != "" {
				t = x.newTable(c.name, table)
			}
		case name == "bucket":
			strs := set{}
			collectStrings(val, strs)
			if t != nil {
				t.buckets.addAll(strs)
			} else {
				w.buckets.addAll(strs)
			}
		case name == "by" && c.kind == cmdFieldsSnapshot && t != nil:
			by := &walker{x: x, depth: w.depth, fields: t.fields, buckets: set{}, metricKeys: set{}}
			by.walk(val)
		default:
			w.walk(val)
		}
	}
	if t == nil {
		x.fail(head.end, c.name+" needs a data object")
		return nil
	}
	t.buckets.addAll(w.buckets)
	return t
}

// timeseries reads one timeseries command: its aggregations, each over
// one metric key, and the by:, filter: and bucket: that apply to all.
func (x *extractor) timeseries(args [][]node, w *walker) {
	var found []*metricAcc
	by, buckets := set{}, set{}
	for _, arg := range args {
		name, val := param(arg)
		switch name {
		case "":
			items := [][]node{arg}
			if len(arg) == 1 && arg[0].isGroup('{') {
				items = nonEmpty(split(arg[0].kids, ","))
			}
			for _, item := range items {
				found = append(found, x.aggregation(item, w)...)
			}
		case "by":
			w.into(by, func() { w.walk(val) })
		case "filter":
			w.walk(val) // w.fields holds the command's filter fields
		case "bucket":
			collectStrings(val, buckets)
		default:
			if !enumParams[name] {
				w.into(set{}, func() { w.walk(val) })
			}
		}
	}
	buckets.addAll(w.buckets)
	for _, m := range found {
		m.by.addAll(by)
		m.filtered.addAll(w.fields)
		m.buckets.addAll(buckets)
		x.metrics = append(x.metrics, m)
	}
}

// aggregation reads one timeseries item: [alias =] aggregation(key, ...)
// with any functions wrapped around it.
func (x *extractor) aggregation(item []node, w *walker) []*metricAcc {
	item = afterAlias(item)
	calls, guessed := keyCalls(item)
	if guessed {
		x.assumed = true
		if len(calls) == 0 {
			w.into(set{}, func() { w.walk(item) })
		}
	}
	var out []*metricAcc
	for _, call := range calls {
		args := nonEmpty(split(call.kids, ","))
		if len(args) == 0 {
			continue // start(), end()
		}
		m := &metricAcc{by: set{}, filtered: set{}, buckets: set{}}
		if name, _ := param(args[0]); name != "" {
			x.assumed = true // a parameter where the key should be
			args = append([][]node{nil}, args...)
		} else {
			m.key = x.name(args[0], false)
		}
		for _, arg := range args[1:] {
			name, val := param(arg)
			switch {
			case name == "filter":
				w.into(m.filtered, func() { w.walk(val) })
			case !enumParams[name]:
				w.into(set{}, func() { w.walk(val) })
			}
		}
		if m.key != "" {
			out = append(out, m)
		}
	}
	return out
}

// afterAlias drops the alias and = from the front of a timeseries item.
func afterAlias(item []node) []node {
	if len(item) >= 2 && item[0].isName() && item[1].isOp("=") {
		return item[2:]
	}
	return item
}

// keyCalls returns the argument groups of the calls in a timeseries item
// whose first argument is read as a metric key: the outermost calls to an
// aggregation function. When there is none the reference lists, it is
// the first function call that has arguments, if any, and guessed is
// true. The extractor and the syntax tree both read keys through it.
func keyCalls(item []node) (calls []node, guessed bool) {
	if calls = findCalls(item, true); len(calls) > 0 {
		return calls, false
	}
	if calls = findCalls(item, false); len(calls) > 1 {
		calls = calls[:1]
	}
	return calls, true
}

// findCalls returns the argument groups of function calls in nodes: the
// outermost calls to an aggregation function (aggOnly), or to any
// function that has arguments.
func findCalls(nodes []node, aggOnly bool) []node {
	var out []node
	for i := 0; i < len(nodes); i++ {
		n := nodes[i]
		if n.kind == tIdent && i+1 < len(nodes) && nodes[i+1].isGroup('(') {
			i++
			if aggOnly && aggregations[strings.ToLower(n.text)] || !aggOnly && len(nodes[i].kids) > 0 {
				out = append(out, nodes[i])
				continue
			}
		}
		if nodes[i].kind == tGroup && !nodes[i].isGroup('[') {
			out = append(out, findCalls(nodes[i].kids, aggOnly)...)
		}
	}
	return out
}

// join reads join, joinNested and lookup. Fields on the subquery's side
// (right[...], lookupField, fields:) go to the subquery's tables, the
// rest to the pipeline's own. The subquery's tables then feed the
// pipeline under the join prefix.
func (x *extractor) join(c command, head node, args [][]node, w *walker, lv []live) []live {
	prefix := map[cmdKind]string{cmdJoin: "right.", cmdLookup: "lookup."}[c.kind]
	right := set{}
	for _, arg := range args {
		name, val := param(arg)
		switch name {
		case "on":
			// on: id reads id on both sides. left[a] == right[b] reads
			// a here and b in the subquery.
			both := set{}
			w.sides = c.kind != cmdLookup
			w.left, w.right = w.fields, right
			w.into(both, func() { w.walk(val) })
			w.sides = false
			w.fields.addAll(both)
			right.addAll(both)
		case "lookupfield", "fields":
			w.into(right, func() { w.walk(val) })
		case "prefix":
			if len(val) == 1 && val[0].kind == tString {
				prefix = val[0].text
			}
		default:
			if !enumParams[name] {
				w.walk(val)
			}
		}
	}
	x.apply(lv, w)
	if len(w.subs) == 0 {
		x.fail(head.end, c.name+" needs a subquery in [ ]")
	}
	for _, sub := range w.subs {
		for _, l := range sub {
			l.t.fields.addAll(right)
		}
		lv = x.addLive(lv, sub, prefix, head.pos)
	}
	return lv
}

// walker collects what an expression reads.
type walker struct {
	x     *extractor
	depth int // subquery depth of the pipeline being read
	// fields are the field names read.
	fields set
	// buckets and metricKeys are the string literals compared to
	// dt.system.bucket and metric.key.
	buckets, metricKeys set
	// sides: in a join condition left[f] reads f here (left) and
	// right[f] reads f in the subquery (right).
	sides       bool
	left, right set
	// subs are the data sources of each subquery met.
	subs [][]live
}

// into runs fn with field names collected into target.
func (w *walker) into(target set, fn func()) {
	saved := w.fields
	w.fields = target
	fn()
	w.fields = saved
}

// args walks a comma-separated list, skipping parameter names.
func (w *walker) args(nodes []node) {
	for _, arg := range split(nodes, ",") {
		name, val := param(arg)
		if !enumParams[name] {
			w.walk(val)
		}
	}
}

func (w *walker) walk(nodes []node) {
	for i := 0; i < len(nodes); i++ {
		n := nodes[i]
		var next node
		if i+1 < len(nodes) {
			next = nodes[i+1]
		}
		operandBefore := i > 0 && isOperand(nodes[i-1])
		switch n.kind {
		case tGroup:
			switch {
			case n.open == '{':
				w.args(n.kids)
			case n.open == '[' && !operandBefore:
				w.sub(n)
			default:
				// Parentheses, or an index after a field: arr[0],
				// runs_on[dt.entity.host]. Names inside an index are
				// reported as fields, which errs toward a read.
				w.walk(n.kids)
			}
		case tQuoted:
			if next.isOp("=") {
				continue // alias: a field written, not read
			}
			w.watch(nodes, i)
			w.fields.add(n.text)
		case tIdent:
			lower := strings.ToLower(n.text)
			switch {
			case next.isGroup('('):
				w.call(lower, next)
				i++
			case next.isOp("="):
				// alias
			case keywords[lower]:
			case (lower == "asc" || lower == "desc") && operandBefore:
				// sort direction
			case i > 0 && nodes[i-1].isOp("@"):
				// time alignment unit: -2h@h
			case w.sides && (lower == "left" || lower == "right") && next.isGroup('['):
				target := w.left
				if lower == "right" {
					target = w.right
				}
				w.sides = false
				w.into(target, func() { w.walk(next.kids) })
				w.sides = true
				i++
			default:
				w.watch(nodes, i)
				w.fields.add(n.text)
			}
		}
	}
}

// isOperand: n can be the thing a following [ ] indexes into, or a
// sort key before asc/desc.
func isOperand(n node) bool {
	switch n.kind {
	case tQuoted, tGroup:
		return true
	case tIdent:
		return !keywords[strings.ToLower(n.text)]
	}
	return false
}

// call walks a function call's arguments.
func (w *walker) call(lower string, group node) {
	if lower == "in" || lower == "matchesvalue" {
		args := split(group.kids, ",")
		if len(args) >= 2 && len(args[0]) == 1 && args[0][0].isName() {
			if target := w.watched(args[0][0].text); target != nil {
				for _, a := range args[1:] {
					collectStrings(a, target)
				}
			}
		}
	}
	w.args(group.kids)
}

func (w *walker) watched(field string) set {
	switch field {
	case bucketField:
		return w.buckets
	case metricKeyField:
		return w.metricKeys
	}
	return nil
}

// watch records field == "literal" and "literal" == field for the
// watched fields.
func (w *walker) watch(nodes []node, i int) {
	target := w.watched(nodes[i].text)
	if target == nil {
		return
	}
	if i+2 < len(nodes) && nodes[i+1].isOp("==") && nodes[i+2].kind == tString {
		target.add(nodes[i+2].text)
	}
	if i >= 2 && nodes[i-1].isOp("==") && nodes[i-2].kind == tString {
		target.add(nodes[i-2].text)
	}
}

// sub reads a [ ... ] execution block as a pipeline of its own.
func (w *walker) sub(n node) {
	if w.depth >= maxSubqueryDepth {
		w.x.fail(n.pos, "subqueries nested too deeply")
		return
	}
	w.subs = append(w.subs, w.x.pipeline(n.kids, w.depth+1))
}

// collectStrings gathers every string literal in nodes, at any depth
// short of a subquery.
func collectStrings(nodes []node, into set) {
	for _, n := range nodes {
		switch {
		case n.kind == tString:
			into.add(n.text)
		case n.kind == tGroup && n.open != '[':
			collectStrings(n.kids, into)
		}
	}
}
