# 0016. The Dynatrace parsers export a syntax tree, and one golden file is the contract

Date: 2026-12-28 · Status: accepted (Dec 28, with S27-1)

## Context

tvt reads DQL with `pkg/parse/dql` and metric selectors with `pkg/parse/dtselector` (ADR 0015, decision 3). Both are extractors. `Parse` returns the names a query reads: metric keys, dimensions, tables, buckets, fields. It keeps no structure, because tvt only asks whether a signal has a reader.

Another tool now needs the structure. The Observability Migration Kit translates Dynatrace queries into other query languages, and for that it needs the commands of a pipeline with their parameters and expressions, and a selector's transformation chain with its arguments. It already imports both packages for the names.

If it wrote its own parser, two parsers would read the same query. They would disagree on which queries parse and on what a query reads, and nobody would notice until a translated query read something else than the original.

How the two parsers work shapes what can be exported:

- The DQL parser lexes, nests brackets, splits on `|` and `,`, and walks the result for names. It has no expression grammar. A number is a run of digits and letters, so `1e-3` is three tokens.
- The selector parser is one pass that never recurses on parentheses. It checks transformation names, filter conditions and dimension keys, and takes any other argument as written.
- Both accept input they do not fully understand, and say so (`Result.Assumed`, best-effort names), because for tvt an unread query must never look like "reads nothing".

## Decision

1. **Each package exports `ParseTree` beside `Parse`.** It is the same reading. In `dtselector` the tree is built in the parser's one pass, and only when asked for. In `dql` the tree is built from the nested tokens the extractor walked, and the rules for what is a metric key, a data object or a subquery are the extractor's own functions, called by both. `Parse` keeps its signature, its results and its cost.
2. **`ParseTree` and `Parse` accept and reject the same inputs**, with the same error text. A rejected input has no tree. A fuzz target in each package holds the two to that.
3. **What the parser does not understand is an `opaque` node** with the text as written. It is never dropped and never guessed at. Its extent is one argument, list member or parenthesis, so the rest of the query keeps its structure. A translation refuses the query and can name what it refused.
4. **One node type per language, with a `kind` string.** The JSON form is the struct, a reader switches on the kind, and a reader refuses a kind it does not know. That rule makes a new kind an addition, not a break.
5. **A run of operators of one precedence level is one node.** Precedence follows the Dynatrace reference. The reference does not say how one level associates, so the tree does not invent it. It also bounds the tree: it nests only as deep as the input's brackets, which the parsers cap at 64, so neither side needs unbounded recursion for `a or b or c or ...`.
6. **Every node has byte offsets** into the input, and literals keep their kind and exact text.
7. **The form has a name, `tvt.syntaxtree/v1`.** The number changes when a kind or field is removed or renamed, or changes meaning. It is not the report version and not the database schema, and neither changes.
8. **The contract is one golden file**, `pkg/parse/syntaxtree/testdata/golden.json`: inputs, each with its tree or its error. It lives with the producer. tvt's tests fail when a parser stops returning those trees. A reader copies the file with a script and tests against the copy, with `syntaxtree.Decode` and `Verify`. The corpus holds the real queries in the Dynatrace fixtures first, then a synthetic case for every shape, every kind of opaque node and every kind of rejection. Each case names where its input comes from, and a test checks that.

## Alternatives considered

- **A second DQL parser with a full grammar, in tvt.** Two readings to keep equal, in the one repo where a missed reader is a bug.
- **Export the nested tokens as they are.** No precedence and no kinds. Every reader would have to work out what a token run means, which is the second parser again, moved to the reader.
- **A Go interface with a type per node kind.** It needs hand-written JSON on both sides, and a closed set of types turns every new kind into a breaking change.
- **Binary nodes for operators.** Depth grows with the length of a chain, and the associativity would be a guess.
- **An error for anything not understood.** `ParseTree` would then reject queries `Parse` accepts, and one unread argument would cost the structure of the whole query.
- **The golden file in the reader's repo.** The producer would not see that it broke the reader.

## Consequences

- A reader has four things to refuse by name: a tree with `assumed` set, a command marked `unknown`, an `opaque` node, and a kind it does not know.
- The tree is as good as the parser. `1e-3` has an opaque part, and the selector parser does not check the arguments of `limit` or `rate`. Teaching a parser more changes trees in the golden file. That is a change to the file in the same pull request, and the reader's copy fails until it is copied again. That is the contract working.
- The tree holds more names than `Parse` reports: it has every field that was written, where `Parse` lists what tvt counts as read. A test checks the other direction, that no name `Parse` reports is missing from the tree.
- `dql.ParseTree` reads expressions the extractor only scanned for names. That reading does not feed `Parse`.
- The copy script and the reader's test belong to the reader.
