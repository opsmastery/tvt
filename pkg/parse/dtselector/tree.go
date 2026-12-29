package dtselector

import "fmt"

// The node kinds of a selector's syntax tree. Kind in Expr and Arg holds
// one of these, and says which of the other fields are set.
const (
	// Expr kinds.

	// KindMetric is a metric key, or a key group, with its transformation
	// chain: Keys, Hyphenated and Transforms.
	KindMetric = "metric"
	// KindGroup is a parenthesised expression with the chain that follows
	// the closing parenthesis: Args (more than one for a comma-separated
	// list) and Transforms.
	KindGroup = "group"
	// KindUnary is negation: Ops holds one "-" per minus sign, X the
	// operand.
	KindUnary = "unary"
	// KindBinary is a run of operators of one precedence level, either
	// * and / or + and -: Args are the operands in source order and
	// Ops[i] stands between Args[i] and Args[i+1].
	KindBinary = "binary"

	// Kinds shared by Expr and Arg.

	// KindNumber is a number, as written, in Text.
	KindNumber = "number"

	// Arg kinds.

	// KindString is a quoted string: Value is its content with the tilde
	// escaping removed, Text the string as written with its quotes.
	KindString = "string"
	// KindDuration is a whole number and a time unit (5m, -1d), as
	// written, in Text.
	KindDuration = "duration"
	// KindIdentifier is a bare word, as written, in Text: an unquoted
	// dimension key, an aggregation name, a keyword such as descending.
	KindIdentifier = "identifier"
	// KindCall is a name with arguments in parentheses, such as
	// eq("a","b") or value(avg,descending): Name and Args.
	KindCall = "call"
	// KindOpaque is a bare word that is none of the above. Text holds it
	// as written. The parser accepted it and does not know what it is.
	KindOpaque = "opaque"
)

// Tree is the syntax tree of a metric selector string: what Parse read,
// with its structure kept. See ParseTree.
type Tree struct {
	// Selectors are the comma-separated expressions at the top level, in
	// source order. A selector string that parses has at least one.
	Selectors []Expr `json:"selectors"`
}

// Expr is one node of a selector expression. Kind says what it is and
// which fields are set; a field that does not apply is left at its zero
// value and is not written to JSON.
type Expr struct {
	// Kind is KindMetric, KindNumber, KindGroup, KindUnary or KindBinary.
	Kind string `json:"kind"`
	// Pos and End are byte offsets into the selector string: the node is
	// selector[Pos:End], transformation chain included.
	Pos int `json:"pos"`
	End int `json:"end"`
	// Keys are the metric keys of a KindMetric node, with their prefix
	// and with section quoting removed, as Metric.Key has them. There is
	// one unless the node is a key group: builtin:host.cpu.(idle,user)
	// gives two.
	Keys []string `json:"keys,omitempty"`
	// Hyphenated is set on a KindMetric node whose bare key holds a
	// hyphen followed by a letter, digit or underscore. Parse reads a-b
	// as one key, though it could be a subtraction written without
	// spaces. These are the parts that would be keys of their own if it
	// is, in source order. Parse reports each of them as a metric too.
	Hyphenated []string `json:"hyphenated,omitempty"`
	// Transforms is the transformation chain of a KindMetric or KindGroup
	// node, in source order.
	Transforms []Transform `json:"transforms,omitempty"`
	// Text is a KindNumber node as written: 100, 0.5, .5, 1.5e3.
	Text string `json:"text,omitempty"`
	// Ops are the operators of a KindUnary or KindBinary node.
	Ops []string `json:"ops,omitempty"`
	// X is the operand of a KindUnary node.
	X *Expr `json:"x,omitempty"`
	// Args are the operands of a KindBinary node, or the members of a
	// KindGroup node.
	Args []Expr `json:"args,omitempty"`
}

// Transform is one step of a transformation chain: :name or :name(args).
type Transform struct {
	// Name is the transformation name: splitBy, filter, avg, rate.
	Name string `json:"name"`
	// Pos is the offset of the colon, End the offset just past the name
	// or its closing parenthesis.
	Pos int `json:"pos"`
	End int `json:"end"`
	// Args are the arguments in source order. :splitBy and :splitBy()
	// both have none.
	Args []Arg `json:"args,omitempty"`
}

// Arg is one argument of a transformation or of a call inside one.
type Arg struct {
	// Kind is KindString, KindNumber, KindDuration, KindIdentifier,
	// KindCall or KindOpaque.
	Kind string `json:"kind"`
	// Pos and End are byte offsets into the selector string.
	Pos int `json:"pos"`
	End int `json:"end"`
	// Text is the argument as written, for every kind but KindCall. A
	// string keeps its quotes and escapes here.
	Text string `json:"text,omitempty"`
	// Value is the content of a KindString argument, unescaped.
	Value string `json:"value,omitempty"`
	// Name is the name of a KindCall argument: eq, entitySelector, value.
	Name string `json:"name,omitempty"`
	// Args are the arguments of a KindCall argument.
	Args []Arg `json:"args,omitempty"`
}

// ParseTree reads a metric selector and returns its syntax tree: each
// metric key with its transformation chain and arguments in source order,
// numbers, parentheses, and arithmetic grouped by precedence.
//
// It is the same parser as Parse, in the same pass, so the two never read
// a selector differently. ParseTree returns an error for exactly the
// selectors Parse returns an error for, with the same text, and then no
// tree: a selector the parser can't read has no structure to export. Use
// Parse for the best-effort list of keys in that case.
//
// Precedence follows the metric expression reference: a transformation
// chain binds to its key or parenthesis first, then negation, then * and
// /, then + and -. A run of operators of one level is one KindBinary
// node, so a long sum is flat, not nested: a tree nests only as deep as
// the selector's own parentheses.
//
// The parser checks transformation names, filter conditions and the
// dimension keys of splitBy, merge and partition, and nothing else about
// arguments: :limit(abc) parses. Arguments are exported as written, with
// their kind.
//
// The output is deterministic and ParseTree does not panic on any input.
func ParseTree(selector string) (*Tree, error) {
	if len(selector) > maxSelectorBytes {
		return nil, fmt.Errorf("dtselector: selector is %d bytes, over the %d-byte limit", len(selector), maxSelectorBytes)
	}
	p := parser{s: selector, tree: true}
	if err := p.parse(); err != nil {
		return nil, fmt.Errorf("dtselector: %w", err)
	}
	return &Tree{Selectors: p.frames[0].finish()}, nil
}

// Walk calls visit for every expression node of the tree, a node before
// its operands, in source order. It does not visit transformation
// arguments: those hang off the node passed to visit.
func (t *Tree) Walk(visit func(*Expr)) {
	if t == nil {
		return
	}
	for i := range t.Selectors {
		walk(&t.Selectors[i], visit)
	}
}

func walk(e *Expr, visit func(*Expr)) {
	visit(e)
	if e.X != nil {
		walk(e.X, visit)
	}
	for i := range e.Args {
		walk(&e.Args[i], visit)
	}
}

// frame is the tree under construction inside one pair of parentheses,
// or at the top level. parse feeds it operands and operators as it meets
// them, and never recurses: the frames are a stack beside its own.
type frame struct {
	// open is the offset of the opening parenthesis, -1 at the top level.
	open int
	// done are the finished comma-separated members.
	done []Expr
	// sum and prod are the operands read so far of the current + - run
	// and of the current * / run inside it, with the operators between.
	sum, prod       []Expr
	sumOps, prodOps []string
	// neg counts the minus signs waiting for the next operand, the first
	// of them at negPos.
	neg, negPos int
}

func (p *parser) top() *frame { return &p.frames[len(p.frames)-1] }

// The tree* methods are what parse calls as it reads. Each does nothing
// unless the tree was asked for, so Parse pays nothing for it, and none
// of them can fail or move the parser: the tree never changes what is
// read.

// treeOpen starts a frame: at an opening parenthesis, or with -1 for the
// top level.
func (p *parser) treeOpen(pos int) {
	if p.tree {
		p.frames = append(p.frames, frame{open: pos})
	}
}

func (p *parser) treeNegate(pos int) {
	if p.tree {
		p.top().negate(pos)
	}
}

// treeNumber adds the number that starts at start and ends at p.i.
func (p *parser) treeNumber(start int) {
	if p.tree {
		p.top().operand(Expr{Kind: KindNumber, Pos: start, End: p.i, Text: p.s[start:p.i]})
	}
}

// treeMetric adds the key or key group at s[start:end] with its chain.
func (p *parser) treeMetric(start, end int, keys, parts []string, chain []transform) {
	if p.tree {
		p.top().operand(Expr{
			Kind: KindMetric, Pos: start, End: chainEnd(chain, end),
			Keys: keys, Hyphenated: parts, Transforms: p.transforms(chain),
		})
	}
}

func (p *parser) treeOperator(c byte) {
	if p.tree {
		p.top().operator(c)
	}
}

func (p *parser) treeComma() {
	if p.tree {
		p.top().comma()
	}
}

// treeClose ends the innermost frame at a closing parenthesis, whose end
// is end, and adds it to the frame around it with the chain that follows.
func (p *parser) treeClose(end int, chain []transform) {
	if !p.tree {
		return
	}
	f := p.frames[len(p.frames)-1]
	p.frames = p.frames[:len(p.frames)-1]
	p.top().operand(Expr{
		Kind: KindGroup, Pos: f.open, End: chainEnd(chain, end),
		Args: f.finish(), Transforms: p.transforms(chain),
	})
}

func (f *frame) negate(pos int) {
	if f.neg == 0 {
		f.negPos = pos
	}
	f.neg++
}

// operand adds a finished operand. Negation binds tighter than any
// operator, so the waiting minus signs wrap it first.
func (f *frame) operand(e Expr) {
	if f.neg > 0 {
		ops := make([]string, f.neg)
		for i := range ops {
			ops[i] = "-"
		}
		x := e
		e = Expr{Kind: KindUnary, Pos: f.negPos, End: x.End, Ops: ops, X: &x}
		f.neg = 0
	}
	f.prod = append(f.prod, e)
}

func (f *frame) operator(c byte) {
	if c == '*' || c == '/' {
		f.prodOps = append(f.prodOps, string(c))
		return
	}
	f.sum = append(f.sum, fold(f.prod, f.prodOps))
	f.sumOps = append(f.sumOps, string(c))
	f.prod, f.prodOps = nil, nil
}

// comma ends the current member. parse calls it, and finish, only right
// after an operand, so there is always one to fold.
func (f *frame) comma() {
	f.sum = append(f.sum, fold(f.prod, f.prodOps))
	f.done = append(f.done, fold(f.sum, f.sumOps))
	f.sum, f.sumOps, f.prod, f.prodOps = nil, nil, nil, nil
}

func (f *frame) finish() []Expr {
	f.comma()
	return f.done
}

// fold turns the operands of one precedence level into a node: the
// operand itself when there is one, a KindBinary node otherwise.
func fold(args []Expr, ops []string) Expr {
	switch len(args) {
	case 0:
		return Expr{} // not reached: see comma
	case 1:
		return args[0]
	}
	return Expr{Kind: KindBinary, Pos: args[0].Pos, End: args[len(args)-1].End, Ops: ops, Args: args}
}

// chainEnd is where a node ends: after its last transformation, or at
// end when it has none.
func chainEnd(chain []transform, end int) int {
	if len(chain) > 0 {
		return chain[len(chain)-1].end
	}
	return end
}

func (p *parser) transforms(chain []transform) []Transform {
	if len(chain) == 0 {
		return nil
	}
	out := make([]Transform, len(chain))
	for i, t := range chain {
		out[i] = Transform{Name: t.name, Pos: t.pos, End: t.end, Args: p.exportArgs(t.args)}
	}
	return out
}

// exportArgs recurses as deep as the arguments nest, which args bounds at
// maxDepth.
func (p *parser) exportArgs(nodes []node) []Arg {
	if len(nodes) == 0 {
		return nil
	}
	out := make([]Arg, len(nodes))
	for i, n := range nodes {
		a := Arg{Pos: n.pos, End: n.end}
		switch {
		case n.quoted:
			a.Kind, a.Text, a.Value = KindString, p.s[n.pos:n.end], n.text
		case n.call:
			a.Kind, a.Name, a.Args = KindCall, n.text, p.exportArgs(n.args)
		default:
			a.Kind, a.Text = wordKind(n.text), n.text
		}
		out[i] = a
	}
	return out
}

// wordKind classifies a bare word. What it can't place is KindOpaque,
// never a guess.
func wordKind(w string) string {
	switch {
	case isNumberWord(w):
		return KindNumber
	case isDurationWord(w):
		return KindDuration
	case isIdentifierWord(w):
		return KindIdentifier
	}
	return KindOpaque
}

// isNumberWord: an optional sign, digits with an optional fraction, an
// optional exponent. 10, 99.9, -5, .5, 1e3.
func isNumberWord(w string) bool {
	i := 0
	if i < len(w) && (w[i] == '-' || w[i] == '+') {
		i++
	}
	digits := 0
	for i < len(w) && isDigit(w[i]) {
		i++
		digits++
	}
	if i < len(w) && w[i] == '.' {
		i++
		for i < len(w) && isDigit(w[i]) {
			i++
			digits++
		}
	}
	if digits == 0 {
		return false
	}
	if i < len(w) && (w[i] == 'e' || w[i] == 'E') {
		i++
		if i < len(w) && (w[i] == '-' || w[i] == '+') {
			i++
		}
		exp := 0
		for i < len(w) && isDigit(w[i]) {
			i++
			exp++
		}
		if exp == 0 {
			return false
		}
	}
	return i == len(w)
}

// isDurationWord: an optional minus, a whole number and one of the units
// the selector reference lists for rate, rollup and timeshift.
func isDurationWord(w string) bool {
	w = trimMinus(w)
	if len(w) < 2 {
		return false
	}
	for i := 0; i < len(w)-1; i++ {
		if !isDigit(w[i]) {
			return false
		}
	}
	switch w[len(w)-1] {
	case 's', 'm', 'h', 'd', 'w', 'M', 'y':
		return true
	}
	return false
}

func trimMinus(w string) string {
	if len(w) > 0 && w[0] == '-' {
		return w[1:]
	}
	return w
}

// isIdentifierWord: a letter or underscore, then letters, digits and
// _ . - : (dt.entity.host, avg, MegaByte).
func isIdentifierWord(w string) bool {
	if w == "" || !isLetter(w[0]) {
		return false
	}
	for i := 1; i < len(w); i++ {
		c := w[i]
		if !isWord(c) && c != '.' && c != '-' && c != ':' {
			return false
		}
	}
	return true
}
