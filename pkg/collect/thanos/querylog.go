// Package thanos reads Thanos Query Frontend's log as a query-log source.
package thanos

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/opsmastery/tvt/internal/logfile"
	"github.com/opsmastery/tvt/internal/logfmt"
	"github.com/opsmastery/tvt/pkg/collect"
)

// Source is the LoggedQuery.Source of queries read from this log.
const Source = "thanos"

// QueryLog reads Thanos Query Frontend's `msg="slow query detected"` lines
// (--query-frontend.log-queries-longer-than=-1s logs every request). Each
// carries the query (param_query), the path, remote_user (the basic-auth
// user, or the header --query-frontend.slow-query-logs-user-header names),
// remote_addr, and from Grafana grafana_dashboard_uid and grafana_panel_id.
// Lines may be logfmt or JSON (--log.format=json).
//
// Only PromQL queries count (paths ending /api/v1/query and query_range);
// metadata calls (labels, series) don't. The `msg="query stats"` lines that
// --query-frontend.force-query-stats adds repeat each query without the
// Grafana fields, so they are not read. The frontend doesn't log the user
// agent: rule evaluations a Thanos Ruler sends through it count as reads,
// which only keeps more.
type QueryLog struct {
	// Paths are files or glob patterns. Lines may be plain or in the CRI
	// container log format; .gz files are decompressed.
	Paths []string
	// Now returns the current time. Defaults to time.Now.
	Now func() time.Time
	// Archived marks files rebuilt from an archive (scan --skip-probe):
	// Coverage ends at their last entry instead of at now.
	Archived bool
}

var (
	_ collect.QueryLogSource = (*QueryLog)(nil)
	_ collect.ProbeSource    = (*QueryLog)(nil)
)

// slowLine is one parsed slow query line.
type slowLine struct {
	at time.Time
	kv map[string]string
}

func (l slowLine) query() string { return l.kv["param_query"] }

// isQuery: a PromQL query (not a metadata call).
func (l slowLine) isQuery() bool {
	p := l.kv["path"]
	return l.query() != "" && (strings.HasSuffix(p, "/api/v1/query") || strings.HasSuffix(p, "/api/v1/query_range"))
}

// field is a logged value, empty for Thanos's "-" placeholder.
func (l slowLine) field(k string) string {
	if v := l.kv[k]; v != "-" {
		return v
	}
	return ""
}

func (q *QueryLog) now() time.Time {
	if q.Now != nil {
		return q.Now()
	}
	return time.Now()
}

// Queries returns the PromQL queries logged at or after since, oldest
// first. Actor is remote_user, Client the requesting IP.
func (q *QueryLog) Queries(ctx context.Context, since time.Time) ([]collect.LoggedQuery, error) {
	var out []collect.LoggedQuery
	err := q.scan(ctx, since, func(l slowLine) {
		if !l.isQuery() {
			return
		}
		if _, probe := collect.ProbeNonce(l.query()); probe || collect.IsReplay(l.query()) {
			return
		}
		lq := collect.LoggedQuery{
			Source:       Source,
			Expr:         l.query(),
			Language:     "promql",
			At:           l.at,
			Actor:        l.field("remote_user"),
			Client:       clientIP(l.kv["remote_addr"]),
			DashboardUID: l.field("grafana_dashboard_uid"),
			// Measured cost (S6 item 2), with --query-frontend.force-query-stats.
			Samples: nonNegative(l.kv["total_samples_loaded"]),
			Instant: strings.HasSuffix(l.kv["path"], "/api/v1/query"),
		}
		if lq.DashboardUID != "" {
			lq.PanelID, _ = strconv.Atoi(l.field("grafana_panel_id"))
		}
		out = append(out, lq)
	})
	if err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out, nil
}

// clientIP is remote_addr without its port; empty when it isn't an address.
func clientIP(addr string) string {
	if ap, err := netip.ParseAddrPort(addr); err == nil {
		return ap.Addr().Unmap().String()
	}
	if a, err := netip.ParseAddr(addr); err == nil {
		return a.Unmap().String()
	}
	return ""
}

// nonNegative reads a logged count; 0 when it is missing or invalid.
func nonNegative(s string) int64 {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// ProbeSeen reports whether the log holds tvt's marker query for nonce.
func (q *QueryLog) ProbeSeen(ctx context.Context, nonce string) (bool, error) {
	found := false
	err := q.scan(ctx, time.Time{}, func(l slowLine) {
		if n, ok := collect.ProbeNonce(l.query()); ok && n == nonce && l.isQuery() {
			found = true
		}
	})
	return found, err
}

// Coverage is the share of the window the log covers. The frontend writes
// no heartbeat, so it is the share after the first slow query line; the
// probe is what proves the log is still written.
func (q *QueryLog) Coverage(ctx context.Context, since time.Time) (float64, error) {
	now := q.now()
	if !since.Before(now) {
		return 0, fmt.Errorf("thanos query log: coverage window starts at %s, not before now", since.Format(time.RFC3339))
	}
	cov := logfile.NewCoverage(since, now, 0)
	cov.Archived = q.Archived
	if err := q.scan(ctx, time.Time{}, func(l slowLine) { cov.Add(l.at, false) }); err != nil {
		return 0, err
	}
	return cov.Value(), nil
}

var (
	// errNotThanosLog means no line in a non-empty file parsed as a Thanos
	// log line.
	errNotThanosLog = errors.New("no line parsed as a Thanos log line (logfmt or JSON with ts and caller)")
	// errNoSlowQueries means the frontend logged query stats but no slow
	// queries: it runs without --query-frontend.log-queries-longer-than.
	errNoSlowQueries = errors.New(`"query stats" lines but no "slow query detected" lines: run Thanos Query Frontend with --query-frontend.log-queries-longer-than=-1s (docs/query-logs.md)`)
)

// scan calls fn for every slow query line at or after since. The file may
// hold all of the frontend's log; a non-empty file with no Thanos log line
// at all is an error, and so is one with query stats but no slow queries.
func (q *QueryLog) scan(ctx context.Context, since time.Time, fn func(slowLine)) error {
	files, err := logfile.Expand(q.Paths)
	if err != nil {
		return fmt.Errorf("thanos query log: %w", err)
	}
	for _, path := range files {
		var lines, thanos, slow, stats int
		err := logfile.ScanContainerFile(ctx, path, func(raw []byte) {
			lines++
			kv := parseLine(raw)
			at, err := time.Parse(time.RFC3339Nano, kv["ts"])
			if err != nil || kv["caller"] == "" {
				return
			}
			thanos++
			switch kv["msg"] {
			case "query stats":
				stats++
				return
			case "slow query detected":
				slow++
			default:
				return
			}
			if at.Before(since) {
				return
			}
			fn(slowLine{at: at, kv: kv})
		})
		switch {
		case err != nil:
		case lines > 0 && thanos == 0:
			err = errNotThanosLog
		case stats > 0 && slow == 0:
			err = errNoSlowQueries
		}
		if err != nil {
			return fmt.Errorf("thanos query log %s: %w", path, err)
		}
	}
	return nil
}

// parseLine reads a logfmt or JSON (--log.format=json) line into strings.
func parseLine(raw []byte) map[string]string {
	t := bytes.TrimSpace(raw)
	if len(t) == 0 || t[0] != '{' {
		return logfmt.Parse(raw)
	}
	var m map[string]any
	d := json.NewDecoder(bytes.NewReader(t))
	d.UseNumber()
	if d.Decode(&m) != nil {
		return nil
	}
	kv := make(map[string]string, len(m))
	for k, v := range m {
		switch v := v.(type) {
		case string:
			kv[k] = v
		case json.Number:
			kv[k] = v.String()
		case bool:
			kv[k] = strconv.FormatBool(v)
		}
	}
	return kv
}
