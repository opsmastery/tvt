# S26: Dynatrace OneAgent host

**Status:** Done Dec 28, 2026 (item 1). Open: the should-have items.

**Done when:** the host reader, the host question and its lever are tested against what a tenant with a OneAgent host returned, and nothing that names that host is in the repo.

## Before you start

Read `docs/tasks/README.md`, [ADR 0015](../adr/0015-dynatrace-on-a-platform-only-tenant.md) and `testdata/dynatrace/README.md`. The invariants in S18's "Rules for every Dynatrace sprint" apply. A capture is read-only, sends no billed query, and its raw files stay out of the repo. A host's answers name it in more ways than a tenant's: count what is left of every real value before a scrubbed file is committed.

## Must have (in this order)

1. **Record the trial tenant's OneAgent host, scrub it, and test the host reader against it.** Done Dec 28, 2026. `SECTIONS=hosts` of `scripts/capture-dynatrace-fixtures.sh` reads the host billing metric, the Full-Stack billing events per host, the billing usage, the dimensions of the `dt.billing.*` and `dt.host.*` metrics and the host monitoring settings: five queries on metrics and `dt.system.events` and four settings GETs, 0 bytes scanned.

## Should have

- A host in Infrastructure or Foundation & Discovery mode. None was recorded, so no billing event of those modes is known, and billed usage of them that names no host still fails the scan.
- The host's name beside its entity ID. The `dt.host.*` metrics carry `host.name` with `dt.smartscape.host`, so one more free metric read could give it. Not built: it adds a field the report does not have.
- A price for Full-Stack Monitoring. Its billing events are listed with their count and not priced: tvt reads a capability's unit from a billing event checked against the account's usage, and that check was not made here.

## What was built

Item 1, in `pkg/collect/dynatrace/buckets.go` (`HostBilling`) and `pkg/dtfixture`. Fixtures: `testdata/dynatrace/query/oneagent_*` and `testdata/dynatrace/platform/oneagent_*`. No change of report version, database schema or flag.

What the tenant answered, and what changed for it:

- **The billing metric names no host.** `dt.billing.full_stack_monitoring.usage` carries no dimension, so the read grouped by `dt.entity.host` answers one row: 52.0 GiB-hours under a null host. The reader refused that answer ("is billed and names no host"), which failed the scan of a tenant with a host.
- **The Full-Stack billing events name it,** in `dt.smartscape.host`. When Full-Stack usage is billed and the metric names no host, `HostBilling` now sends a second query that sums those events per host over the last 9 days, and each host's figure is the sum of its own events: one host, 52 events, 52.0 GiB-hours on the trial. The metric is summed over whole days, so elsewhere its total can be up to a day's usage more than the events' sum. A tenant with no billed host gets the one query it got before.
- **What still fails,** as before: Infrastructure or Foundation & Discovery usage with no host named, a metric that names some hosts and not others, and Full-Stack usage no billing event names a host for. Billed usage is never dropped and never put on a host it may not belong to.
- **The settings hold no object** for the host. The value in effect is the default, `{"monitoringMode":"FULL_STACK"}` under schema 1.3, the version of the schema fixture the lever's snippet is checked against.
- **The scrubber** gained IPv6 and MAC addresses. Its check, and so `go test ./pkg/dtfixture/`, now fails on an IP or MAC address outside the documentation ranges, an entity ID the scrubber did not number, and a host name under a host field that is not a fake.

Metric ingest from the host, added Jan 1, 2027: the billing events show metric data points with `monitoring_source` `fullstack` and no metric key. Counted with the rest they kept the custom keys from matching the bill, so every built-in `dt.*` key was priced as if it were billed. They are now reconciled apart when the custom keys match without them, and the built-in keys are not priced then. Tested on the recorded host: 1,482 data points from it, 7,866 others, 8,093 counted on custom keys.

## Not built, and why

- **The made-up answers stay** for what no tenant returned: a billing metric that names its hosts, and hosts in the other two modes. Each test says which it is.
- **The other reads of a scan were not recaptured.** The scan test of the recorded host answers the metric inventory, the readers and the query log as on Dec 20 to 24.
- **The allowance of metric data points a Full-Stack host includes is not modeled.** The billing events do not say how many of the `fullstack` data points it covered, so that row of the billed usage is priced in full and says it can be too high.
