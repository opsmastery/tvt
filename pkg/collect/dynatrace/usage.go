package dynatrace

import (
	"context"
	"sort"
	"time"
)

// SourceQueryLogView is the usage CSV's source for a dashboard the query
// log shows opened.
const SourceQueryLogView = "query-log-view"

// AssetUsage is when a stored asset was last used.
type AssetUsage struct {
	Kind, ID, Name string
	LastUsed       time.Time
	Source         string
}

// AssetGap is an asset tvt has no usage evidence for, and why.
type AssetGap struct {
	Kind, ID, Name string
	Reason         string
}

// UsageResult is the usage of the tenant's own stored assets.
type UsageResult struct {
	Usage []AssetUsage
	Gaps  []AssetGap
	// Detectors, SLOs, Dashboards and Notebooks count the assets read.
	// Ready-made documents that ship with an app are not counted.
	Detectors, SLOs, Dashboards, Notebooks int
	// LogFrom is the earliest query the log holds in the window: views
	// before it cannot be seen. Zero when the log is empty.
	LogFrom      time.Time
	ScannedBytes int64
}

// Usage reads when each dashboard was last opened, from the last days
// days of the query log: the Dashboards app names the dashboard on every
// tile query it runs. A dashboard with no logged view gets no row, so
// nothing is ever retired for want of evidence. Neither does an anomaly
// detector, an SLO or a notebook: an evaluation is not a use, and opening
// a notebook runs no query, so the log shows no view of one.
func (c *Client) Usage(ctx context.Context, days int) (UsageResult, error) {
	var res UsageResult
	detectors, err := c.AnomalyDetectors(ctx)
	if err != nil {
		return res, err
	}
	slos, err := c.SLOs(ctx)
	if err != nil {
		return res, err
	}
	docs, _, err := c.Documents(ctx)
	if err != nil {
		return res, err
	}
	logged, scanned, err := c.QueryLog(ctx, days)
	if err != nil {
		return res, err
	}
	res.ScannedBytes = scanned
	for _, l := range logged {
		if res.LogFrom.IsZero() || l.First.Before(res.LogFrom) {
			res.LogFrom = l.First
		}
	}
	viewed := map[string]DashboardView{}
	for _, v := range ObservedReads(logged).Views {
		viewed[v.ID] = v
	}
	const (
		noEvaluation = "the query log shows evaluations, not use: tvt has no evidence of when it last mattered"
		noNotebook   = "opening a notebook runs no query, so the query log shows no view of it"
		noView       = "no view in the query log"
	)
	for _, r := range detectors {
		res.Detectors++
		res.Gaps = append(res.Gaps, AssetGap{Kind: r.Kind, ID: r.ID, Name: r.Name, Reason: noEvaluation})
	}
	for _, r := range slos {
		res.SLOs++
		res.Gaps = append(res.Gaps, AssetGap{Kind: r.Kind, ID: r.ID, Name: r.Name, Reason: noEvaluation})
	}
	for _, r := range docs {
		if r.ReadyMade {
			continue
		}
		switch r.Kind {
		case KindNotebook:
			res.Notebooks++
			res.Gaps = append(res.Gaps, AssetGap{Kind: r.Kind, ID: r.ID, Name: r.Name, Reason: noNotebook})
		case KindDashboard:
			res.Dashboards++
			if v, ok := viewed[r.ID]; ok {
				res.Usage = append(res.Usage, AssetUsage{Kind: r.Kind, ID: r.ID, Name: r.Name, LastUsed: v.Last, Source: SourceQueryLogView})
			} else {
				res.Gaps = append(res.Gaps, AssetGap{Kind: r.Kind, ID: r.ID, Name: r.Name, Reason: noView})
			}
		}
	}
	sort.Slice(res.Usage, func(i, j int) bool { return res.Usage[i].ID < res.Usage[j].ID })
	sort.SliceStable(res.Gaps, func(i, j int) bool {
		if res.Gaps[i].Kind != res.Gaps[j].Kind {
			return res.Gaps[i].Kind < res.Gaps[j].Kind
		}
		return res.Gaps[i].ID < res.Gaps[j].ID
	})
	return res, nil
}
