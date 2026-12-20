# S14: alert noise II

**Status:** Moved Nov 28, 2026: firing-history work moved to the separate Alert Quality Analyzer; nothing left to build here.

**Done when:** n/a.

## Where the items went

1. **Firing-history classes** (transient, fires during maintenance, co-firing duplicates, silent for 90 days): Alert Quality Analyzer.
2. **Overlapping wildcard and specific alerts:** stays in tvt as S13 item 4, because it needs only the rule expressions.
3. **Delivery failures** (`alertmanager_notifications_failed_total` per integration): Alert Quality Analyzer.

S13's former item 3, **thresholds against a robust baseline** (median and MAD over 14 days), and the roadmap's **alerts per incident** also moved to the Alert Quality Analyzer, which backtests every proposed threshold against past incidents. The file is kept so sprint numbers stay stable.
