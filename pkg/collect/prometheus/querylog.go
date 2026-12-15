package prometheus

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/opsmastery/tvt/internal/logfile"
	"github.com/opsmastery/tvt/pkg/collect"
)

// QueryLog reads Prometheus query log files (query_log_file): JSON lines,
// one per query.
//
// Rule evaluations (entries with ruleGroup) are not returned as queries:
// rules are collected through the rules API. They still count towards
// Coverage, because a working Prometheus with rules writes them at a steady
// rate, which makes them a heartbeat for the log itself.
type QueryLog struct {
	// Paths are files or glob patterns, e.g. /var/log/prometheus/query.log*.
	// Files ending in .gz are decompressed. Rotated files are read in any
	// order; entries are filtered by time, not by file.
	Paths []string
	// Now returns the current time. Defaults to time.Now.
	Now func() time.Time
	// Archived marks files rebuilt from an archive (scan --skip-probe):
	// Coverage ends at their last entry instead of at now.
	Archived bool
	// Bucket is the resolution of Coverage. Defaults to 10 minutes. It should
	// be longer than the slowest rule group's evaluation interval.
	Bucket time.Duration

	// The log is parsed once, the first time Queries, Coverage or
	// RuleEvaluations needs it, and kept: a production log is gigabytes,
	// mostly rule evaluations, and parsing it once per question took most
	// of a scan (issue #228). Read it after the probe wait, as scan does.
	once    sync.Once
	entries []entry
	loadErr error
}

// entry is one parsed query log line, with its repeated strings (rule
// expressions and groups, client addresses) shared.
type entry struct {
	at       time.Time
	query    string
	group    string // the rule group; "" for an API query
	rule     bool   // a rule evaluation (ruleGroup present)
	clientIP string
	samples  int64
	instant  bool
}

var (
	_ collect.QueryLogSource = (*QueryLog)(nil)
	_ collect.ProbeSource    = (*QueryLog)(nil)

	_ collect.RuleEvaluationSource = (*QueryLog)(nil)
)

// queryLogLine is one query log entry. Prometheus 3.x (slog) writes the
// timestamp as "time"; 2.x (go-kit) wrote "ts".
type queryLogLine struct {
	Time   time.Time `json:"time"`
	TS     time.Time `json:"ts"`
	Params struct {
		Query string          `json:"query"`
		Start string          `json:"start"`
		End   string          `json:"end"`
		Step  json.RawMessage `json:"step"`
	} `json:"params"`
	Stats *struct {
		Samples struct {
			TotalQueryableSamples int64 `json:"totalQueryableSamples"`
		} `json:"samples"`
	} `json:"stats"`
	RuleGroup *struct {
		Name string `json:"name"`
		File string `json:"file"`
	} `json:"ruleGroup"`
	HTTPRequest *struct {
		ClientIP string `json:"clientIP"`
		Path     string `json:"path"`
	} `json:"httpRequest"`
}

// parseQueryLogLine parses one line of a query log. ok is false for a line
// that isn't a query log entry: not JSON, no timestamp, or no query text (a
// timestamp alone would let any JSON log pass).
func parseQueryLogLine(raw []byte) (l queryLogLine, ok bool) {
	if json.Unmarshal(raw, &l) != nil || l.at().IsZero() || l.Params.Query == "" {
		return queryLogLine{}, false
	}
	return l, true
}

func (l *queryLogLine) at() time.Time {
	if !l.Time.IsZero() {
		return l.Time
	}
	return l.TS
}

// samples is the entry's totalQueryableSamples; 0 when stats weren't logged.
func (l *queryLogLine) samples() int64 {
	if l.Stats == nil {
		return 0
	}
	return l.Stats.Samples.TotalQueryableSamples
}

// instant is true for an instant query: start equals end and no step.
func (l *queryLogLine) instant() bool {
	step := strings.TrimSpace(string(l.Params.Step))
	return l.Params.Start != "" && l.Params.Start == l.Params.End && (step == "" || step == "0")
}

// RuleEvaluations returns the rule evaluations (entries with ruleGroup)
// logged at or after since, oldest first, with each one's group and
// queryable samples.
func (q *QueryLog) RuleEvaluations(ctx context.Context, since time.Time) ([]collect.RuleEvaluation, error) {
	es, err := q.load(ctx)
	if err != nil {
		return nil, err
	}
	var out []collect.RuleEvaluation
	for i := range es {
		e := &es[i]
		if !e.rule || e.at.Before(since) {
			continue
		}
		out = append(out, collect.RuleEvaluation{Source: "prometheus", Group: e.group, Expr: e.query, At: e.at, Samples: e.samples})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out, nil
}

func (q *QueryLog) now() time.Time {
	if q.Now != nil {
		return q.Now()
	}
	return time.Now()
}

// Queries returns API queries logged at or after since, oldest first.
// Client is the requesting IP; Actor, DashboardUID and PanelID stay empty
// because Prometheus doesn't log them.
func (q *QueryLog) Queries(ctx context.Context, since time.Time) ([]collect.LoggedQuery, error) {
	es, err := q.load(ctx)
	if err != nil {
		return nil, err
	}
	var out []collect.LoggedQuery
	for i := range es {
		e := &es[i]
		if e.rule || e.at.Before(since) {
			continue
		}
		if _, probe := collect.ProbeNonce(e.query); probe || collect.IsReplay(e.query) {
			continue // tvt's own marker or replay, not usage
		}
		out = append(out, collect.LoggedQuery{
			Source:   "prometheus",
			Expr:     e.query,
			Language: "promql",
			At:       e.at,
			Client:   e.clientIP,
			Samples:  e.samples,
			Instant:  e.instant,
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out, nil
}

// ProbeSeen reports whether the log holds tvt's marker query for nonce.
// It reads the files again on every call, since scan polls it while the
// backend writes, but parses only the lines that contain the nonce.
func (q *QueryLog) ProbeSeen(ctx context.Context, nonce string) (bool, error) {
	if nonce == "" {
		return false, nil
	}
	files, err := logfile.Expand(q.Paths)
	if err != nil {
		return false, fmt.Errorf("prometheus query log: %w", err)
	}
	want := []byte(nonce)
	found := false
	for _, path := range files {
		err := logfile.ScanFile(ctx, path, func(raw []byte) {
			if found || !bytes.Contains(raw, want) {
				return
			}
			l, ok := parseQueryLogLine(raw)
			if n, isProbe := collect.ProbeNonce(l.Params.Query); ok && isProbe && n == nonce && l.RuleGroup == nil {
				found = true
			}
		})
		if err != nil {
			return false, fmt.Errorf("prometheus query log %s: %w", path, err)
		}
		if found {
			return true, nil
		}
	}
	return false, nil
}

// Coverage is the share of Bucket-sized intervals between since and now that
// contain at least one log entry. Gaps (Prometheus down, logging off, host
// asleep, a missing rotated file) lower it.
//
// When the window has no rule evaluations there is no heartbeat, and an
// empty bucket may only mean nobody queried. Coverage then falls back to the
// share of the window after the log's first entry, assuming no gaps; a log
// that starts before the window covers all of it.
func (q *QueryLog) Coverage(ctx context.Context, since time.Time) (float64, error) {
	now := q.now()
	if !since.Before(now) {
		return 0, fmt.Errorf("prometheus query log: coverage window starts at %s, not before now", since.Format(time.RFC3339))
	}
	es, err := q.load(ctx)
	if err != nil {
		return 0, err
	}
	cov := logfile.NewCoverage(since, now, q.Bucket)
	cov.Archived = q.Archived
	// Entries before the window count too: they show where the log starts.
	for i := range es {
		cov.Add(es[i].at, es[i].rule)
	}
	return cov.Value(), nil
}

// load parses every file once and keeps the entries, all of them: Coverage
// needs the ones before the window too.
func (q *QueryLog) load(ctx context.Context) ([]entry, error) {
	q.once.Do(func() {
		strs := map[string]string{}
		intern := func(s string) string {
			if v, ok := strs[s]; ok {
				return v
			}
			strs[s] = s
			return s
		}
		q.loadErr = q.scan(ctx, time.Time{}, func(l *queryLogLine) {
			e := entry{at: l.at(), query: intern(l.Params.Query), samples: l.samples(), instant: l.instant()}
			if l.RuleGroup != nil {
				e.rule, e.group = true, intern(l.RuleGroup.Name)
			}
			if l.HTTPRequest != nil {
				e.clientIP = intern(l.HTTPRequest.ClientIP)
			}
			q.entries = append(q.entries, e)
		})
		if q.loadErr != nil {
			q.entries = nil
		}
	})
	return q.entries, q.loadErr
}

// errNotQueryLog means no line in a non-empty file parsed as a query log entry.
var errNotQueryLog = errors.New("no line parsed as a Prometheus query log entry")

// scan calls fn for every well-formed entry at or after since, across all
// files matched by Paths. Malformed lines (for example a partial last line
// still being written) are skipped, but a file where no line parses is an
// error: it is probably not a query log.
func (q *QueryLog) scan(ctx context.Context, since time.Time, fn func(*queryLogLine)) error {
	files, err := logfile.Expand(q.Paths)
	if err != nil {
		return fmt.Errorf("prometheus query log: %w", err)
	}
	for _, path := range files {
		var lines, parsed int
		err := logfile.ScanFile(ctx, path, func(raw []byte) {
			lines++
			l, ok := parseQueryLogLine(raw)
			if !ok {
				return
			}
			parsed++
			if !l.at().Before(since) {
				fn(&l)
			}
		})
		if err == nil && lines > 0 && parsed == 0 {
			err = errNotQueryLog
		}
		if err != nil {
			return fmt.Errorf("prometheus query log %s: %w", path, err)
		}
	}
	return nil
}
