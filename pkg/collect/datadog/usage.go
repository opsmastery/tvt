package datadog

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"time"
)

// Asset kinds, as opsmk names them.
const (
	KindMonitor   = "monitor"
	KindDashboard = "dashboard"
	KindSLO       = "slo"
)

// Evidence sources written in the usage CSV's source column.
const (
	SourceAlertingNow    = "alerting-now"
	SourceAlertEvent     = "alert-event"
	SourceStateUnchanged = "state-unchanged"
	SourceNoAlertEvent   = "no-alert-event"
	SourceSLOAlert       = "slo-alert"
)

// Usage is one asset's last use. LastUsed is the latest time the asset
// could have been used: a time a use was seen, or an upper bound from the
// evidence (Source says which). It is never zero.
type Usage struct {
	Kind, ID, Title string
	LastUsed        time.Time
	Source          string
}

// Gap is an asset tvt has no usage evidence for, and why.
type Gap struct {
	Kind, ID, Title string
	Reason          string
}

// Options sets the evidence window.
type Options struct {
	Now time.Time
	// Window is how far back to look for use.
	Window time.Duration
	// EventRetention is how long the account keeps events. Alert events
	// are only trusted to be complete over the shorter of Window and this.
	EventRetention time.Duration
}

// Result is the usage of every asset, and the assets without evidence.
type Result struct {
	Usage []Usage
	Gaps  []Gap
	// EventsFrom is the start of the window alert events cover.
	EventsFrom time.Time
	// Monitors, Dashboards and SLOs count the assets read.
	Monitors, Dashboards, SLOs int
}

const (
	pageSize  = 100
	eventPage = 1000
	maxPages  = 10000
)

type monitor struct {
	ID                   int64  `json:"id"`
	Name                 string `json:"name"`
	Type                 string `json:"type"`
	Query                string `json:"query"`
	OverallState         string `json:"overall_state"`
	OverallStateModified string `json:"overall_state_modified"`
	Created              string `json:"created"`
}

// sloRef finds the SLO id in an SLO alert's query: error_budget("id") or
// burn_rate("id").
var sloRef = regexp.MustCompile(`(?:error_budget|burn_rate)\("([^"]+)"\)`)

// Usage reads every monitor, dashboard and SLO and works out when each was
// last used (ADR 0014). A missing scope for alert events is an error: the
// monitor rules depend on them.
func (c *Client) Usage(ctx context.Context, o Options) (Result, error) {
	var r Result
	if o.Now.IsZero() {
		o.Now = time.Now().UTC()
	}
	ew := o.Window
	if o.EventRetention > 0 && o.EventRetention < ew {
		ew = o.EventRetention
	}
	r.EventsFrom = o.Now.Add(-ew)

	monitors, err := c.monitors(ctx)
	if err != nil {
		return r, err
	}
	alerts, err := c.lastAlerts(ctx, r.EventsFrom, o.Now)
	if err != nil {
		return r, err
	}
	r.Monitors = len(monitors)
	sloAlert := map[string]time.Time{}
	for _, m := range monitors {
		id := strconv.FormatInt(m.ID, 10)
		u, ok := monitorUsage(m, alerts[m.ID], r.EventsFrom, o.Now)
		if !ok {
			r.Gaps = append(r.Gaps, Gap{Kind: KindMonitor, ID: id, Title: m.Name, Reason: "no state change time"})
			continue
		}
		r.Usage = append(r.Usage, u)
		// An SLO alert that fired is a use of its SLO.
		if m.Type == "slo alert" && (u.Source == SourceAlertEvent || u.Source == SourceAlertingNow) {
			for _, sm := range sloRef.FindAllStringSubmatch(m.Query, -1) {
				if u.LastUsed.After(sloAlert[sm[1]]) {
					sloAlert[sm[1]] = u.LastUsed
				}
			}
		}
	}

	dashboards, err := c.dashboards(ctx)
	if err != nil {
		return r, err
	}
	r.Dashboards = len(dashboards)
	for _, d := range dashboards {
		r.Gaps = append(r.Gaps, Gap{Kind: KindDashboard, ID: d.ID, Title: d.Title, Reason: "views are in Audit Trail, not read yet"})
	}

	slos, err := c.slos(ctx)
	if err != nil {
		return r, err
	}
	r.SLOs = len(slos)
	for _, s := range slos {
		if t, ok := sloAlert[s.ID]; ok {
			r.Usage = append(r.Usage, Usage{Kind: KindSLO, ID: s.ID, Title: s.Name, LastUsed: t, Source: SourceSLOAlert})
			continue
		}
		r.Gaps = append(r.Gaps, Gap{Kind: KindSLO, ID: s.ID, Title: s.Name, Reason: "no SLO alert fired, and views are in Audit Trail, not read yet"})
	}
	sort.Slice(r.Usage, func(i, j int) bool {
		if r.Usage[i].Kind != r.Usage[j].Kind {
			return r.Usage[i].Kind < r.Usage[j].Kind
		}
		return r.Usage[i].ID < r.Usage[j].ID
	})
	return r, nil
}

// monitorUsage applies ADR 0014's monitor rules. lastAlert is the latest
// event at or after eventsFrom that moved into or out of Alert or Warn (the
// monitor was alerting up to then), zero when none.
func monitorUsage(m monitor, lastAlert time.Time, eventsFrom, now time.Time) (Usage, bool) {
	u := Usage{Kind: KindMonitor, ID: strconv.FormatInt(m.ID, 10), Title: m.Name}
	switch {
	case alerting(m.OverallState):
		u.LastUsed, u.Source = now, SourceAlertingNow
		return u, true
	case !lastAlert.IsZero():
		u.LastUsed, u.Source = lastAlert, SourceAlertEvent
		return u, true
	}
	changed := parseTime(m.OverallStateModified)
	if changed.IsZero() {
		changed = parseTime(m.Created) // never changed state since it was made
	}
	if changed.IsZero() {
		return u, false
	}
	// Not alerting now, so it cannot have been alerting after its last
	// change: that change is an upper bound either way.
	u.LastUsed, u.Source = changed, SourceStateUnchanged
	if !changed.Before(eventsFrom) {
		u.Source = SourceNoAlertEvent
	}
	return u, true
}

func parseTime(s string) time.Time {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999-07:00"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

func (c *Client) monitors(ctx context.Context) ([]monitor, error) {
	var all []monitor
	for page := 0; page < maxPages; page++ {
		var batch []monitor
		q := url.Values{"page": {strconv.Itoa(page)}, "page_size": {strconv.Itoa(pageSize)}}
		if err := c.getJSON(ctx, "/api/v1/monitor", q, &batch); err != nil {
			return nil, err
		}
		all = append(all, batch...)
		if len(batch) < pageSize {
			return all, nil
		}
	}
	return nil, fmt.Errorf("datadog: /api/v1/monitor: more than %d pages", maxPages)
}

type dashboard struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

func (c *Client) dashboards(ctx context.Context) ([]dashboard, error) {
	var all []dashboard
	for start := 0; start < maxPages*pageSize; start += pageSize {
		var resp struct {
			Dashboards []dashboard `json:"dashboards"`
		}
		q := url.Values{"count": {strconv.Itoa(pageSize)}, "start": {strconv.Itoa(start)}}
		if err := c.getJSON(ctx, "/api/v1/dashboard", q, &resp); err != nil {
			return nil, err
		}
		all = append(all, resp.Dashboards...)
		if len(resp.Dashboards) < pageSize {
			return all, nil
		}
	}
	return nil, fmt.Errorf("datadog: /api/v1/dashboard: more than %d pages", maxPages)
}

type slo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (c *Client) slos(ctx context.Context) ([]slo, error) {
	var all []slo
	for off := 0; off < maxPages*pageSize; off += pageSize {
		var resp struct {
			Data []slo `json:"data"`
		}
		q := url.Values{"limit": {strconv.Itoa(pageSize)}, "offset": {strconv.Itoa(off)}}
		if err := c.getJSON(ctx, "/api/v1/slo", q, &resp); err != nil {
			return nil, err
		}
		all = append(all, resp.Data...)
		if len(resp.Data) < pageSize {
			return all, nil
		}
	}
	return nil, fmt.Errorf("datadog: /api/v1/slo: more than %d pages", maxPages)
}

// lastAlerts returns, per monitor id, the latest event in [from, to] whose
// transition starts or ends in Alert or Warn: up to that time the monitor
// was alerting.
func (c *Client) lastAlerts(ctx context.Context, from, to time.Time) (map[int64]time.Time, error) {
	last := map[int64]time.Time{}
	cursor := ""
	for page := 0; page < maxPages; page++ {
		q := url.Values{
			"filter[query]": {"source:alert"},
			"filter[from]":  {from.Format(time.RFC3339)},
			"filter[to]":    {to.Format(time.RFC3339)},
			"page[limit]":   {strconv.Itoa(eventPage)},
		}
		if cursor != "" {
			q.Set("page[cursor]", cursor)
		}
		var resp struct {
			Data []struct {
				Attributes struct {
					Timestamp  string `json:"timestamp"`
					Attributes struct {
						MonitorID int64 `json:"monitor_id"`
						Monitor   struct {
							Transition struct {
								Source      string `json:"source_state"`
								Destination string `json:"destination_state"`
							} `json:"transition"`
						} `json:"monitor"`
					} `json:"attributes"`
				} `json:"attributes"`
			} `json:"data"`
			Meta struct {
				Page struct {
					After string `json:"after"`
				} `json:"page"`
			} `json:"meta"`
		}
		if err := c.getJSON(ctx, "/api/v2/events", q, &resp); err != nil {
			return nil, err
		}
		for _, e := range resp.Data {
			a := e.Attributes.Attributes
			if tr := a.Monitor.Transition; !alerting(tr.Destination) && !alerting(tr.Source) {
				continue
			}
			t := parseTime(e.Attributes.Timestamp)
			if a.MonitorID != 0 && t.After(last[a.MonitorID]) {
				last[a.MonitorID] = t
			}
		}
		if resp.Meta.Page.After == "" || len(resp.Data) == 0 {
			return last, nil
		}
		cursor = resp.Meta.Page.After
	}
	return nil, fmt.Errorf("datadog: /api/v2/events: more than %d pages", maxPages)
}

func alerting(state string) bool { return state == "Alert" || state == "Warn" }
