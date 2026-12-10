package datadog

import (
	"context"
	"errors"
	"fmt"
	"net/http"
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
	SourceAlertingNow = "alerting-now"
	SourceLastChange  = "last-state-change"
	SourceSLOAlerting = "slo-alerting-now"
	SourceAuditView   = "audit-view"
	SourceAuditNoView = "audit-no-view"
	// SourceDashboardWidget is an SLO shown on a dashboard, as used as it.
	SourceDashboardWidget = "dashboard-widget"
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

// Options holds settings for Usage.
type Options struct {
	// Now is the time of the read; zero means the current time. The state
	// read is always live, so only tests set it.
	Now time.Time
}

// Result is the usage of every asset, and the assets without evidence.
type Result struct {
	Usage []Usage
	Gaps  []Gap
	// Monitors, Dashboards and SLOs count the assets read.
	Monitors, Dashboards, SLOs int
	// AuditFrom is where complete Audit Trail history starts; zero when
	// Audit Trail is not readable, with AuditGap saying why.
	AuditFrom time.Time
	AuditGap  string
}

const (
	pageSize = 100
	maxPages = 10000
)

type monitor struct {
	ID                   int64  `json:"id"`
	Name                 string `json:"name"`
	Type                 string `json:"type"`
	Query                string `json:"query"`
	OverallState         string `json:"overall_state"`
	OverallStateModified string `json:"overall_state_modified"`
}

// sloRef finds the SLO id in an SLO alert's query: error_budget("id") or
// burn_rate("id").
var sloRef = regexp.MustCompile(`(?:error_budget|burn_rate)\("([^"]+)"\)`)

// Usage reads every monitor, dashboard and SLO and works out when each was
// last used (ADR 0014).
func (c *Client) Usage(ctx context.Context, o Options) (Result, error) {
	var r Result
	if o.Now.IsZero() {
		o.Now = time.Now().UTC()
	}
	monitors, err := c.monitors(ctx)
	if err != nil {
		return r, err
	}
	r.Monitors = len(monitors)
	sloAlerting := map[string]bool{}
	for _, m := range monitors {
		id := strconv.FormatInt(m.ID, 10)
		u, ok := monitorUsage(m, o.Now)
		if !ok {
			r.Gaps = append(r.Gaps, Gap{Kind: KindMonitor, ID: id, Title: m.Name, Reason: "not alerting, and Datadog gives no time for its last state change"})
			continue
		}
		r.Usage = append(r.Usage, u)
		// An SLO alert firing now is a use of its SLO, now.
		if m.Type == "slo alert" && u.Source == SourceAlertingNow {
			for _, sm := range sloRef.FindAllStringSubmatch(m.Query, -1) {
				sloAlerting[sm[1]] = true
			}
		}
	}

	views, err := c.auditViews(ctx, o.Now, &r)
	if err != nil {
		return r, err
	}
	// view gives an asset's row from Audit Trail: its last browser view,
	// or, with none, the start of complete history (it was not viewed
	// since then, so its last use is no later).
	// An asset made after history starts was not viewed since it was
	// made: its creation is the bound.
	view := func(kind, id, title string, created time.Time) (Usage, bool) {
		if r.AuditFrom.IsZero() {
			return Usage{}, false
		}
		bound := r.AuditFrom
		if created.After(bound) {
			bound = created
		}
		u := Usage{Kind: kind, ID: id, Title: title, LastUsed: bound, Source: SourceAuditNoView}
		if t, ok := views[kind+"/"+id]; ok {
			u.LastUsed, u.Source = t, SourceAuditView
		}
		return u, true
	}

	dashboards, err := c.dashboards(ctx)
	if err != nil {
		return r, err
	}
	r.Dashboards = len(dashboards)
	dashUsed := map[string]time.Time{}
	for _, d := range dashboards {
		if u, ok := view(KindDashboard, d.ID, d.Title, parseTime(d.CreatedAt)); ok {
			r.Usage = append(r.Usage, u)
			dashUsed[d.ID] = u.LastUsed
			continue
		}
		r.Gaps = append(r.Gaps, Gap{Kind: KindDashboard, ID: d.ID, Title: d.Title, Reason: r.AuditGap})
	}

	slos, err := c.slos(ctx)
	if err != nil {
		return r, err
	}
	r.SLOs = len(slos)
	// Without every dashboard's widgets, an SLO watched only on a dashboard
	// could look unused: then SLOs get no audit rows, only gaps.
	widgetGap := ""
	shown, err := c.sloWidgets(ctx, dashUsed, slos)
	if err != nil {
		if ctx.Err() != nil {
			return r, err
		}
		widgetGap = "SLO widgets on dashboards could not be read: " + err.Error()
	}
	for _, s := range slos {
		if sloAlerting[s.ID] {
			r.Usage = append(r.Usage, Usage{Kind: KindSLO, ID: s.ID, Title: s.Name, LastUsed: o.Now, Source: SourceSLOAlerting})
			continue
		}
		if widgetGap != "" {
			r.Gaps = append(r.Gaps, Gap{Kind: KindSLO, ID: s.ID, Title: s.Name, Reason: "no SLO alert firing now; " + widgetGap})
			continue
		}
		if u, ok := view(KindSLO, s.ID, s.Name, time.Unix(s.CreatedAt, 0).UTC()); ok {
			// Seen on a dashboard: at least as used as the dashboard.
			if t := shown[s.ID]; t.After(u.LastUsed) {
				u.LastUsed, u.Source = t, SourceDashboardWidget
			}
			r.Usage = append(r.Usage, u)
			continue
		}
		r.Gaps = append(r.Gaps, Gap{Kind: KindSLO, ID: s.ID, Title: s.Name, Reason: "no SLO alert firing now; " + r.AuditGap})
	}
	sort.Slice(r.Usage, func(i, j int) bool {
		if r.Usage[i].Kind != r.Usage[j].Kind {
			return r.Usage[i].Kind < r.Usage[j].Kind
		}
		return r.Usage[i].ID < r.Usage[j].ID
	})
	return r, nil
}

// monitorUsage applies ADR 0014's monitor rule: a monitor alerting now was
// used now; any other cannot have alerted after its last state change, so
// that change is an upper bound on its last use.
func monitorUsage(m monitor, now time.Time) (Usage, bool) {
	u := Usage{Kind: KindMonitor, ID: strconv.FormatInt(m.ID, 10), Title: m.Name}
	if alerting(m.OverallState) {
		u.LastUsed, u.Source = now, SourceAlertingNow
		return u, true
	}
	// Without the time of the last change there is no bound: creation is
	// not one, since nothing proves the monitor never changed state.
	changed := parseTime(m.OverallStateModified)
	if changed.IsZero() {
		return u, false
	}
	u.LastUsed, u.Source = changed, SourceLastChange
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
	ID        string `json:"id"`
	Title     string `json:"title"`
	CreatedAt string `json:"created_at"`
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
	ID        string `json:"id"`
	Name      string `json:"name"`
	CreatedAt int64  `json:"created_at"` // Unix seconds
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

func alerting(state string) bool { return state == "Alert" || state == "Warn" }

// sloWidgets returns, per SLO id, the latest last_used of a dashboard that
// shows it: an slo widget naming it, or an slo_list or powerpack widget,
// which can show any SLO. People may watch an SLO only through a
// dashboard, without opening its page. It reads each dashboard in used
// (those with a row) once.
func (c *Client) sloWidgets(ctx context.Context, used map[string]time.Time, slos []slo) (map[string]time.Time, error) {
	shown := map[string]time.Time{}
	if len(used) == 0 || len(slos) == 0 {
		return shown, nil
	}
	ids := make([]string, 0, len(used))
	for id := range used {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	raise := func(id string, t time.Time) {
		if t.After(shown[id]) {
			shown[id] = t
		}
	}
	for _, id := range ids {
		var d struct {
			Widgets []widget `json:"widgets"`
		}
		if err := c.getJSON(ctx, "/api/v1/dashboard/"+url.PathEscape(id), nil, &d); err != nil {
			// Deleted since it was listed: it shows nothing now.
			var h *HTTPError
			if errors.As(err, &h) && h.Status == http.StatusNotFound {
				continue
			}
			return nil, err
		}
		named, any := sloRefs(d.Widgets)
		for _, s := range named {
			raise(s, used[id])
		}
		if any {
			for _, s := range slos {
				raise(s.ID, used[id])
			}
		}
	}
	return shown, nil
}

type widget struct {
	Definition struct {
		Type    string   `json:"type"`
		SLOID   string   `json:"slo_id"`
		Widgets []widget `json:"widgets"` // group widgets
	} `json:"definition"`
}

// sloRefs walks widgets, groups included, and returns the SLO ids slo
// widgets name, and whether any widget can show SLOs not named (slo_list,
// powerpack).
func sloRefs(ws []widget) (named []string, any bool) {
	for _, w := range ws {
		switch w.Definition.Type {
		case "slo":
			if w.Definition.SLOID != "" {
				named = append(named, w.Definition.SLOID)
			}
		case "slo_list", "powerpack":
			any = true
		}
		n, a := sloRefs(w.Definition.Widgets)
		named, any = append(named, n...), any || a
	}
	return named, any
}
