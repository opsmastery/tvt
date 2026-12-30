# Sample scan

`tvt.db` in this folder is a finished `tvt scan`, so you can see a report before you connect tvt to anything. No backend, no token and no network are needed:

```sh
tvt report --db sample/tvt.db
tvt why --db sample/tvt.db shop_cart_operations_total
```

`tvt report` writes `report.html` and `report.json` in the current folder.

What it is:

- A scan of [tvt-lab](https://github.com/opsmastery/tvt-lab), a small local Grafana, Prometheus and Loki stack seeded with known waste and known readers. Nothing in it comes from a real company.
- Built by the release from the recorded answers in the repo's `testdata/lab`, at a fixed scan time of 2026-11-15, priced with the `grafana-cloud-pro` preset. Two builds of one release write the same file, and the scan names the release that built it.
- Honest about its limits: the lab's logs cover less than 1% of the 30-day window, and the report says so under evidence gaps. Read the numbers as an example of the report, not as a result.

The file is not in the Git repository. To build it from a checkout: `make sample`.
