package dql

import (
	"fmt"
	"strings"
)

type tokKind uint8

const (
	tIdent  tokKind = iota // unquoted name: a-zA-Z_ then a-zA-Z0-9_.
	tQuoted                // backtick-quoted name, unescaped
	tString                // string literal, unescaped
	tNumber                // number or duration literal (90, 99.9, 1h, 500ms)
	tVar                   // $name, a dashboard variable
	tOp                    // operator or punctuation
	tGroup                 // tree only: a (...), {...} or [...] group
)

type token struct {
	kind     tokKind
	text     string
	pos, end int
}

// lex splits a query into tokens. It never stops early: on a lexical
// error it records the first one and keeps going, so the caller can still
// find names after the bad spot. Comments are dropped.
func lex(q string) ([]token, error) {
	var (
		toks []token
		err  error
	)
	fail := func(pos int, msg string) {
		if err == nil {
			err = fmt.Errorf("dql: %s at offset %d", msg, pos)
		}
	}
	for i := 0; i < len(q); {
		c := q[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '/' && i+1 < len(q) && q[i+1] == '/':
			i = afterLine(q, i)
		case c == '/' && i+1 < len(q) && q[i+1] == '*':
			end := strings.Index(q[i+2:], "*/")
			if end < 0 {
				fail(i, "unterminated comment")
				i = len(q)
			} else {
				i += end + 4
			}
		case c == '"' && strings.HasPrefix(q[i:], `"""`):
			// Raw string: no escapes, may span lines.
			end := strings.Index(q[i+3:], `"""`)
			if end < 0 {
				fail(i, "unterminated string")
				i = afterLine(q, i)
				continue
			}
			toks = append(toks, token{tString, q[i+3 : i+3+end], i, i + end + 6})
			i += end + 6
		case c == '"' || c == '`':
			val, end, ok := quoted(q, i)
			if !ok {
				// Resume on the next line, so one missing quote does not
				// hide every name after it.
				fail(i, "unterminated "+map[byte]string{'"': "string", '`': "field name"}[c])
				i = afterLine(q, i)
				continue
			}
			kind := tString
			if c == '`' {
				kind = tQuoted
			}
			toks = append(toks, token{kind, val, i, end})
			i = end
		case isIdentStart(c):
			j := i + 1
			for j < len(q) && isIdentPart(q[j]) {
				j++
			}
			toks = append(toks, token{tIdent, q[i:j], i, j})
			i = j
		case isDigit(c) || (c == '.' && i+1 < len(q) && isDigit(q[i+1])):
			j := i + 1
			for j < len(q) && isIdentPart(q[j]) {
				j++
			}
			toks = append(toks, token{tNumber, q[i:j], i, j})
			i = j
		case c == '$' && i+1 < len(q) && isIdentStart(q[i+1]):
			j := i + 2
			for j < len(q) && isIdentPart(q[j]) {
				j++
			}
			toks = append(toks, token{tVar, q[i:j], i, j})
			i = j
		default:
			n := opLen(q[i:])
			if n == 0 {
				fail(i, fmt.Sprintf("unexpected character %q", c))
				i++
				continue
			}
			toks = append(toks, token{tOp, q[i : i+n], i, i + n})
			i += n
		}
	}
	return toks, err
}

// quoted reads the double-quoted string or backtick-quoted name starting
// at q[start] and returns its unescaped value and the offset past the
// closing quote.
func quoted(q string, start int) (string, int, bool) {
	quote := q[start]
	var b strings.Builder
	for j := start + 1; j < len(q); j++ {
		c := q[j]
		switch {
		case c == quote:
			return b.String(), j + 1, true
		case c == '\\' && j+1 < len(q):
			j++
			e := q[j]
			switch {
			case e == quote || e == '\\':
				b.WriteByte(e)
			case quote == '"' && e == 'n':
				b.WriteByte('\n')
			case quote == '"' && e == 't':
				b.WriteByte('\t')
			case quote == '"' && e == 'r':
				b.WriteByte('\r')
			default:
				// Not an escape this extractor knows: keep it as written.
				b.WriteByte('\\')
				b.WriteByte(e)
			}
		default:
			b.WriteByte(c)
		}
	}
	return "", 0, false
}

func afterLine(q string, i int) int {
	if nl := strings.IndexByte(q[i:], '\n'); nl >= 0 {
		return i + nl + 1
	}
	return len(q)
}

func opLen(s string) int {
	if len(s) >= 2 {
		switch s[:2] {
		case "==", "!=", "<=", ">=":
			return 2
		}
	}
	if strings.IndexByte("|,:(){}[]=<>+-*/%~@", s[0]) >= 0 {
		return 1
	}
	return 0
}

func isDigit(c byte) bool      { return c >= '0' && c <= '9' }
func isIdentStart(c byte) bool { return c == '_' || (c|0x20 >= 'a' && c|0x20 <= 'z') }
func isIdentPart(c byte) bool  { return isIdentStart(c) || isDigit(c) || c == '.' }

// node is a token, or a bracketed group of nodes.
type node struct {
	kind     tokKind
	text     string
	open     byte // '(', '{' or '[' for a group
	kids     []node
	pos, end int
}

func (n node) isOp(s string) bool        { return n.kind == tOp && n.text == s }
func (n node) isGroup(open byte) bool    { return n.kind == tGroup && n.open == open }
func (n node) isName() bool              { return n.kind == tIdent || n.kind == tQuoted }
func (n node) isIdent(lower string) bool { return n.kind == tIdent && strings.EqualFold(n.text, lower) }

// treeBuilder nests tokens by their brackets. Like lex it never stops
// early: a stray, mismatched or missing bracket is recorded and the
// group is closed where it stands.
type treeBuilder struct {
	toks []token
	i    int
	err  error
}

func (b *treeBuilder) fail(pos int, msg string) {
	if b.err == nil {
		b.err = fmt.Errorf("dql: %s at offset %d", msg, pos)
	}
}

func (b *treeBuilder) seq(closer string, depth int) []node {
	var out []node
	for b.i < len(b.toks) {
		t := b.toks[b.i]
		b.i++
		if t.kind == tOp {
			switch t.text {
			case "(", "{", "[":
				if depth >= maxDepth {
					// Too deep to nest: drop the bracket. Its closer
					// then reads as a mismatch, and the flat scan picks
					// up the names inside.
					b.fail(t.pos, "brackets nested too deeply")
					continue
				}
				n := node{kind: tGroup, open: t.text[0], pos: t.pos}
				n.kids = b.seq(closers[t.text[0]], depth+1)
				n.end = b.toks[b.i-1].end
				out = append(out, n)
				continue
			case ")", "}", "]":
				if closer == "" {
					b.fail(t.pos, "unexpected "+t.text)
					continue
				}
				if t.text != closer {
					b.fail(t.pos, "expected "+closer+", found "+t.text)
				}
				return out
			}
		}
		out = append(out, node{kind: t.kind, text: t.text, pos: t.pos, end: t.end})
	}
	if closer != "" {
		pos := 0
		if len(b.toks) > 0 {
			pos = b.toks[len(b.toks)-1].end
		}
		b.fail(pos, "missing "+closer)
	}
	return out
}

var closers = map[byte]string{'(': ")", '{': "}", '[': "]"}

// split cuts nodes at each top-level operator sep.
func split(nodes []node, sep string) [][]node {
	var out [][]node
	start := 0
	for i, n := range nodes {
		if n.isOp(sep) {
			out = append(out, nodes[start:i])
			start = i + 1
		}
	}
	return append(out, nodes[start:])
}
