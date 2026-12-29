package syntaxtree

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// layout writes compact JSON the way the golden file is laid out, so a
// tree reads one node to a line:
//
//	{"kind": "call", "pos": 0, "end": 6, "name": "sum", "args": [
//	  {"kind": "metricKey", "pos": 4, "end": 5, "name": "m"}
//	]}
//
// A value with no array of objects in it stays on its line. An array of
// objects, or of arrays, puts each element on a line of its own. An
// object less than spread levels deep puts each member on a line of its
// own: with three, that is the file and each of its cases.
//
// It moves bytes and adds white space, nothing else: every string and
// number is copied as encoding/json wrote it.
func layout(compact []byte, spread int) []byte {
	l := &layouter{in: compact}
	v := l.value()
	var out bytes.Buffer
	v.write(&out, 0, 0, spread)
	out.WriteByte('\n')
	return out.Bytes()
}

// jsonValue is a JSON value with its members in the order of the text.
type jsonValue struct {
	open  byte        // '{', '[', or 0 for a string, number, true, false or null
	raw   []byte      // the text of a scalar
	keys  [][]byte    // the member names of an object, quoted
	items []jsonValue // the member values of an object, the elements of an array
}

type layouter struct {
	in []byte
	i  int
}

func (l *layouter) value() jsonValue {
	switch c := l.in[l.i]; c {
	case '{', '[':
		v := jsonValue{open: c}
		l.i++
		for l.in[l.i] != '}' && l.in[l.i] != ']' {
			if l.in[l.i] == ',' {
				l.i++
			}
			if c == '{' {
				v.keys = append(v.keys, l.scalar())
				l.i++ // the colon
			}
			v.items = append(v.items, l.value())
		}
		l.i++
		return v
	}
	return jsonValue{raw: l.scalar()}
}

// scalar reads a string, with its escapes, or a number or literal up to
// the next delimiter.
func (l *layouter) scalar() []byte {
	start := l.i
	if l.in[l.i] == '"' {
		for l.i++; l.in[l.i] != '"'; l.i++ {
			if l.in[l.i] == '\\' {
				l.i++
			}
		}
		l.i++
		return l.in[start:l.i]
	}
	for l.i < len(l.in) && !strings.ContainsRune(",:]}", rune(l.in[l.i])) {
		l.i++
	}
	return l.in[start:l.i]
}

// inline: v fits on the line it starts on. A scalar does, an array of
// scalars does, and an object does when all its values do.
func (v jsonValue) inline() bool {
	for _, item := range v.items {
		if v.open == '[' && item.open != 0 || !item.inline() {
			return false
		}
	}
	return true
}

func (v jsonValue) write(out *bytes.Buffer, indent, depth, spread int) {
	pad := func(n int) {
		out.WriteByte('\n')
		out.WriteString(strings.Repeat("  ", n))
	}
	switch {
	case v.open == 0:
		out.Write(v.raw)
	case len(v.items) == 0:
		out.WriteByte(v.open)
		out.WriteByte(v.open + 2) // } follows { and ] follows [, two apart
	case v.open == '[' && !v.inline():
		out.WriteByte('[')
		for i, item := range v.items {
			if i > 0 {
				out.WriteByte(',')
			}
			pad(indent + 1)
			item.write(out, indent+1, depth+1, spread)
		}
		pad(indent)
		out.WriteByte(']')
	case v.open == '[':
		out.WriteByte('[')
		for i, item := range v.items {
			if i > 0 {
				out.WriteString(", ")
			}
			item.write(out, indent, depth+1, spread)
		}
		out.WriteByte(']')
	case depth < spread:
		out.WriteByte('{')
		for i, item := range v.items {
			if i > 0 {
				out.WriteByte(',')
			}
			pad(indent + 1)
			out.Write(v.keys[i])
			out.WriteString(": ")
			item.write(out, indent+1, depth+1, spread)
		}
		pad(indent)
		out.WriteByte('}')
	default:
		out.WriteByte('{')
		for i, item := range v.items {
			if i > 0 {
				out.WriteString(", ")
			}
			out.Write(v.keys[i])
			out.WriteString(": ")
			item.write(out, indent, depth+1, spread)
		}
		out.WriteByte('}')
	}
}

func TestLayout(t *testing.T) {
	in := `{"format":"f","cases":[{"name":"a","input":"x, \"y\": [z]","dql":{"commands":[{"name":"limit","pos":0,"end":7,` +
		`"args":[{"kind":"binary","pos":6,"end":7,"ops":["+","-"],"args":[{"kind":"number","pos":6,"end":7,"text":"1"},` +
		`{"kind":"unary","pos":0,"end":0,"ops":["-"],"x":{"kind":"group","pos":0,"end":0,"x":{"kind":"list","pos":0,"end":0}}},` +
		`{"kind":"call","pos":0,"end":0,"name":"f","args":[{"kind":"null","pos":0,"end":0,"text":"null"}]}]}]}],"assumed":true}},` +
		`{"name":"b","error":"e","empty":{},"none":[],"n":[1,-2.5e3,true,null]}]}`
	want := `{
  "format": "f",
  "cases": [
    {
      "name": "a",
      "input": "x, \"y\": [z]",
      "dql": {"commands": [
        {"name": "limit", "pos": 0, "end": 7, "args": [
          {"kind": "binary", "pos": 6, "end": 7, "ops": ["+", "-"], "args": [
            {"kind": "number", "pos": 6, "end": 7, "text": "1"},
            {"kind": "unary", "pos": 0, "end": 0, "ops": ["-"], "x": {"kind": "group", "pos": 0, "end": 0, "x": {"kind": "list", "pos": 0, "end": 0}}},
            {"kind": "call", "pos": 0, "end": 0, "name": "f", "args": [
              {"kind": "null", "pos": 0, "end": 0, "text": "null"}
            ]}
          ]}
        ]}
      ], "assumed": true}
    },
    {
      "name": "b",
      "error": "e",
      "empty": {},
      "none": [],
      "n": [1, -2.5e3, true, null]
    }
  ]
}
`
	got := layout([]byte(in), 3)
	if string(got) != want {
		t.Errorf("layout:\n got: %s\nwant: %s", got, want)
	}
	var back bytes.Buffer
	if err := json.Compact(&back, got); err != nil || back.String() != in {
		t.Errorf("layout changed the document (%v):\n got: %s\nwant: %s", err, back.String(), in)
	}
}
