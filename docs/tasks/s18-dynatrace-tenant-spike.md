# S18: Dynatrace tenant spike and fixtures

**Status:** Items 1 to 4 done on a platform-only trial tenant (Dec 19, 2026). Open: a capture from a tenant with classic access tokens, and the limits the trial never reached.

**Done when:** an ADR records which Dynatrace API facts hold on a real tenant, and scrubbed fixtures are in `testdata/dynatrace/`.

## Before you start

Everything known about the Dynatrace APIs so far comes from the public docs. Nothing in a later sprint may depend on a field, scope or endpoint until this sprint has a recorded response for it.

## Must have (in this order)

1. **Capture script.** `scripts/capture-dynatrace-fixtures.sh` calls each endpoint the source will read with GETs, and two `dt.system.events` queries with a 1 GiB scan limit and a 1,000 record limit, and saves each response with its HTTP status under `testdata/dynatrace/raw/` (gitignored).
2. **Scrubber.** `pkg/dtfixture` (importable, so another tool's CI can run the same check; the `dtscrub` command stays at `internal/dtfixture/cmd/dtscrub`) replaces the environment ID, account, emails, user and host names, entity IDs, IP addresses and tokens with stable fake values. A test fails if a committed fixture holds a token, an email outside `example.com` or a real environment ID.
3. **Run the capture and write the ADR** (`docs/adr/`, next free number). For each API fact: confirmed, different (with the real shape) or not available. It must answer by measurement: whether querying `dt.system.events` is billed and what the capture scanned; whether the client context header shows up in query events; which fields metric ingest billing events carry and whether any is per metric key; whether the unit price file loads and with which scope; which platform scopes reach classic endpoints through `/platform/classic/`; the JSON shape of classic dashboard tiles and of Dashboard and Notebook documents; the record, concurrency and timeout limits observed.
4. **Update the open questions** in the design notes with the answers.

## Result

[ADR 0015](../adr/0015-dynatrace-on-a-platform-only-tenant.md) holds the answers, each with its fixture in `testdata/dynatrace/`. Not answered: classic dashboard tile JSON and the classic metrics API (the tenant has no classic apps and its account cannot create classic tokens), and record, concurrency and timeout limits (no query came near them).

## Rules for every Dynatrace sprint

1. Read-only. The client sends GET, and POST only to the Grail `query:execute` path and the SSO token endpoint. The test harness fails any other method or path.
2. Host allow-list: `*.apps.dynatrace.com`, `*.live.dynatrace.com`, `api.dynatrace.com`, `sso.dynatrace.com`, or a Managed or ActiveGate host named in `tvt.yaml`. No redirect is followed.
3. Tokens go only in the `Authorization` header. They never appear in logs, errors, traces, the database or fixtures.
4. A Grail answer with a scan-limit or partial-result notification is a failed read. A source that fails mid-scan fails the scan.
5. Every DQL call sets a scan limit and a record limit and records the bytes scanned. The default scan sends no billed query.
6. tvt's own queries never count as use.
7. A query or selector the parser cannot read is an assumed reader, never "no reader".
8. A gap never becomes "unused". Reads Dynatrace does not record, private documents and missing scopes are named gaps.
9. Deterministic output.
10. Query text and user emails stay in the local database. Reports show counts unless a flag asks for names.
