# Dynatrace fixtures

Scrubbed responses from a Dynatrace tenant, used to test the Dynatrace source offline.

- `scripts/capture-dynatrace-fixtures.sh` writes raw responses to `raw/`, which is gitignored.
- `go run ./internal/dtfixture/cmd/dtscrub` turns them into the files here: the environment ID, account, emails, user and host names, entity IDs, IP addresses and tokens are replaced with stable fake values.
- `go test ./internal/dtfixture/` fails if a file here holds a token, an email outside `example.com` or an environment ID other than `abc12345`.

The files here come from a platform-only trial tenant seeded by `tvt-lab`'s `dynatrace/seed.sh`, captured Dec 19, 2026. `index.tsv` lists each request and its HTTP status: a 403 or 404 is an answer, kept on purpose. Three things were cut by hand after scrubbing: the contents of Dynatrace's ready-made documents are left out and the document list keeps the two seeded documents and four ready-made entries; the query log keeps the seed's queries and one sample per other source, with its `types` block cut to one entry; the `_execute.json` copies are left out. [ADR 0015](../../docs/adr/0015-dynatrace-on-a-platform-only-tenant.md) says what each file shows.

`query/query_log_summary_result.json` is the read tvt's query log reader sends, captured the same day and cut to the seed's queries, tvt's own and eight others. It names no user: the query asks for counts.

Read a scrubbed file before committing it. A name inside free text, such as a dashboard title, is hidden only when you pass it with `-hide`.
