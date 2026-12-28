// Package syntaxtree is the contract for the syntax trees tvt's Dynatrace
// parsers export: dql.ParseTree for DQL queries and dtselector.ParseTree
// for metric selectors.
//
// The contract is one golden file, testdata/golden.json: a corpus of
// queries and selectors, each with the tree the parser returns for it, or
// the error. tvt tests its parsers against the file. A tool that reads
// the trees copies the file and tests against the copy, so a change to
// the form fails on both sides. Format names the form and is written into
// the file.
//
// The node types and their JSON form are documented on dql.Tree and
// dtselector.Tree, and in docs/syntax-tree.md.
package syntaxtree

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"

	"github.com/opsmastery/tvt/pkg/parse/dql"
	"github.com/opsmastery/tvt/pkg/parse/dtselector"
)

// Format is the name and number of the JSON form of the trees. The golden
// file carries it, and Decode refuses a file with another.
//
// The number changes when a kind or a field is removed or renamed, or
// when what one means changes. A new kind, a new optional field and a new
// case in the corpus do not change it: a reader must refuse a tree with a
// kind it does not know, as it refuses an opaque node, and under that
// rule an addition breaks nobody.
const Format = "tvt.syntaxtree/v1"

// The languages of a Case.
const (
	// DQL is a Dynatrace Query Language query, read by dql.ParseTree.
	DQL = "dql"
	// Selector is a metric selector, read by dtselector.ParseTree.
	Selector = "dtselector"
)

// Synthetic is the Origin of a case written for the corpus. Every other
// origin is the path, from the root of the tvt repository, of the fixture
// or test file that holds the input.
const Synthetic = "synthetic"

// Golden is the golden file.
type Golden struct {
	// Format is the constant Format.
	Format string `json:"format"`
	// Cases is the corpus, in the order of the file.
	Cases []Case `json:"cases"`
}

// Case is one input and what the parser makes of it.
type Case struct {
	// Name identifies the case. It is unique in the file and does not
	// change once published.
	Name string `json:"name"`
	// Language is DQL or Selector.
	Language string `json:"language"`
	// Origin says where the input comes from: Synthetic, or the path of a
	// file in the tvt repository that holds it, a Dynatrace fixture under
	// testdata/dynatrace or a parser test.
	Origin string `json:"origin"`
	// Input is the query or selector, as written.
	Input string `json:"input"`
	// DQL is the tree of a DQL case the parser accepts.
	DQL *dql.Tree `json:"dql,omitempty"`
	// Selector is the tree of a Selector case the parser accepts.
	Selector *dtselector.Tree `json:"selector,omitempty"`
	// Error is the parser's error for an input it rejects. The case then
	// has no tree. The text is for people: the contract is that the input
	// is rejected, and a reader should not match on the wording.
	Error string `json:"error,omitempty"`
}

// Decode reads a golden file. It refuses a file whose format is not
// Format, a field it does not know, and a case that is not well formed: a
// name used twice, a language it does not know, no origin, or anything
// but exactly one of a tree of its language and an error.
func Decode(data []byte) (*Golden, error) {
	g, err := unmarshal(data)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for i, c := range g.Cases {
		if c.Name == "" || seen[c.Name] {
			return nil, fmt.Errorf("syntaxtree: case %d: name %q is empty or used twice", i, c.Name)
		}
		seen[c.Name] = true
		if c.Origin == "" {
			return nil, fmt.Errorf("syntaxtree: case %s: no origin", c.Name)
		}
		results := 0
		for _, set := range []bool{c.DQL != nil, c.Selector != nil, c.Error != ""} {
			if set {
				results++
			}
		}
		switch {
		case c.Language != DQL && c.Language != Selector:
			return nil, fmt.Errorf("syntaxtree: case %s: unknown language %q", c.Name, c.Language)
		case results != 1,
			c.Language == DQL && c.Selector != nil,
			c.Language == Selector && c.DQL != nil:
			return nil, fmt.Errorf("syntaxtree: case %s: want one %s tree or an error", c.Name, c.Language)
		}
	}
	return g, nil
}

// unmarshal is Decode without the checks on each case.
func unmarshal(data []byte) (*Golden, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var g Golden
	if err := dec.Decode(&g); err != nil {
		return nil, fmt.Errorf("syntaxtree: %w", err)
	}
	if dec.More() {
		return nil, errors.New("syntaxtree: data after the golden file's closing brace")
	}
	if g.Format != Format {
		return nil, fmt.Errorf("syntaxtree: format %q, this package reads %q", g.Format, Format)
	}
	return &g, nil
}

// Regenerate runs the parser for c.Language over c.Input and returns c
// with DQL, Selector and Error set from what the parser returns now. It
// returns an error only for a language it does not know.
func (c Case) Regenerate() (Case, error) {
	c.DQL, c.Selector, c.Error = nil, nil, ""
	var err error
	switch c.Language {
	case DQL:
		c.DQL, err = dql.ParseTree(c.Input)
	case Selector:
		c.Selector, err = dtselector.ParseTree(c.Input)
	default:
		return c, fmt.Errorf("syntaxtree: case %s: unknown language %q", c.Name, c.Language)
	}
	if err != nil {
		c.DQL, c.Selector, c.Error = nil, nil, err.Error()
	}
	return c, nil
}

// Verify checks that the parsers in this build return, for every input in
// the file, the tree or the error the file holds. A tool that keeps a
// copy of the golden file calls it to learn that the copy and the tvt
// version it builds against agree.
func (g *Golden) Verify() error {
	for _, want := range g.Cases {
		got, err := want.Regenerate()
		if err != nil {
			return err
		}
		switch {
		case got.Error != want.Error:
			return fmt.Errorf("syntaxtree: case %s: the parser's error is %q, the file has %q", want.Name, got.Error, want.Error)
		case !reflect.DeepEqual(got, want):
			return fmt.Errorf("syntaxtree: case %s: the parser returns a different tree than the file holds", want.Name)
		}
	}
	return nil
}
