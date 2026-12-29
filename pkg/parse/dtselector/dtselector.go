// Package dtselector extracts which metric keys and dimensions a Dynatrace
// metric selector reads. Metric selectors are the strings used by the
// Metrics API v2 metricSelector parameter, metric events, classic Data
// Explorer tiles and the classic SLO metricExpression.
//
// It is an extractor, not an evaluator: it never checks that a selector
// would run, only what it references. tvt uses the result to tell a metric
// or dimension that something reads from one that nothing reads, so every
// doubtful case is read as "this is used".
package dtselector

import (
	"fmt"
	"sort"
	"strings"
)

// maxSelectorBytes caps the selector text Parse reads exactly: 1 MiB, the
// same cap pkg/parse puts on query text and far past any real selector. A
// longer one is treated as one that doesn't parse.
const maxSelectorBytes = 1 << 20

// maxDepth bounds nesting: parenthesised expressions, and calls inside
// transformation arguments (filter(and(or(...)))), each counted on their
// own. A selector nested deeper is treated as one that doesn't parse.
const maxDepth = 64

// Result is what one selector string references.
type Result struct {
	// Metrics has one entry per metric key, sorted by key. A key that
	// appears more than once (as in a ratio) is merged into one entry.
	Metrics []Metric
}

// Metric is one metric key and the dimensions the selector depends on.
// Every slice is sorted and has no duplicates; an empty one is nil.
type Metric struct {
	// Key is the full metric key including its prefix, with any section
	// quoting removed: "builtin:host.cpu.usage", "custom.5xx_errors".
	Key string
	// Filtered are the dimension keys the selector tests or orders by:
	// filter() conditions, partition() dimension conditions and
	// sort(dimension(...)).
	Filtered []string
	// SplitBy are the dimension keys named in splitBy().
	SplitBy []string
	// Merged are the dimension keys named in merge(). The selector
	// aggregates them away, so on their own they are not a read.
	Merged []string
	// Created are dimension keys partition() adds to the result. A later
	// splitBy can name one; it need not exist on the stored metric.
	Created []string
	// AllDims: the result may depend on every dimension of the metric, so
	// dropping any of them can change it. Set when some occurrence of the
	// key has no splitBy, or is an operand of arithmetic before one is
	// applied (operands are paired by their dimensions), and for every
	// metric of a selector that didn't parse. A merge() alone does not
	// clear it: the dimensions merge() doesn't name still reach the
	// result. splitBy() with no arguments clears it and leaves SplitBy
	// empty: every dimension is aggregated away.
	AllDims bool
	// EntitySelectors are the entitySelector("...") strings used in
	// filter in() conditions, with the tilde escaping removed. Which
	// series pass depends on entity attributes, not on the metric alone.
	EntitySelectors []string
}

// Parse reads a metric selector and returns what it references: several
// comma-separated selectors, arithmetic between selectors and numbers,
// and transformation chains on a key or on a parenthesised expression.
//
// Unparseable is never "no reader". When the selector can't be read
// (syntax error, unknown transformation or filter condition, over 1 MiB,
// nested too deep), Parse returns a non-nil error and a best-effort
// Result holding every token that looks like a metric key, each with
// AllDims set. Callers must treat those as assumed readers of the metric
// and all its dimensions, not discard them. The best-effort Result is
// empty only when the text holds nothing that could be a key.
//
// The output is deterministic and Parse does not panic on any input.
func Parse(selector string) (Result, error) {
	if len(selector) > maxSelectorBytes {
		err := fmt.Errorf("dtselector: selector is %d bytes, over the %d-byte limit", len(selector), maxSelectorBytes)
		return bestEffort(selector), err
	}
	p := parser{s: selector}
	if err := p.parse(); err != nil {
		return bestEffort(selector), fmt.Errorf("dtselector: %w", err)
	}
	return p.result(), nil
}

// transformations are the transformation names Parse accepts after a
// colon. An unknown name is a parse error, so a transformation added to
// the language later reads as assumed instead of being guessed at.
var transformations = map[string]bool{
	// aggregations
	"auto": true, "avg": true, "count": true, "max": true, "median": true,
	"min": true, "percentile": true, "sum": true, "value": true, "histogram": true,
	// dimension handling
	"splitBy": true, "merge": true, "filter": true, "names": true, "parents": true,
	"partition": true, "sort": true, "limit": true,
	// value handling
	"default": true, "delta": true, "fold": true, "last": true, "lastReal": true,
	"rate": true, "rollup": true, "smooth": true, "timeshift": true,
	"setUnit": true, "toUnit": true,
}

// keyPrefixes are the words that, before a colon, belong to the metric
// key instead of starting a transformation chain.
var keyPrefixes = map[string]bool{
	"builtin": true, "ext": true, "func": true, "calc": true,
	"dsfm": true, "isfm": true,
}

// node is one transformation argument: a quoted string, a bare word
// (avg, descending, -1d, an unquoted dimension key) or a call.
type node struct {
	text   string
	quoted bool
	call   bool
	args   []node
	// pos and end are the argument's byte offsets in the selector.
	pos, end int
}

// transform is one :name or :name(args) step of a chain.
type transform struct {
	name string
	args []node
	// pos is the offset of the colon, end the offset just past the name
	// or its closing parenthesis.
	pos, end int
}

type set map[string]struct{}

func (s *set) add(v string) {
	if *s == nil {
		*s = set{}
	}
	(*s)[v] = struct{}{}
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

// occurrence is one place a metric key (or a key group) is written.
type occurrence struct {
	keys                                       []string
	filtered, splitBy, merged, created, entity set
	// split: a splitBy applies to this occurrence.
	split bool
	// all: every dimension is read whatever comes later (see AllDims).
	all bool
}

// group is an open parenthesis: the first occurrence inside it and
// whether it holds arithmetic.
type group struct {
	start int
	arith bool
}

type parser struct {
	s    string
	i    int
	occs []*occurrence
	// loose are the parts of a hyphenated bare key (see key).
	loose set
	// tree is set by ParseTree: the parser then also keeps the syntax
	// tree of what it reads, in frames (see tree.go). It reads a selector
	// the same way with or without it.
	tree   bool
	frames []frame
}

func (p *parser) errorf(format string, args ...any) error {
	return fmt.Errorf("offset %d: %s", p.i, fmt.Sprintf(format, args...))
}

// parse reads the whole selector. It keeps its own stack of open
// parentheses, so expression nesting never grows the Go stack.
func (p *parser) parse() error {
	var stack []group
	p.treeOpen(-1)
	wantOperand := true
	for {
		p.skipSpace()
		if p.i >= len(p.s) {
			break
		}
		c := p.s[p.i]
		if wantOperand {
			switch {
			case c == '(':
				if len(stack) >= maxDepth {
					return p.errorf("parentheses nested deeper than %d", maxDepth)
				}
				stack = append(stack, group{start: len(p.occs)})
				p.treeOpen(p.i)
				p.i++
			case c == '-':
				// negation
				p.treeNegate(p.i)
				p.i++
			case isDigit(c) || c == '.':
				start := p.i
				if err := p.number(); err != nil {
					return err
				}
				p.treeNumber(start)
				wantOperand = false
			case isLetter(c) || c == '"':
				start := p.i
				keys, parts, err := p.key()
				if err != nil {
					return err
				}
				end := p.i
				chain, err := p.chain()
				if err != nil {
					return err
				}
				o := &occurrence{keys: keys}
				if err := o.apply(chain); err != nil {
					return err
				}
				p.occs = append(p.occs, o)
				p.treeMetric(start, end, keys, parts, chain)
				wantOperand = false
			default:
				return p.errorf("expected a metric key, a number or '(', got %q", c)
			}
			continue
		}
		switch c {
		case '+', '-', '*', '/':
			if len(stack) > 0 {
				stack[len(stack)-1].arith = true
			}
			p.treeOperator(c)
			p.i++
			wantOperand = true
		case ',':
			p.treeComma()
			p.i++
			wantOperand = true
		case ')':
			if len(stack) == 0 {
				return p.errorf("')' without a matching '('")
			}
			g := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			p.i++
			end := p.i
			chain, err := p.chain()
			if err != nil {
				return err
			}
			inner := p.occs[g.start:]
			for _, o := range inner {
				// Arithmetic pairs its operands by their dimensions
				// before the chain on the parenthesis runs, so a
				// splitBy out here comes too late to narrow them.
				if g.arith && len(inner) > 1 && !o.split {
					o.all = true
				}
				if err := o.apply(chain); err != nil {
					return err
				}
			}
			p.treeClose(end, chain)
		default:
			return p.errorf("expected an operator, ',' or ')', got %q", c)
		}
	}
	switch {
	case strings.TrimSpace(p.s) == "":
		return fmt.Errorf("empty selector")
	case wantOperand:
		return p.errorf("selector ends where a metric key or number was expected")
	case len(stack) > 0:
		return p.errorf("%d unclosed '('", len(stack))
	case len(p.occs) == 0:
		return fmt.Errorf("selector has no metric key")
	}
	return nil
}

// result merges the occurrences by key.
func (p *parser) result() Result {
	byKey := map[string]*occurrence{}
	for _, o := range p.occs {
		for _, k := range o.keys {
			m := byKey[k]
			if m == nil {
				m = &occurrence{}
				byKey[k] = m
			}
			for _, pair := range [][2]*set{
				{&m.filtered, &o.filtered}, {&m.splitBy, &o.splitBy}, {&m.merged, &o.merged},
				{&m.created, &o.created}, {&m.entity, &o.entity},
			} {
				for v := range *pair[1] {
					pair[0].add(v)
				}
			}
			m.all = m.all || o.all || !o.split
		}
	}
	for k := range p.loose {
		if byKey[k] == nil {
			byKey[k] = &occurrence{}
		}
		byKey[k].all = true
	}
	keys := make([]string, 0, len(byKey))
	for k := range byKey {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := Result{Metrics: make([]Metric, 0, len(keys))}
	for _, k := range keys {
		m := byKey[k]
		out.Metrics = append(out.Metrics, Metric{
			Key:             k,
			Filtered:        m.filtered.sorted(),
			SplitBy:         m.splitBy.sorted(),
			Merged:          m.merged.sorted(),
			Created:         m.created.sorted(),
			AllDims:         m.all,
			EntitySelectors: m.entity.sorted(),
		})
	}
	return out
}

func (p *parser) skipSpace() {
	for p.i < len(p.s) {
		switch p.s[p.i] {
		case ' ', '\t', '\n', '\r':
			p.i++
		default:
			return
		}
	}
}

// number reads a numeric operand: 100, 0.5, .5, 1e3.
func (p *parser) number() error {
	start := p.i
	digits := 0
	for p.i < len(p.s) && isDigit(p.s[p.i]) {
		p.i++
		digits++
	}
	if p.i < len(p.s) && p.s[p.i] == '.' {
		p.i++
		for p.i < len(p.s) && isDigit(p.s[p.i]) {
			p.i++
			digits++
		}
	}
	if digits == 0 {
		return p.errorf("expected a number")
	}
	if p.i < len(p.s) && (p.s[p.i] == 'e' || p.s[p.i] == 'E') {
		j := p.i + 1
		if j < len(p.s) && (p.s[j] == '+' || p.s[j] == '-') {
			j++
		}
		if j < len(p.s) && isDigit(p.s[j]) {
			for j < len(p.s) && isDigit(p.s[j]) {
				j++
			}
			p.i = j
		}
	}
	if p.i < len(p.s) && (isWord(p.s[p.i]) || p.s[p.i] == '.' || p.s[p.i] == '"') {
		// 5xx.errors: a key section that starts with a digit has to be
		// quoted, so this is neither a number nor a key.
		return p.errorf("number %q runs into %q", p.s[start:p.i], p.s[p.i])
	}
	return nil
}

// key reads a metric key at p.i: an optional prefix (builtin:), then
// sections separated by dots, any of them quoted. It returns more than
// one key for a group, builtin:host.cpu.(idle,user).
//
// A hyphen is part of a bare section when a letter, digit or underscore
// follows it. That makes a-b one key, though it could also be a
// subtraction written without spaces, so the parts (a and b) are recorded
// as loose keys and reported as reading every dimension. key returns them
// as its second value, in the order written.
func (p *parser) key() (keys, parts []string, err error) {
	start := p.i
	var prefix string
	if j := p.wordEnd(p.i); j < len(p.s) && p.s[j] == ':' && keyPrefixes[p.s[p.i:j]] {
		prefix = p.s[p.i : j+1]
		p.i = j + 1
	}
	path, quoted, err := p.path()
	if err != nil {
		return nil, nil, err
	}
	if p.i < len(p.s) && p.s[p.i] == '(' && strings.HasSuffix(path, ".") {
		// key group
		p.i++
		for {
			p.skipSpace()
			tail, _, err := p.path()
			if err != nil {
				return nil, nil, err
			}
			if strings.HasSuffix(tail, ".") {
				return nil, nil, p.errorf("metric key ends with '.'")
			}
			keys = append(keys, prefix+path+tail)
			p.skipSpace()
			if p.i >= len(p.s) {
				return nil, nil, p.errorf("unclosed '(' in a metric key group")
			}
			switch p.s[p.i] {
			case ',':
				p.i++
				continue
			case ')':
				p.i++
				return keys, nil, nil
			}
			return nil, nil, p.errorf("expected ',' or ')' in a metric key group, got %q", p.s[p.i])
		}
	}
	if strings.HasSuffix(path, ".") {
		return nil, nil, p.errorf("metric key ends with '.'")
	}
	if raw := p.s[start:p.i]; !quoted && strings.Contains(raw, "-") {
		var seen set
		for _, part := range strings.Split(raw, "-") {
			if part = strings.Trim(part, "."); part != "" && isLetter(part[0]) {
				p.loose.add(part)
				if _, dup := seen[part]; p.tree && !dup {
					seen.add(part)
					parts = append(parts, part)
				}
			}
		}
	}
	return []string{prefix + path}, parts, nil
}

// path reads dot-separated key sections and returns them with quoting
// removed. It stops after a dot that is followed by '(' (a key group),
// leaving the dot at the end of what it returns.
func (p *parser) path() (text string, quoted bool, err error) {
	var b strings.Builder
	for {
		switch {
		case p.i < len(p.s) && p.s[p.i] == '"':
			s, err := p.str()
			if err != nil {
				return "", false, err
			}
			if s == "" {
				return "", false, p.errorf("empty metric key section")
			}
			b.WriteString(s)
			quoted = true
		case p.i < len(p.s) && isWord(p.s[p.i]):
			j := p.wordEnd(p.i)
			b.WriteString(p.s[p.i:j])
			p.i = j
		default:
			return "", false, p.errorf("expected a metric key section")
		}
		if p.i >= len(p.s) || p.s[p.i] != '.' {
			return b.String(), quoted, nil
		}
		b.WriteByte('.')
		p.i++
		if p.i < len(p.s) && p.s[p.i] == '(' {
			return b.String(), quoted, nil
		}
	}
}

// wordEnd returns the end of the bare key section starting at i.
func (p *parser) wordEnd(i int) int {
	for i < len(p.s) {
		c := p.s[i]
		if isWord(c) || (c == '-' && i+1 < len(p.s) && isWord(p.s[i+1])) {
			i++
			continue
		}
		break
	}
	return i
}

// str reads the quoted string at p.i and returns its content. Inside a
// string a tilde escapes the next character (~" and ~~).
func (p *parser) str() (string, error) {
	start := p.i
	end, ok := stringEnd(p.s, start)
	if !ok {
		return "", p.errorf("unterminated string")
	}
	p.i = end
	return unescape(p.s[start+1 : end-1]), nil
}

// stringEnd returns the offset just past the string that starts at
// s[i] == '"', and false when it never closes.
func stringEnd(s string, i int) (int, bool) {
	for j := i + 1; j < len(s); j++ {
		switch s[j] {
		case '~':
			j++
		case '"':
			return j + 1, true
		}
	}
	return 0, false
}

func unescape(s string) string {
	if !strings.Contains(s, "~") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '~' && i+1 < len(s) {
			i++
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// chain reads the :transformation steps that follow a key or a closing
// parenthesis. Whitespace, line breaks included, may precede a colon.
func (p *parser) chain() ([]transform, error) {
	var out []transform
	for {
		p.skipSpace()
		if p.i >= len(p.s) || p.s[p.i] != ':' {
			return out, nil
		}
		colon := p.i
		p.i++
		p.skipSpace()
		start := p.i
		for p.i < len(p.s) && isWord(p.s[p.i]) {
			p.i++
		}
		name := p.s[start:p.i]
		if !transformations[name] {
			p.i = start
			return nil, p.errorf("unknown transformation %q", name)
		}
		t := transform{name: name, pos: colon}
		if p.i < len(p.s) && p.s[p.i] == '(' {
			args, err := p.args(1)
			if err != nil {
				return nil, err
			}
			t.args = args
		}
		t.end = p.i
		out = append(out, t)
	}
}

// args reads the parenthesised argument list at p.i. depth is how many
// lists are open, this one included.
func (p *parser) args(depth int) ([]node, error) {
	if depth > maxDepth {
		return nil, p.errorf("arguments nested deeper than %d", maxDepth)
	}
	p.i++
	var out []node
	p.skipSpace()
	if p.i < len(p.s) && p.s[p.i] == ')' {
		p.i++
		return out, nil
	}
	for {
		p.skipSpace()
		n, err := p.arg(depth)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
		p.skipSpace()
		if p.i >= len(p.s) {
			return nil, p.errorf("unclosed '(' in transformation arguments")
		}
		switch p.s[p.i] {
		case ',':
			p.i++
		case ')':
			p.i++
			return out, nil
		default:
			return nil, p.errorf("expected ',' or ')' in transformation arguments, got %q", p.s[p.i])
		}
	}
}

func (p *parser) arg(depth int) (node, error) {
	start := p.i
	if p.i < len(p.s) && p.s[p.i] == '"' {
		s, err := p.str()
		return node{text: s, quoted: true, pos: start, end: p.i}, err
	}
	for p.i < len(p.s) && !strings.ContainsRune("(),\" \t\r\n", rune(p.s[p.i])) {
		p.i++
	}
	if p.i == start {
		return node{}, p.errorf("expected an argument")
	}
	n := node{text: p.s[start:p.i], pos: start, end: p.i}
	if p.i < len(p.s) && p.s[p.i] == '(' {
		args, err := p.args(depth + 1)
		if err != nil {
			return node{}, err
		}
		n.call, n.args, n.end = true, args, p.i
	}
	return n, nil
}

// apply records what a transformation chain reads, left to right.
func (o *occurrence) apply(chain []transform) error {
	for _, t := range chain {
		switch t.name {
		case "splitBy":
			o.split = true
			if err := addDims(&o.splitBy, t.name, t.args); err != nil {
				return err
			}
		case "merge":
			if err := addDims(&o.merged, t.name, t.args); err != nil {
				return err
			}
		case "filter":
			for _, a := range t.args {
				if err := o.condition(a); err != nil {
					return err
				}
			}
		case "sort":
			for _, a := range t.args {
				if a.call && a.text == "dimension" {
					if err := addDims(&o.filtered, "sort dimension", a.args[:min(1, len(a.args))]); err != nil {
						return err
					}
				}
			}
		case "partition":
			if len(t.args) == 0 {
				return fmt.Errorf("partition needs a dimension key")
			}
			if err := addDims(&o.created, t.name, t.args[:1]); err != nil {
				return err
			}
			for _, a := range t.args[1:] {
				// value("name", lt(200)) reads no dimension.
				if !a.call || a.text != "dimension" || len(a.args) != 2 {
					continue
				}
				if c := a.args[1]; c.call || c.text != "otherwise" {
					if err := o.condition(c); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

// condition records the dimension keys a filter condition tests. An
// unknown condition is an error: it could read a dimension.
func (o *occurrence) condition(n node) error {
	if !n.call {
		return fmt.Errorf("filter condition %q is not a call", n.text)
	}
	switch n.text {
	case "eq", "ne", "prefix", "suffix", "contains":
		if len(n.args) != 2 {
			return fmt.Errorf("filter condition %s takes a dimension key and a value", n.text)
		}
		return addDims(&o.filtered, n.text, n.args[:1])
	case "in":
		if len(n.args) != 2 {
			return fmt.Errorf("filter condition in takes a dimension key and an entitySelector")
		}
		sel := n.args[1]
		if !sel.call || sel.text != "entitySelector" || len(sel.args) != 1 || !sel.args[0].quoted {
			return fmt.Errorf("filter condition in: expected entitySelector(\"...\")")
		}
		o.entity.add(sel.args[0].text)
		return addDims(&o.filtered, n.text, n.args[:1])
	case "existsKey", "remainder":
		if len(n.args) != 1 {
			return fmt.Errorf("filter condition %s takes a dimension key", n.text)
		}
		return addDims(&o.filtered, n.text, n.args)
	case "series":
		// series(avg, gt(5)) tests values, not dimensions.
		return nil
	case "and", "or", "not":
		if len(n.args) == 0 {
			return fmt.Errorf("filter condition %s has no conditions", n.text)
		}
		for _, a := range n.args {
			if err := o.condition(a); err != nil {
				return err
			}
		}
		return nil
	}
	return fmt.Errorf("unknown filter condition %q", n.text)
}

// addDims adds dimension-key arguments, quoted or bare, to a set.
func addDims(to *set, where string, args []node) error {
	for _, a := range args {
		if a.call || a.text == "" {
			return fmt.Errorf("%s: expected a dimension key, got %q", where, a.text)
		}
		to.add(a.text)
	}
	return nil
}

func isDigit(c byte) bool  { return '0' <= c && c <= '9' }
func isLetter(c byte) bool { return c == '_' || ('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z') }
func isWord(c byte) bool   { return isLetter(c) || isDigit(c) }
