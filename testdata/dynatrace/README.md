# Dynatrace fixtures

Scrubbed responses from a Dynatrace tenant, used to test the Dynatrace source offline.

- `scripts/capture-dynatrace-fixtures.sh` writes raw responses to `raw/`, which is gitignored.
- `go run ./internal/dtfixture/cmd/dtscrub` turns them into the files here: the environment ID, account, emails, user and host names, entity IDs, IP addresses and tokens are replaced with stable fake values.
- `go test ./internal/dtfixture/` fails if a file here holds a token, an email outside `example.com` or an environment ID other than `abc12345`.

Read a scrubbed file before committing it. A name inside free text, such as a dashboard title, is hidden only when you pass it with `-hide`.
