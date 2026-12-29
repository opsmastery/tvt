# S27: Syntax tree export

**Status:** Done Dec 28, 2026 (item 1).

**Done when:** another Go module decodes the golden file and walks the trees of the seeded Dynatrace queries, and tvt's parsers return those trees.

Asked for by Jason on Dec 27, 2026. The first reader is the Observability Migration Kit: its translation task (OMK-DT-4) needs the structure of a DQL query and of a metric selector, and must not write a second parser.

## Before you start

Read `docs/tasks/README.md`, [ADR 0016](../adr/0016-syntax-tree-export.md) and [syntax-tree.md](../syntax-tree.md). `Parse` in `pkg/parse/dql` and `pkg/parse/dtselector` must not change: tvt's own scans depend on what it returns. No Dynatrace tenant is needed for this sprint.

## Must have (in this order)

1. **`ParseTree` in both parser packages, and one golden file both sides test against.** Done Dec 28, 2026. The same reading as `Parse`, with the same accept and reject. Every node has a source span, literals keep their kind and text, and what the parser does not understand is an `opaque` node. The form is `tvt.syntaxtree/v1`.

## Should have

- A number with a signed exponent (`1e-3`) as one node. The DQL lexer splits it into three tokens, so its first part is opaque today.
- Kinds for the arguments the selector parser does not check, such as the unit of `toUnit`. They are bare words today.

## What was built

Item 1: `dql.ParseTree`, `dql.Param`, `dql.Tree.Walk`, `dtselector.ParseTree`, `dtselector.Tree.Walk`, and `pkg/parse/syntaxtree` with `Format`, `Decode` and `Verify`. The golden file is `pkg/parse/syntaxtree/testdata/golden.json`: 155 cases, 115 DQL and 40 selector. 37 come from files in this repository (the seeded detector, SLO, dashboard tiles and notebook, the queries tvt sends, recorded query log entries, and the lab's selectors from the parser tests), 103 are synthetic and parse, and 15 are synthetic and rejected. `go test ./pkg/parse/syntaxtree -update` rewrites the trees.

Each parser package has a `FuzzParseTree` target that checks, on any input, that `ParseTree` and `Parse` agree on accept and reject, that every span reads back, that precedence holds, and that every name `Parse` reports is in the tree.

No report version, database schema or CLI flag changed.

## Not built, and why

- **The copy script and the reader's test.** They belong to the reader's repository, with its translation task.
- **A tree for a query that does not parse.** A rejected query has no structure to export. `Parse` still gives its best-effort names.
- **Meaning.** The tree says what was written. It does not resolve a field to a type, check that a function exists, or say which arguments a function takes.
- **Every query in the fixtures.** The corpus takes each distinct shape once. The recorded query log repeats most of them with other timestamps.
