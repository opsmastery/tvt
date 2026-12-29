package dql

import (
	"errors"
	"strings"
)

// The node kinds of a query's syntax tree. Expr.Kind holds one of these,
// and says which of the other fields are set.
const (
	// Names.

	// KindField is a field name in an expression: Name, without its
	// backticks when it was quoted. It is what Parse reports in
	// TableRef.Fields, MetricRef.By and MetricRef.Filtered.
	KindField = "field"
	// KindMetricKey is the metric key of a timeseries aggregation: Name.
	KindMetricKey = "metricKey"
	// KindDataObject is what fetch, describe, fieldsSnapshot or load
	// reads, when it is a plain name: Name.
	KindDataObject = "dataObject"
	// KindIdentifier is a bare word that is not a field: the value of
	// kind:, rollup: or executionOrder:, the unit after @, and left or
	// right in a join condition. Name holds it as written.
	KindIdentifier = "identifier"
	// KindVariable is a dashboard variable, $name: Name, with the $.
	KindVariable = "variable"

	// Literals. Text holds each as written.

	// KindString is a string literal. Value is its content, unescaped;
	// Text keeps the quotes and escapes.
	KindString = "string"
	// KindNumber is a decimal, hexadecimal or scientific number.
	KindNumber = "number"
	// KindDuration is a whole number and a time unit: 1h, 500ms, 7d.
	KindDuration = "duration"
	// KindBoolean is true or false in any case. Value is "true" or
	// "false".
	KindBoolean = "boolean"
	// KindNull is null in any case.
	KindNull = "null"

	// Structure.

	// KindCall is a function call: Name as written, and Args.
	KindCall = "call"
	// KindList is a {...} list: Args.
	KindList = "list"
	// KindGroup is a parenthesised expression: X.
	KindGroup = "group"
	// KindIndex is X followed by [...]: an array element, a record field,
	// or with nothing between the brackets the iterative expression x[].
	// Args holds what stands between the brackets.
	KindIndex = "index"
	// KindSubquery is a [...] execution block: Commands.
	KindSubquery = "subquery"
	// KindUnary is one or more prefix operators on X. Ops lists them, the
	// outermost first: "-" and "not", and "@" for an alignment with
	// nothing before it (@h).
	KindUnary = "unary"
	// KindBinary is a run of operators of one precedence level: Args are
	// the operands in source order and Ops[i] stands between Args[i] and
	// Args[i+1]. The levels, strongest first, are * / %, then @, then
	// + -, then ~, then the comparisons, then in, then and, xor, or.
	KindBinary = "binary"
	// KindParam is a named parameter, name: value. Name is the name as
	// written and X the value.
	KindParam = "param"
	// KindAlias is name = value. Name is the name and X the value.
	KindAlias = "alias"
	// KindOrder is X followed by asc or desc: Dir.
	KindOrder = "order"

	// KindOpaque is text the parser accepted and does not understand.
	// Text holds it as written and Reason says why. Nothing in it was
	// read into structure, so a consumer can quote it and must not act
	// on it.
	KindOpaque = "opaque"
)

// maxSubscripts bounds how many [...] may follow one operand, as in
// a[][b][c]. An operand with more is exported as KindOpaque.
const maxSubscripts = 16

// Why a node is KindOpaque.
const (
	reasonEmpty      = "empty"
	reasonExpression = "not an expression this parser reads"
	reasonNumber     = "not a number or duration this parser reads"
	reasonWord       = "not a plain word"
	reasonMetricKey  = "metric key is not a plain name"
	reasonDataObject = "data object is not a plain name"
	reasonPipeline   = "not a pipeline this parser reads"
)

// Tree is the syntax tree of a DQL query: what Parse read, with its
// structure kept. See ParseTree.
type Tree struct {
	// Commands are the commands of the pipeline, in source order. An
	// empty query, or one holding only comments, has none.
	Commands []Command `json:"commands,omitempty"`
	// Assumed is Result.Assumed for the same query: part of it was read
	// on a guess. See Result.Assumed for what sets it. A consumer that
	// needs the meaning of the query, not only its names, should refuse
	// an assumed tree.
	Assumed bool `json:"assumed,omitempty"`
}

// Command is one command of a pipeline.
type Command struct {
	// Name is the command as the DQL reference writes it (fieldsAdd for
	// FIELDSADD), or as the query writes it when Unknown is set.
	Name string `json:"name"`
	// Unknown is true for a command the parser does not know. Its
	// arguments are still read, as a known command's would be.
	Unknown bool `json:"unknown,omitempty"`
	// Pos and End are byte offsets into the query: the command is
	// query[Pos:End], without the | before or after it.
	Pos int `json:"pos"`
	End int `json:"end"`
	// Args are the comma-separated arguments in source order. A named
	// parameter is a KindParam node, an aliased expression a KindAlias
	// node.
	Args []Expr `json:"args,omitempty"`
}

// Expr is one node of an expression. Kind says what it is and which
// fields are set; a field that does not apply is left at its zero value
// and is not written to JSON.
type Expr struct {
	Kind string `json:"kind"`
	// Pos and End are byte offsets into the query: the node is
	// query[Pos:End]. A node standing for an empty slot (f(a,,b)) has
	// Pos == End, just past the comma or bracket before it.
	Pos int `json:"pos"`
	End int `json:"end"`
	// Name is the name of a KindField, KindMetricKey, KindDataObject,
	// KindIdentifier, KindVariable, KindCall, KindParam or KindAlias
	// node. Function and parameter names are as written. The parser
	// matches them without regard to case, and so should a consumer.
	Name string `json:"name,omitempty"`
	// Text is a literal or a KindOpaque node exactly as written.
	Text string `json:"text,omitempty"`
	// Value is the content of a KindString node, or "true" or "false"
	// for a KindBoolean node.
	Value string `json:"value,omitempty"`
	// Ops are the operators of a KindUnary or KindBinary node. The word
	// operators are in lower case: and, or, xor, not, in.
	Ops []string `json:"ops,omitempty"`
	// Dir is "asc" or "desc" on a KindOrder node.
	Dir string `json:"dir,omitempty"`
	// X is the operand of a KindUnary, KindGroup, KindIndex, KindParam,
	// KindAlias or KindOrder node.
	X *Expr `json:"x,omitempty"`
	// Args are the operands of a KindBinary node, the arguments of a
	// KindCall node, the members of a KindList node, or what stands
	// between the brackets of a KindIndex node.
	Args []Expr `json:"args,omitempty"`
	// Commands is the pipeline of a KindSubquery node.
	Commands []Command `json:"commands,omitempty"`
	// Reason says why a KindOpaque node is opaque. It is for people: a
	// consumer should branch on Kind, not on this text.
	Reason string `json:"reason,omitempty"`
}

// ParseTree reads a DQL query and returns its syntax tree: the commands
// of the pipeline in order, each with its parameters and expressions,
// literals with their kind and exact text, and a source span on every
// node.
//
// It is the same reading as Parse: the same lexer and bracket nesting,
// and the extractor's own rules for what is a field, a metric key, a
// data object or a subquery. ParseTree returns an error for exactly the
// queries Parse returns an error for, with the same text, and then no
// tree: a query the parser can't read has no structure to export. Use
// Parse for the best-effort names in that case.
//
// A query Parse reads on a guess still gets a tree, with Assumed set and
// the unknown commands marked. Inside a tree, anything the parser does
// not understand is a KindOpaque node holding the text as written. It
// is never dropped and never guessed at: the extent of an opaque node is
// one argument, list member or parenthesis, and the rest of the query
// around it keeps its structure.
//
// Operator precedence follows the DQL reference. A run of operators of
// one level is one KindBinary node, so a long chain of or is flat, not
// nested: a tree nests only as deep as the query's own brackets.
//
// An empty query, or one holding only comments, returns a tree with no
// commands. The output is deterministic and ParseTree does not panic on
// any input.
func ParseTree(query string) (*Tree, error) {
	res, nodes, err := read(query)
	if err != nil {
		return nil, err
	}
	tree := &Tree{Assumed: res.Assumed}
	if len(nodes) == 0 {
		return tree, nil
	}
	s := &syntax{src: query}
	cmds, ok := s.pipeline(nodes)
	if !ok {
		// Not reached: the extractor rejects an empty command and a
		// command that is not a name in every pipeline it reads, and it
		// reads this one.
		return nil, errors.New("dql: the syntax tree and the extractor disagree on the pipeline")
	}
	tree.Commands = cmds
	return tree, nil
}

// Param returns the value of the named parameter name in args, or nil
// when there is none. Like the parser it matches the name without regard
// to case. args is Command.Args or the Args of a KindCall or KindList
// node.
func Param(args []Expr, name string) *Expr {
	for i := range args {
		if args[i].Kind == KindParam && strings.EqualFold(args[i].Name, name) {
			return args[i].X
		}
	}
	return nil
}

// Walk calls command for every command of the tree and expr for every
// expression node, subqueries included: a command before its arguments,
// a node before its operands, in source order. Either function may be
// nil.
func (t *Tree) Walk(command func(*Command), expr func(*Expr)) {
	if t == nil {
		return
	}
	walkCommands(t.Commands, command, expr)
}

func walkCommands(cmds []Command, command func(*Command), expr func(*Expr)) {
	for i := range cmds {
		if command != nil {
			command(&cmds[i])
		}
		for j := range cmds[i].Args {
			walkExpr(&cmds[i].Args[j], command, expr)
		}
	}
}

func walkExpr(e *Expr, command func(*Command), expr func(*Expr)) {
	if expr != nil {
		expr(e)
	}
	if e.X != nil {
		walkExpr(e.X, command, expr)
	}
	for i := range e.Args {
		walkExpr(&e.Args[i], command, expr)
	}
	walkCommands(e.Commands, command, expr)
}

// syntax builds the syntax tree from the nested tokens the extractor
// walked. It recurses as deep as the brackets nest, which treeBuilder
// bounds at maxDepth, and never deeper: operator runs, prefix operators
// and subscripts are read in loops.
type syntax struct {
	src string
	// sides: inside the on: of a join, left[f] and right[f] name a side
	// and are not fields, as in the extractor's walker.
	sides bool
	// keys are the argument groups, by offset, of the calls whose first
	// argument is a metric key in the timeseries item being built.
	keys map[int]bool
}

// cut splits nodes at each top-level comma, as split does, and also
// returns where each part begins: the offset just past the comma before
// it, or start for the first.
func cut(nodes []node, start int) (parts [][]node, at []int) {
	from := 0
	for i, n := range nodes {
		if n.isOp(",") {
			parts, at = append(parts, nodes[from:i]), append(at, start)
			from, start = i+1, n.end
		}
	}
	return append(parts, nodes[from:]), append(at, start)
}

func last(nodes []node) node { return nodes[len(nodes)-1] }

// opaque keeps a run of nodes as text.
func (s *syntax) opaque(nodes []node, reason string) Expr {
	pos, end := nodes[0].pos, last(nodes).end
	return Expr{Kind: KindOpaque, Pos: pos, End: end, Text: s.src[pos:end], Reason: reason}
}

// empty stands for a slot with nothing in it.
func empty(at int) Expr {
	return Expr{Kind: KindOpaque, Pos: at, End: at, Reason: reasonEmpty}
}

// pipeline reads commands separated by |. ok is false when a command is
// empty or does not start with a name. The extractor rejects that in
// every pipeline it reads, so it only happens in a [...] block the
// extractor did not take for a subquery.
func (s *syntax) pipeline(nodes []node) (cmds []Command, ok bool) {
	for _, cmd := range split(nodes, "|") {
		if len(cmd) == 0 || cmd[0].kind != tIdent {
			return nil, false
		}
		cmds = append(cmds, s.command(cmd))
	}
	return cmds, true
}

// command reads one command. Which argument is a data object, a metric
// key or a join condition follows the extractor: source, timeseries and
// join in extract.go.
func (s *syntax) command(cmd []node) Command {
	head := cmd[0]
	c, known := commands[strings.ToLower(head.text)]
	out := Command{Name: head.text, Unknown: !known, Pos: head.pos, End: last(cmd).end}
	if known {
		out.Name = c.name
	}
	if len(cmd) == 1 {
		return out
	}
	parts, at := cut(cmd[1:], head.end)
	out.Args = make([]Expr, 0, len(parts))
	// object: the next positional argument is the data object.
	object := known && (c.kind == cmdFetch || c.kind == cmdDescribe || c.kind == cmdFieldsSnapshot || c.kind == cmdLoad)
	// A data source command has no parameter whose value is a bare word:
	// the extractor reads every value there as an expression.
	words := !object && !(known && c.kind == cmdMetrics)
	for i, part := range parts {
		if len(part) == 0 {
			out.Args = append(out.Args, empty(at[i]))
			continue
		}
		name, _ := param(part)
		switch {
		case object && name == "":
			var e Expr
			e, object = s.dataObject(c, part)
			out.Args = append(out.Args, e)
		case known && c.kind == cmdTimeseries && name == "":
			out.Args = append(out.Args, s.aggregations(part))
		case known && (c.kind == cmdJoin || c.kind == cmdJoinNested) && name == "on":
			s.sides = true
			out.Args = append(out.Args, s.arg(part))
			s.sides = false
		default:
			out.Args = append(out.Args, s.param(part, words))
		}
	}
	return out
}

// dataObject reads what a data source command reads. again is true when
// the argument named nothing (an empty pair of backticks), and the next
// positional argument is tried, as the extractor does.
func (s *syntax) dataObject(c command, part []node) (e Expr, again bool) {
	if c.kind == cmdLoad && len(part) == 1 && part[0].kind == tString {
		return s.str(part[0]), part[0].text == ""
	}
	name, plain := nameOf(s.src, part, true)
	if !plain {
		return s.opaque(part, reasonDataObject), name == ""
	}
	return Expr{Kind: KindDataObject, Pos: part[0].pos, End: part[0].end, Name: name}, false
}

// aggregations reads a positional argument of timeseries: one
// aggregation item, or a {...} list of them.
func (s *syntax) aggregations(part []node) Expr {
	if len(part) != 1 || !part[0].isGroup('{') {
		return s.aggregation(part)
	}
	g := part[0]
	list := Expr{Kind: KindList, Pos: g.pos, End: g.end}
	if len(g.kids) == 0 {
		return list
	}
	items, at := cut(g.kids, g.pos+1)
	list.Args = make([]Expr, len(items))
	for i, item := range items {
		if len(item) == 0 {
			list.Args[i] = empty(at[i])
			continue
		}
		list.Args[i] = s.aggregation(item)
	}
	return list
}

// aggregation reads one timeseries item. The calls whose first argument
// is a metric key are the ones the extractor reads keys from.
func (s *syntax) aggregation(item []node) Expr {
	calls, _ := keyCalls(afterAlias(item))
	s.keys = make(map[int]bool, len(calls))
	for _, c := range calls {
		s.keys[c.pos] = true
	}
	e := s.item(item)
	s.keys = nil
	return e
}

// members reads the comma-separated content of a group, each part with
// read.
func (s *syntax) members(g node, read func([]node) Expr) []Expr {
	if len(g.kids) == 0 {
		return nil
	}
	parts, at := cut(g.kids, g.pos+1)
	out := make([]Expr, len(parts))
	for i, part := range parts {
		if len(part) == 0 {
			out[i] = empty(at[i])
			continue
		}
		out[i] = read(part)
	}
	return out
}

// arg reads one comma-separated argument of a command, a function call
// or a {...} list: a named parameter, or an item.
func (s *syntax) arg(part []node) Expr { return s.param(part, true) }

// param is arg. With words set, the value of kind:, rollup: and
// executionOrder: is a bare word and not an expression, as the extractor
// has it everywhere but in a data source command.
func (s *syntax) param(part []node, words bool) Expr {
	name, val := param(part)
	if name == "" {
		return s.item(part)
	}
	var v Expr
	switch {
	case len(val) == 0:
		v = empty(part[1].end)
	case words && enumParams[name]:
		// The extractor does not read this value: it is a bare word
		// (kind: leftOuter), or nothing this parser knows.
		if len(val) == 1 && val[0].kind == tIdent {
			v = Expr{Kind: KindIdentifier, Pos: val[0].pos, End: val[0].end, Name: val[0].text}
		} else {
			v = s.opaque(val, reasonWord)
		}
	default:
		v = s.item(val)
	}
	return Expr{Kind: KindParam, Pos: part[0].pos, End: last(part).end, Name: part[0].text, X: &v}
}

// item reads an expression with an optional alias in front (name = ...)
// and an optional sort direction behind (... desc).
func (s *syntax) item(nodes []node) Expr {
	if len(nodes) >= 2 && nodes[0].isName() && nodes[1].isOp("=") {
		if nodes[0].text == "" {
			return s.opaque(nodes, reasonExpression)
		}
		v := empty(nodes[1].end)
		if len(nodes) > 2 {
			v = s.ordered(nodes[2:])
		}
		return Expr{Kind: KindAlias, Pos: nodes[0].pos, End: last(nodes).end, Name: nodes[0].text, X: &v}
	}
	return s.ordered(nodes)
}

func (s *syntax) ordered(nodes []node) Expr {
	if n := len(nodes); n >= 2 && isOperand(nodes[n-2]) && (nodes[n-1].isIdent("asc") || nodes[n-1].isIdent("desc")) {
		x := s.expr(nodes[:n-1])
		return Expr{Kind: KindOrder, Pos: nodes[0].pos, End: nodes[n-1].end, Dir: strings.ToLower(nodes[n-1].text), X: &x}
	}
	return s.expr(nodes)
}

// expr reads nodes as one expression. What does not read as one comes
// back whole as a KindOpaque node.
func (s *syntax) expr(nodes []node) Expr {
	p := &exprParser{s: s, nodes: nodes}
	if e, ok := p.or(); ok && p.i == len(nodes) {
		return e
	}
	return s.opaque(nodes, reasonExpression)
}

func (s *syntax) str(n node) Expr {
	return Expr{Kind: KindString, Pos: n.pos, End: n.end, Text: s.src[n.pos:n.end], Value: n.text}
}

// number classifies a number token. One that is neither a number nor a
// duration the reference describes is KindOpaque.
func number(n node) Expr {
	e := Expr{Kind: KindOpaque, Pos: n.pos, End: n.end, Text: n.text, Reason: reasonNumber}
	switch {
	case isNumber(n.text):
		e.Kind, e.Reason = KindNumber, ""
	case isDuration(n.text):
		e.Kind, e.Reason = KindDuration, ""
	}
	return e
}

// isNumber: 90, 99.9, .5, 2.4e2, 0x1F. The lexer never puts a sign in a
// number token.
func isNumber(t string) bool {
	if len(t) > 2 && t[0] == '0' && (t[1] == 'x' || t[1] == 'X') {
		for i := 2; i < len(t); i++ {
			if c := t[i] | 0x20; !isDigit(t[i]) && (c < 'a' || c > 'f') {
				return false
			}
		}
		return true
	}
	i, digits := 0, 0
	for i < len(t) && isDigit(t[i]) {
		i++
		digits++
	}
	if i < len(t) && t[i] == '.' {
		i++
		for i < len(t) && isDigit(t[i]) {
			i++
			digits++
		}
	}
	if digits == 0 {
		return false
	}
	if i < len(t) && t[i]|0x20 == 'e' {
		i++
		exp := i
		for i < len(t) && isDigit(t[i]) {
			i++
		}
		if i == exp {
			return false
		}
	}
	return i == len(t)
}

// durationUnits are the units of a duration literal in the DQL
// reference. They are case sensitive: m is minutes and M months.
var durationUnits = map[string]bool{
	"ns": true, "us": true, "ms": true, "s": true, "m": true, "h": true,
	"d": true, "w": true, "M": true, "q": true, "y": true,
}

// isDuration: a whole number and a unit, 1h or 500ms.
func isDuration(t string) bool {
	i := 0
	for i < len(t) && isDigit(t[i]) {
		i++
	}
	return i > 0 && durationUnits[t[i:]]
}

// exprParser reads one expression from a run of nodes by operator
// precedence, as the DQL reference orders it, strongest first:
//
//	negation      -x
//	multiply      * / %
//	align         @
//	add           + -
//	search        ~
//	compare       == != < <= > >=
//	in            in
//	not           not
//	and           and
//	xor           xor
//	or            or
//
// Each method reads one level and reports false when the nodes do not
// fit it. The reference does not give associativity. A run of one level
// is kept as written, operands and operators in order.
type exprParser struct {
	s     *syntax
	nodes []node
	i     int
}

// op reports the operator at the cursor when it is one of ops.
func (p *exprParser) op(ops ...string) (string, bool) {
	if p.i < len(p.nodes) && p.nodes[p.i].kind == tOp {
		for _, op := range ops {
			if p.nodes[p.i].text == op {
				return op, true
			}
		}
	}
	return "", false
}

// word reports the word operator at the cursor when it is w, in any
// case.
func (p *exprParser) word(w string) (string, bool) {
	if p.i < len(p.nodes) && p.nodes[p.i].isIdent(w) {
		return w, true
	}
	return "", false
}

// run reads operand (operator operand)* at one level.
func (p *exprParser) run(operand func() (Expr, bool), operator func() (string, bool)) (Expr, bool) {
	first, ok := operand()
	if !ok {
		return Expr{}, false
	}
	var (
		args []Expr
		ops  []string
	)
	for {
		op, ok := operator()
		if !ok {
			break
		}
		p.i++
		next, ok := operand()
		if !ok {
			return Expr{}, false
		}
		if args == nil {
			args = []Expr{first}
		}
		args, ops = append(args, next), append(ops, op)
	}
	if args == nil {
		return first, true
	}
	return Expr{Kind: KindBinary, Pos: args[0].Pos, End: args[len(args)-1].End, Ops: ops, Args: args}, true
}

// prefix reads a run of the prefix operator the cursor is on, then its
// operand.
func (p *exprParser) prefix(operator func() (string, bool), operand func() (Expr, bool)) (Expr, bool) {
	start := p.i
	var ops []string
	for {
		op, ok := operator()
		if !ok {
			break
		}
		ops = append(ops, op)
		p.i++
	}
	x, ok := operand()
	if !ok {
		return Expr{}, false
	}
	if ops == nil {
		return x, true
	}
	return Expr{Kind: KindUnary, Pos: p.nodes[start].pos, End: x.End, Ops: ops, X: &x}, true
}

func (p *exprParser) or() (Expr, bool) {
	return p.run(p.xor, func() (string, bool) { return p.word("or") })
}

func (p *exprParser) xor() (Expr, bool) {
	return p.run(p.and, func() (string, bool) { return p.word("xor") })
}

func (p *exprParser) and() (Expr, bool) {
	return p.run(p.not, func() (string, bool) { return p.word("and") })
}

func (p *exprParser) not() (Expr, bool) {
	return p.prefix(func() (string, bool) { return p.word("not") }, p.in)
}

func (p *exprParser) in() (Expr, bool) {
	return p.run(p.compare, func() (string, bool) { return p.word("in") })
}

func (p *exprParser) compare() (Expr, bool) {
	return p.run(p.search, func() (string, bool) { return p.op("==", "!=", "<", "<=", ">", ">=") })
}

func (p *exprParser) search() (Expr, bool) {
	return p.run(p.add, func() (string, bool) { return p.op("~") })
}

func (p *exprParser) add() (Expr, bool) {
	return p.run(p.align, func() (string, bool) { return p.op("+", "-") })
}

// align reads the @ level. The right side of @ is a time unit, not an
// expression. With nothing on its left, @h aligns now().
func (p *exprParser) align() (Expr, bool) {
	operand := p.multiply
	if _, ok := p.op("@"); ok {
		operand = func() (Expr, bool) {
			at := p.nodes[p.i]
			p.i++
			unit, ok := p.unit()
			if !ok {
				return Expr{}, false
			}
			return Expr{Kind: KindUnary, Pos: at.pos, End: unit.End, Ops: []string{"@"}, X: &unit}, true
		}
	}
	first := true
	return p.run(func() (Expr, bool) {
		if first {
			first = false
			return operand()
		}
		return p.unit()
	}, func() (string, bool) { return p.op("@") })
}

// unit reads what follows @: a word (h, d, w1) or a number with a unit
// (3h).
func (p *exprParser) unit() (Expr, bool) {
	if p.i >= len(p.nodes) {
		return Expr{}, false
	}
	n := p.nodes[p.i]
	switch n.kind {
	case tIdent:
		p.i++
		return Expr{Kind: KindIdentifier, Pos: n.pos, End: n.end, Name: n.text}, true
	case tNumber:
		p.i++
		return number(n), true
	}
	return Expr{}, false
}

func (p *exprParser) multiply() (Expr, bool) {
	return p.run(p.negate, func() (string, bool) { return p.op("*", "/", "%") })
}

func (p *exprParser) negate() (Expr, bool) {
	return p.prefix(func() (string, bool) { return p.op("-") }, p.postfix)
}

// postfix reads a primary and the [...] subscripts behind it. Like the
// extractor it takes a [...] for a subscript only behind a name or a
// bracket, never behind a literal.
func (p *exprParser) postfix() (Expr, bool) {
	e, ok := p.primary()
	if !ok {
		return Expr{}, false
	}
	side := e.Kind == KindIdentifier
	for n := 0; p.i < len(p.nodes) && p.nodes[p.i].isGroup('[') && isOperand(p.nodes[p.i-1]); n++ {
		if n == maxSubscripts {
			return Expr{}, false
		}
		g := p.nodes[p.i]
		p.i++
		// What left[...] and right[...] hold is a field of that side.
		sides := p.s.sides
		if side && n == 0 {
			p.s.sides = false
		}
		// The extractor reads a subscript as plain expressions: a name
		// before a colon is a field there, not a parameter name.
		x := e
		e = Expr{Kind: KindIndex, Pos: x.Pos, End: g.end, X: &x, Args: p.s.members(g, p.s.item)}
		p.s.sides = sides
	}
	return e, true
}

func (p *exprParser) primary() (Expr, bool) {
	if p.i >= len(p.nodes) {
		return Expr{}, false
	}
	n := p.nodes[p.i]
	var next node
	if p.i+1 < len(p.nodes) {
		next = p.nodes[p.i+1]
	}
	switch n.kind {
	case tString:
		p.i++
		return p.s.str(n), true
	case tNumber:
		p.i++
		return number(n), true
	case tVar:
		p.i++
		return Expr{Kind: KindVariable, Pos: n.pos, End: n.end, Name: n.text}, true
	case tQuoted:
		if n.text == "" {
			return Expr{}, false // an empty pair of backticks names nothing
		}
		p.i++
		return Expr{Kind: KindField, Pos: n.pos, End: n.end, Name: n.text}, true
	case tIdent:
		lower := strings.ToLower(n.text)
		switch lower {
		case "true", "false":
			p.i++
			return Expr{Kind: KindBoolean, Pos: n.pos, End: n.end, Text: n.text, Value: lower}, true
		case "null":
			p.i++
			return Expr{Kind: KindNull, Pos: n.pos, End: n.end, Text: n.text}, true
		case "in":
			// in(field, "a", "b") is a function. Elsewhere in is an
			// operator, and so not an operand.
			if !next.isGroup('(') {
				return Expr{}, false
			}
		case "and", "or", "xor", "not":
			return Expr{}, false
		}
		if next.isGroup('(') {
			p.i += 2
			return p.s.call(n, next), true
		}
		p.i++
		if p.s.sides && (lower == "left" || lower == "right") && next.isGroup('[') {
			return Expr{Kind: KindIdentifier, Pos: n.pos, End: n.end, Name: n.text}, true
		}
		return Expr{Kind: KindField, Pos: n.pos, End: n.end, Name: n.text}, true
	case tGroup:
		p.i++
		switch n.open {
		case '(':
			if len(n.kids) == 0 {
				return Expr{}, false
			}
			x := p.s.expr(n.kids)
			return Expr{Kind: KindGroup, Pos: n.pos, End: n.end, X: &x}, true
		case '{':
			return Expr{Kind: KindList, Pos: n.pos, End: n.end, Args: p.s.members(n, p.s.arg)}, true
		default:
			return p.s.subquery(n), true
		}
	}
	return Expr{}, false // an operator where an operand belongs
}

// call reads name(args). In a timeseries item the first argument of an
// aggregation is a metric key, read as the extractor reads it: one plain
// name, or text it does not take apart.
func (s *syntax) call(name, g node) Expr {
	e := Expr{Kind: KindCall, Pos: name.pos, End: g.end, Name: name.text}
	if len(g.kids) == 0 {
		return e
	}
	parts, at := cut(g.kids, g.pos+1)
	e.Args = make([]Expr, len(parts))
	key := s.keys[g.pos]
	for i, part := range parts {
		if len(part) == 0 {
			e.Args[i] = empty(at[i])
			continue
		}
		if !key {
			e.Args[i] = s.arg(part)
			continue
		}
		key = false // only the first argument that is not empty
		if named, _ := param(part); named != "" {
			e.Args[i] = s.arg(part)
		} else if k, plain := nameOf(s.src, part, false); plain {
			e.Args[i] = Expr{Kind: KindMetricKey, Pos: part[0].pos, End: part[0].end, Name: k}
		} else {
			e.Args[i] = s.opaque(part, reasonMetricKey)
		}
	}
	return e
}

// subquery reads a [...] execution block as a pipeline of its own.
func (s *syntax) subquery(g node) Expr {
	sides, keys := s.sides, s.keys
	s.sides, s.keys = false, nil
	cmds, ok := s.pipeline(g.kids)
	s.sides, s.keys = sides, keys
	if !ok {
		return Expr{Kind: KindOpaque, Pos: g.pos, End: g.end, Text: s.src[g.pos:g.end], Reason: reasonPipeline}
	}
	return Expr{Kind: KindSubquery, Pos: g.pos, End: g.end, Commands: cmds}
}
