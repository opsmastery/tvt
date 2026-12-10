package datadog

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// viewQuery selects what Audit Trail records when someone opens a
// dashboard or an SLO in a browser: the page's own GET of the asset, made
// with the user's session. tvt's reads use API keys, so they never match.
const viewQuery = `@evt.name:Request @auth_method:SESSION @http.method:GET ` +
	`(@http.url_details.path:\/api\/v1\/dashboard\/* OR @http.url_details.path:\/api\/v1\/slo\/*)`

// auditLookback is how far back tvt asks for Audit Trail history; Datadog
// returns what its retention keeps.
const auditLookback = 15 * 31 * 24 * time.Hour

type auditEvent struct {
	Attributes struct {
		Timestamp  string `json:"timestamp"`
		Attributes struct {
			HTTP struct {
				URLDetails struct {
					Path string `json:"path"`
				} `json:"url_details"`
			} `json:"http"`
		} `json:"attributes"`
	} `json:"attributes"`
}

type auditPage struct {
	Data []auditEvent `json:"data"`
	Meta struct {
		Page struct {
			After string `json:"after"`
		} `json:"page"`
	} `json:"meta"`
}

// auditViews returns each dashboard's and SLO's last browser view, keyed
// "dashboard/<id>" or "slo/<id>", and sets r.AuditFrom to where complete
// history starts: the oldest event Datadog still keeps, or the last time
// Audit Trail was switched, whichever is later (a gap while it was off
// would hide views). When Audit Trail is not readable it sets r.AuditGap
// and returns no views: the assets stay gaps.
func (c *Client) auditViews(ctx context.Context, now time.Time, r *Result) (map[string]time.Time, error) {
	from := now.Add(-auditLookback)
	oldest, err := c.auditEdge(ctx, "*", from, now, "timestamp")
	switch {
	case Forbidden(err):
		r.AuditGap = "views are in Audit Trail, which this key cannot read (needs audit_logs_read, and Audit Trail enabled)"
		return nil, nil
	case err != nil:
		return nil, err
	case oldest.IsZero():
		r.AuditGap = "views are in Audit Trail, which holds no events yet"
		return nil, nil
	}
	start := oldest
	switched, err := c.auditEdge(ctx, `@evt.name:"Audit Trail" @asset.type:audit_trail_state`, from, now, "-timestamp")
	if err != nil {
		return nil, err
	}
	if switched.After(start) {
		start = switched
	}
	r.AuditFrom = start

	views := map[string]time.Time{}
	cursor := ""
	for page := 0; page < maxPages; page++ {
		q := url.Values{
			"filter[query]": {viewQuery},
			"filter[from]":  {start.Format(time.RFC3339Nano)},
			"filter[to]":    {now.Format(time.RFC3339Nano)},
			"page[limit]":   {"1000"},
		}
		if cursor != "" {
			q.Set("page[cursor]", cursor)
		}
		var p auditPage
		if err := c.getJSON(ctx, "/api/v2/audit/events", q, &p); err != nil {
			return nil, err
		}
		for _, e := range p.Data {
			key := viewKey(e.Attributes.Attributes.HTTP.URLDetails.Path)
			t := parseTime(e.Attributes.Timestamp)
			if key != "" && t.After(views[key]) {
				views[key] = t
			}
		}
		if p.Meta.Page.After == "" || len(p.Data) == 0 {
			return views, nil
		}
		cursor = p.Meta.Page.After
	}
	return nil, fmt.Errorf("datadog: /api/v2/audit/events: more than %d pages", maxPages)
}

// auditEdge returns the timestamp of the first event matching query in
// [from, to], in the given sort order; zero when there is none.
func (c *Client) auditEdge(ctx context.Context, query string, from, to time.Time, sort string) (time.Time, error) {
	q := url.Values{
		"filter[query]": {query},
		"filter[from]":  {from.Format(time.RFC3339Nano)},
		"filter[to]":    {to.Format(time.RFC3339Nano)},
		"sort":          {sort},
		"page[limit]":   {strconv.Itoa(1)},
	}
	var p auditPage
	if err := c.getJSON(ctx, "/api/v2/audit/events", q, &p); err != nil {
		return time.Time{}, err
	}
	if len(p.Data) == 0 {
		return time.Time{}, nil
	}
	return parseTime(p.Data[0].Attributes.Timestamp), nil
}

// viewKey maps an API path to "dashboard/<id>" or "slo/<id>". List and
// search paths (/api/v1/dashboard/lists, /api/v1/slo/search) give keys no
// asset has, so they never count as a view.
func viewKey(path string) string {
	for _, k := range []struct{ prefix, kind string }{{"/api/v1/dashboard/", KindDashboard}, {"/api/v1/slo/", KindSLO}} {
		if rest, ok := strings.CutPrefix(path, k.prefix); ok {
			id, _, _ := strings.Cut(rest, "/")
			if id != "" {
				return k.kind + "/" + id
			}
		}
	}
	return ""
}
