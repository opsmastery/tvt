package parse

import (
	"slices"
	"strconv"
	"strings"

	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"
)

// AlertExpr is a parsed PromQL alert expression, to compare with others.
type AlertExpr struct {
	expr parser.Expr
	// Metrics are the metric names it reads, sorted and joined: only
	// alerts with equal Metrics can overlap.
	Metrics string
}

// ParseAlert parses a PromQL alert expression for Narrows. It returns
// false for one that doesn't parse, or with a selector that names no
// single metric.
func ParseAlert(expr string) (AlertExpr, bool) {
	if len(expr) > maxQueryBytes {
		return AlertExpr{}, false
	}
	e, err := parser.NewParser(parser.Options{EnableExperimentalFunctions: true}).ParseExpr(expr)
	if err != nil {
		return AlertExpr{}, false
	}
	var names []string
	ok := true
	parser.Inspect(e, func(n parser.Node, _ []parser.Node) error {
		if vs, is := n.(*parser.VectorSelector); is {
			name := ""
			for _, m := range vs.LabelMatchers {
				if m.Name == labels.MetricName && m.Type == labels.MatchEqual {
					name = m.Value
				}
			}
			ok = ok && name != ""
			names = append(names, name)
		}
		return nil
	})
	if !ok || len(names) == 0 {
		return AlertExpr{}, false
	}
	slices.Sort(names)
	return AlertExpr{expr: e, Metrics: strings.Join(slices.Compact(names), ",")}, true
}

// Narrows reports whether specific is wildcard with extra label matchers,
// so that both can fire for the same target, and returns those extra
// matchers. The two must have the same shape: metrics, functions,
// operators, aggregations and comparison direction. Only thresholds and
// range windows may differ. The label an extra matcher is on must still be
// on the wildcard's result, since a sum over every queue is not an alert
// on one queue.
//
// It errs toward false: a pair it can't line up exactly isn't reported.
func Narrows(wildcard, specific AlertExpr) ([]Narrowing, bool) {
	c := narrower{}
	if !c.same(wildcard.expr, specific.expr) || len(c.extra) == 0 {
		return nil, false
	}
	for _, g := range c.groupings {
		if !slices.Equal(c.dropExtra(g[0]), c.dropExtra(g[1])) {
			return nil, false
		}
	}
	for _, x := range c.extra {
		if !keepsLabel(wildcard.expr, x.Name) {
			return nil, false
		}
	}
	out := make([]Narrowing, 0, len(c.extra))
	for _, m := range c.extra {
		out = append(out, Narrowing{Matcher: matcherText(m), Exclude: matcherText(inverse(m))})
	}
	return out, true
}

// Narrowing is one matcher the specific alert has and the wildcard
// doesn't, and the matcher that excludes what it selects.
type Narrowing struct {
	Matcher string // queue="payments"
	Exclude string // queue!="payments"
}

type narrower struct {
	seen  bool
	extra []*labels.Matcher
	// groupings are the by() lists that differ between the two, which is
	// fine only for the extra labels.
	groupings [][2][]string
}

func (c *narrower) same(w, s parser.Expr) bool {
	w, s = unparen(w), unparen(s)
	switch w := w.(type) {
	case *parser.NumberLiteral:
		s, ok := s.(*parser.NumberLiteral)
		return ok && w.Val == s.Val
	case *parser.StringLiteral:
		s, ok := s.(*parser.StringLiteral)
		return ok && w.Val == s.Val
	case *parser.UnaryExpr:
		s, ok := s.(*parser.UnaryExpr)
		return ok && w.Op == s.Op && c.same(w.Expr, s.Expr)
	case *parser.MatrixSelector:
		s, ok := s.(*parser.MatrixSelector)
		return ok && c.same(w.VectorSelector, s.VectorSelector)
	case *parser.SubqueryExpr:
		s, ok := s.(*parser.SubqueryExpr)
		return ok && w.OriginalOffset == s.OriginalOffset && w.Timestamp == nil && s.Timestamp == nil && w.StartOrEnd == s.StartOrEnd && c.same(w.Expr, s.Expr)
	case *parser.BinaryExpr:
		s, ok := s.(*parser.BinaryExpr)
		if !ok || direction(w.Op) != direction(s.Op) || w.ReturnBool != s.ReturnBool || !sameMatching(w.VectorMatching, s.VectorMatching) {
			return false
		}
		if w.Op.IsComparisonOperator() {
			// A threshold may differ: a specific alert often has its own.
			if isNumber(w.RHS) && isNumber(s.RHS) {
				return c.same(w.LHS, s.LHS)
			}
			if isNumber(w.LHS) && isNumber(s.LHS) {
				return c.same(w.RHS, s.RHS)
			}
		}
		return c.same(w.LHS, s.LHS) && c.same(w.RHS, s.RHS)
	case *parser.AggregateExpr:
		s, ok := s.(*parser.AggregateExpr)
		if !ok || w.Op != s.Op || w.Without != s.Without || (w.Param == nil) != (s.Param == nil) {
			return false
		}
		if w.Param != nil && !c.same(w.Param, s.Param) {
			return false
		}
		wg, sg := sorted(w.Grouping), sorted(s.Grouping)
		if !slices.Equal(wg, sg) {
			if w.Without {
				return false
			}
			c.groupings = append(c.groupings, [2][]string{wg, sg})
		}
		return c.same(w.Expr, s.Expr)
	case *parser.Call:
		s, ok := s.(*parser.Call)
		if !ok || w.Func.Name != s.Func.Name || len(w.Args) != len(s.Args) {
			return false
		}
		for i := range w.Args {
			if !c.same(w.Args[i], s.Args[i]) {
				return false
			}
		}
		return true
	case *parser.VectorSelector:
		s, ok := s.(*parser.VectorSelector)
		if !ok || w.OriginalOffset != s.OriginalOffset || w.Timestamp != nil || s.Timestamp != nil || w.StartOrEnd != s.StartOrEnd {
			return false
		}
		extra, ok := extraMatchers(w.LabelMatchers, s.LabelMatchers)
		if !ok {
			return false
		}
		// Every selector must be narrowed the same way: one target.
		if c.seen {
			return slices.EqualFunc(extra, c.extra, sameMatcher)
		}
		c.seen, c.extra = true, extra
		return true
	}
	return false
}

func (c *narrower) dropExtra(names []string) []string {
	return slices.DeleteFunc(slices.Clone(names), func(n string) bool {
		return slices.ContainsFunc(c.extra, func(m *labels.Matcher) bool { return m.Name == n })
	})
}

// extraMatchers returns the matchers of s that w doesn't have, and false
// when s can select a series w doesn't.
func extraMatchers(w, s []*labels.Matcher) ([]*labels.Matcher, bool) {
	for _, m := range w {
		if !slices.ContainsFunc(s, func(x *labels.Matcher) bool {
			return sameMatcher(x, m) || (x.Name == m.Name && x.Type == labels.MatchEqual && m.Matches(x.Value))
		}) {
			return nil, false
		}
	}
	var extra []*labels.Matcher
	for _, m := range s {
		if slices.ContainsFunc(w, func(x *labels.Matcher) bool {
			return sameMatcher(x, m) || (x.Name == m.Name && x.Type == labels.MatchEqual && m.Matches(x.Value))
		}) {
			continue
		}
		if m.Name == labels.MetricName {
			return nil, false
		}
		// Any value at all: the same targets, not one of them.
		if m.Type == labels.MatchRegexp && (m.Value == ".*" || m.Value == ".+") || m.Type == labels.MatchNotEqual && m.Value == "" {
			continue
		}
		extra = append(extra, m)
	}
	slices.SortFunc(extra, func(a, b *labels.Matcher) int { return strings.Compare(a.String(), b.String()) })
	return slices.CompactFunc(extra, sameMatcher), true
}

// keepsLabel reports whether each of e's results still says which value of
// the label it is for.
func keepsLabel(e parser.Expr, label string) bool {
	switch e := unparen(e).(type) {
	case *parser.NumberLiteral, *parser.StringLiteral, *parser.VectorSelector, *parser.MatrixSelector:
		return true
	case *parser.UnaryExpr:
		return keepsLabel(e.Expr, label)
	case *parser.SubqueryExpr:
		return keepsLabel(e.Expr, label)
	case *parser.AggregateExpr:
		switch e.Op {
		case parser.TOPK, parser.BOTTOMK, parser.LIMITK, parser.LIMIT_RATIO:
			// They pick whole series, but picking among fewer changes which.
			return false
		}
		return slices.Contains(e.Grouping, label) != e.Without && keepsLabel(e.Expr, label)
	case *parser.BinaryExpr:
		if m := e.VectorMatching; m != nil && (m.On || len(m.MatchingLabels) > 0) && slices.Contains(m.MatchingLabels, label) != m.On {
			return false
		}
		return keepsLabel(e.LHS, label) && keepsLabel(e.RHS, label)
	case *parser.Call:
		switch e.Func.Name {
		case "absent", "absent_over_time", "scalar", "label_replace", "label_join", "info":
			return false
		case "histogram_quantile", "histogram_fraction":
			if label == labels.BucketLabel {
				return false
			}
		}
		for _, a := range e.Args {
			if !keepsLabel(a, label) {
				return false
			}
		}
		return true
	}
	return false
}

func unparen(e parser.Expr) parser.Expr {
	for {
		p, ok := e.(*parser.ParenExpr)
		if !ok {
			return e
		}
		e = p.Expr
	}
}

func isNumber(e parser.Expr) bool {
	switch e := unparen(e).(type) {
	case *parser.NumberLiteral:
		return true
	case *parser.UnaryExpr:
		return isNumber(e.Expr)
	}
	return false
}

// direction makes > and >= (and < and <=) one operator.
func direction(op parser.ItemType) parser.ItemType {
	switch op {
	case parser.GTE:
		return parser.GTR
	case parser.LTE:
		return parser.LSS
	}
	return op
}

func sameMatching(a, b *parser.VectorMatching) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Card == b.Card && a.On == b.On && slices.Equal(sorted(a.MatchingLabels), sorted(b.MatchingLabels)) && slices.Equal(sorted(a.Include), sorted(b.Include))
}

func sorted(xs []string) []string {
	out := slices.Clone(xs)
	slices.Sort(out)
	return out
}

func sameMatcher(a, b *labels.Matcher) bool {
	return a.Name == b.Name && a.Type == b.Type && a.Value == b.Value
}

func inverse(m *labels.Matcher) *labels.Matcher {
	op := map[labels.MatchType]labels.MatchType{
		labels.MatchEqual: labels.MatchNotEqual, labels.MatchNotEqual: labels.MatchEqual,
		labels.MatchRegexp: labels.MatchNotRegexp, labels.MatchNotRegexp: labels.MatchRegexp,
	}[m.Type]
	return &labels.Matcher{Type: op, Name: m.Name, Value: m.Value}
}

func matcherText(m *labels.Matcher) string {
	return m.Name + m.Type.String() + strconv.Quote(m.Value)
}
