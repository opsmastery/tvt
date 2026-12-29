# Syntax trees for DQL and metric selectors

tvt reads Dynatrace queries with two parsers of its own: `pkg/parse/dql` for DQL and `pkg/parse/dtselector` for metric selectors. `Parse` in each returns the names a query reads. `ParseTree` returns the whole query as a tree, for a tool that has to understand a query and not only list its names, such as one that translates it to another query language.

Both packages use the standard library only and can be imported from another Go module.

```go
tree, err := dql.ParseTree(`timeseries avg(dt.host.cpu.usage), by: {host.name}`)
tree, err := dtselector.ParseTree(`builtin:host.cpu.usage:splitBy("dt.entity.host"):avg`)
```

## What holds for every tree

- **One parser.** `ParseTree` is the same reading as `Parse`. It returns an error for exactly the inputs `Parse` returns an error for, with the same text, and then no tree. Use `Parse` for the best-effort names of a query that does not parse.
- **Every node has a span.** `pos` and `end` are byte offsets into the input, and the node is `input[pos:end]`.
- **Nothing is dropped and nothing is guessed.** Text the parser accepted and does not understand is an `opaque` node holding it as written. A reader may quote an opaque node and must not act on it. Only comments and white space are not nodes.
- **Literals keep their kind and their text.** A string, a number, a duration, a boolean and a bare word are different kinds, and `text` is the literal as written.
- **Names are as written.** The parsers match command, function and parameter names without regard to case, and so should a reader. Command names are the exception: a known command is written as the DQL reference writes it (`fieldsAdd` for `FIELDSADD`).
- **Operators follow the documented precedence, and a run of one level is one node.** `a or b or c` is one `binary` node with three operands, not two nested ones. A tree nests only as deep as the brackets in the input. The Dynatrace reference does not state how operators of one level associate, so the tree does not either.
- **The output is deterministic**, and `ParseTree` does not panic on any input. Both are fuzzed.

The tree holds more names than `Parse` reports. `Parse` lists what tvt counts as read. The tree is everything that was written.

## JSON form

The trees marshal with `encoding/json`. The form is named `tvt.syntaxtree/v1` (`syntaxtree.Format`). A field that does not apply to a node's kind is left out. JSON cannot hold bytes that are not UTF-8, so `encoding/json` replaces them in an input that has any. The Go values keep them.

The number changes when a kind or a field is removed or renamed, or when what one means changes. A new kind, a new optional field or a new case in the corpus does not change it. **A reader must refuse a node whose kind it does not know**, the same way it refuses an opaque node. Under that rule an addition breaks nobody.

### DQL

A tree is `{"commands": [...], "assumed": true}`. `assumed` is `Result.Assumed` for the same query: part of it was read on a guess (an unknown command, no data source, a metric key or data object that is not a plain name). A reader that needs the meaning of a query should refuse an assumed tree.

A command is `{"name", "pos", "end", "args"}`, and `"unknown": true` when the parser does not know the command. An unknown command's arguments are still read.

An expression node has `kind`, `pos`, `end` and the fields of its kind:

| Kind | Fields | What it is |
| --- | --- | --- |
| `field` | `name` | A field name, without backticks |
| `metricKey` | `name` | The metric key of a `timeseries` aggregation |
| `dataObject` | `name` | What `fetch`, `describe`, `fieldsSnapshot` or `load` reads, when it is a plain name |
| `identifier` | `name` | A bare word that is not a field: the value of `kind:`, `rollup:` or `executionOrder:`, the unit after `@`, `left` and `right` in a join condition |
| `variable` | `name` | A dashboard variable, with its `$` |
| `string` | `text`, `value` | `text` keeps the quotes and escapes, `value` is the content |
| `number` | `text` | Decimal, hexadecimal or scientific |
| `duration` | `text` | A whole number and a unit: `ns`, `us`, `ms`, `s`, `m`, `h`, `d`, `w`, `M`, `q`, `y` |
| `boolean` | `text`, `value` | `value` is `true` or `false` |
| `null` | `text` | |
| `call` | `name`, `args` | A function call |
| `list` | `args` | A `{...}` list |
| `group` | `x` | A parenthesised expression |
| `index` | `x`, `args` | `x[...]`. With nothing between the brackets it is the iterative expression `x[]` |
| `subquery` | `commands` | A `[...]` execution block |
| `unary` | `ops`, `x` | Prefix operators, outermost first: `-`, `not`, and `@` with nothing before it |
| `binary` | `ops`, `args` | `ops[i]` stands between `args[i]` and `args[i+1]` |
| `param` | `name`, `x` | A named parameter, `name: value` |
| `alias` | `name`, `x` | `name = value` |
| `order` | `x`, `dir` | `x asc` or `x desc` |
| `opaque` | `text`, `reason` | Not understood. `reason` is for people |

Precedence, strongest first: prefix `-`, then `*` `/` `%`, then `@`, then `+` `-`, then `~`, then the comparisons, then `in`, `not`, `and`, `xor`, `or`. Word operators are in lower case in `ops`.

`dql.Param(args, "by")` finds a named parameter in a command's or a call's arguments. `(*dql.Tree).Walk` visits every command and node, subqueries included.

### Metric selectors

A tree is `{"selectors": [...]}`: the comma-separated expressions at the top level.

| Kind | Fields | What it is |
| --- | --- | --- |
| `metric` | `keys`, `hyphenated`, `transforms` | A metric key with its transformation chain. A key group, `builtin:host.cpu.(idle,user)`, has two keys |
| `group` | `args`, `transforms` | A parenthesised expression and the chain after the closing parenthesis |
| `unary` | `ops`, `x` | Negation |
| `binary` | `ops`, `args` | A run of `*` and `/`, or of `+` and `-` |
| `number` | `text` | |

A transformation is `{"name", "pos", "end", "args"}`, in source order. Its arguments, and the arguments of a call inside it, are:

| Kind | Fields | What it is |
| --- | --- | --- |
| `string` | `text`, `value` | `value` has the tilde escaping removed |
| `number` | `text` | |
| `duration` | `text` | `5m`, `-1d` |
| `identifier` | `text` | A bare word: an unquoted dimension, an aggregation name, a keyword such as `descending` |
| `call` | `name`, `args` | `eq("a","b")`, `value(avg,descending)`, `entitySelector("...")` |
| `opaque` | `text` | A bare word that is none of these |

`hyphenated` is set when a bare key holds a hyphen, as in `a.b-c.d`. `Parse` reads that as one key, though it could be a subtraction written without spaces, and reports the parts as keys too. A reader that translates should refuse such a node.

## What is opaque

In DQL, each of these is one `opaque` node, and the query around it keeps its structure:

- An empty argument (`fields a,, b`). Its span is empty.
- An argument that is not an expression: a missing operand or operator, a keyword where an operand should be, a named parameter where none is read (`arr[1: 3]`, `{cpu: avg(x)}`).
- A number the lexer splits or does not know: `1h30m`, `10kb`. A number with a signed exponent, `1e-3`, is read as `1e`, `-`, `3`, and the `1e` is opaque.
- A metric key or a data object that is not a plain name: `avg($metric)`, `sum(toLong(x))`, `fetch $table`.
- The value of `kind:`, `rollup:` or `executionOrder:` when it is not one bare word.
- A `[...]` block that is not a pipeline, where the parser does not look for a subquery: `timeseries cpu = avg(x) * [100]`.
- An argument holding an operand with more than 16 subscripts.

In a selector, only a bare-word argument can be opaque (`:limit(10x)`). The selector parser checks transformation names, filter conditions and dimension keys, and nothing else about arguments.

## What the parsers reject

`ParseTree` returns an error, and no tree, for what `Parse` rejects.

In DQL:

- An unterminated string, comment or quoted field name, and a character outside the language, such as a single quote.
- Unbalanced or mismatched brackets.
- An empty command, and a command that does not start with a name.
- `fetch`, `describe`, `fieldsSnapshot` or `load` with no data object.
- `join`, `joinNested` or `lookup` without a subquery, and a `[...]` block that is not a pipeline where a subquery is read (`x in [100]`).
- A query over 1 MiB, brackets nested deeper than 64, subqueries nested deeper than 16, and more than 32 data sources feeding one pipeline.

In a selector:

- A transformation name the parser does not know.
- A filter condition it does not know, or one without the arguments its kind takes.
- A `splitBy`, `merge` or `partition` argument that is not a dimension key.
- Unbalanced parentheses, an unterminated string, and a selector with no metric key.
- A selector over 1 MiB, or nested deeper than 64.

Query text from the Dynatrace query log has its string literals masked as `"*"`. The tree of such a query has the shape of the original and none of its values.

## The golden file is the contract

`pkg/parse/syntaxtree/testdata/golden.json` holds a corpus of queries and selectors, each with the tree the parser returns, or the error:

```json
{
  "format": "tvt.syntaxtree/v1",
  "cases": [
    {
      "name": "dql-seed-detector",
      "language": "dql",
      "origin": "testdata/dynatrace/platform/settings_builtin_davis_anomaly-detectors.json",
      "input": "timeseries sum(tvt.seed.checkout.errors), by: {region}",
      "dql": {"commands": [...]}
    }
  ]
}
```

- `language` is `dql` or `dtselector`. The tree is under `dql` or `selector`. A rejected input has `error` and no tree. The wording of an error is for people: the contract is that the input is rejected.
- `origin` is `synthetic` for a case written for the corpus. Otherwise it is the path of the file in this repository that holds the input: a scrubbed Dynatrace fixture, or a parser test for the lab's selectors. The tests check that the file holds it.
- The corpus has the queries of the seeded lab tenant (detector, SLO, dashboard tiles, notebook), the queries tvt itself sends, queries from the recorded query log, a synthetic case for each node kind and each shape a translation meets first, one for each kind of opaque node, and inputs the parsers reject.

tvt's side of the contract is `go test ./pkg/parse/syntaxtree`. It fails when a parser returns a different tree for any case, when the file is not byte for byte what the test writes, when a case the corpus must have is gone, or when a name `Parse` reports is missing from a tree. The parser packages run their own invariants and fuzz seeds over the same file.

A reader's side: copy the file with a script, never by hand, and test against the copy.

```go
g, err := syntaxtree.Decode(data) // refuses another format and unknown fields
err = g.Verify()                  // the tvt version in go.mod returns these trees
```

`Decode` failing means the copy is of a form this tvt version does not read. `Verify` failing means the copy and the tvt version in `go.mod` have drifted. Then run the reader's own translation over `g.Cases`.

To change the file: add a case with its `name`, `language`, `origin` and `input`, or change a parser, then run

```sh
go test ./pkg/parse/syntaxtree -update
```

and review the diff. A case name does not change once it is on `main`. Why the trees look the way they do is in [ADR 0016](adr/0016-syntax-tree-export.md).
