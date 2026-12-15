package grafana

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/opsmastery/tvt/internal/logfile"
	"github.com/opsmastery/tvt/internal/logfmt"
	"github.com/opsmastery/tvt/pkg/collect"
)

// RouterLog reads Grafana's own log with router logging on
// (GF_SERVER_ROUTER_LOGGING=true) and reports dashboard loads: one
// "Request Completed" line per GET /api/dashboards/uid/:uid (Grafana 11 and
// older, and API clients) or per GET of a dashboard through the Kubernetes-
// style API, /apis/dashboard.grafana.app/<version>/namespaces/<ns>/dashboards/
// <uid>/dto (the Grafana 12 frontend).
type RouterLog struct {
	// Paths are files or glob patterns, e.g. /var/lib/grafana/logs/grafana.log*.
	Paths []string
	// ExcludeUsers are logins whose loads are not views, typically tvt's own
	// service account (Client.Login) and other automation.
	ExcludeUsers []string
	// OrgID keeps only loads in this organization (Client.OrgID). The log
	// holds every organization's requests, and dashboard UIDs are only
	// unique within one. Zero keeps all, each view tagged with its org.
	OrgID int64
	// Now returns the current time. Defaults to time.Now.
	Now func() time.Time
	// Archived marks files rebuilt from an archive (scan --skip-probe):
	// Coverage ends at their last line instead of at now.
	Archived bool
}

var _ collect.ViewSource = (*RouterLog)(nil)

const (
	dashboardHandler = "/api/dashboards/uid/:uid"
	// appsHandler is the route Grafana 12 logs for every /apis/ request.
	appsHandler = "/apis/*"
)

func (r *RouterLog) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// DashboardViews returns successful dashboard loads at or after since,
// oldest first. Loads by ExcludeUsers are dropped. Browser is set when the
// Referer is the dashboard's own page (/d/<uid>), which separates people
// from API clients such as tvt, provisioning tools and scripts.
func (r *RouterLog) DashboardViews(ctx context.Context, since time.Time) ([]collect.DashboardView, error) {
	exclude := map[string]bool{}
	for _, u := range r.ExcludeUsers {
		exclude[u] = true
	}
	var out []collect.DashboardView
	err := r.scan(ctx, since, func(at time.Time, kv map[string]string) {
		if kv["method"] != "GET" || kv["status"] != "200" {
			return
		}
		uid, nsOrg, ok := dashboardLoad(kv["handler"], kv["path"])
		if !ok || exclude[kv["uname"]] {
			return
		}
		org, err := strconv.ParseInt(kv["orgId"], 10, 64)
		if err != nil {
			// Fall back to the org in the namespace (default, org-<id>).
			if nsOrg == 0 {
				return
			}
			org = nsOrg
		}
		if r.OrgID != 0 && org != r.OrgID {
			return
		}
		out = append(out, collect.DashboardView{
			DashboardUID: uid,
			OrgID:        org,
			User:         kv["uname"],
			At:           at,
			Browser:      refererIsDashboard(kv["referer"], uid),
		})
	})
	if err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out, nil
}

// dashboardLoad reports whether a request is a dashboard load and returns the
// dashboard's uid. Two routes load one:
//
//   - handler=/api/dashboards/uid/:uid, path=/api/dashboards/uid/<uid>
//     (Grafana 11 and older; still served in 12, mostly to API clients).
//   - handler=/apis/*, path=/apis/dashboard.grafana.app/<version>/namespaces/
//     <ns>/dashboards/<uid>/dto (the Grafana 12 frontend), or the same path
//     without /dto (a plain get of the resource, as an API client makes).
//
// Other subresources (versions, access, ...) are not loads. nsOrg is the org
// the namespace names: 1 for "default", N for "org-N", 0 when it names none
// (Grafana Cloud's "stacks-N").
func dashboardLoad(handler, path string) (uid string, nsOrg int64, ok bool) {
	switch handler {
	case dashboardHandler:
		uid, ok := strings.CutPrefix(path, "/api/dashboards/uid/")
		if !ok || uid == "" || strings.Contains(uid, "/") {
			return "", 0, false
		}
		return uid, 0, true
	case appsHandler:
		rest, ok := strings.CutPrefix(path, "/apis/dashboard.grafana.app/")
		if !ok {
			return "", 0, false
		}
		// <version>/namespaces/<ns>/dashboards/<uid>[/dto]
		segs := strings.Split(rest, "/")
		if len(segs) < 5 || len(segs) > 6 || segs[0] == "" || segs[1] != "namespaces" || segs[2] == "" || segs[3] != "dashboards" || segs[4] == "" {
			return "", 0, false
		}
		if len(segs) == 6 && segs[5] != "dto" {
			return "", 0, false
		}
		uid, err := url.PathUnescape(segs[4])
		if err != nil || uid == "" || strings.Contains(uid, "/") {
			return "", 0, false
		}
		return uid, namespaceOrg(segs[2]), true
	}
	return "", 0, false
}

// namespaceOrg maps a Grafana namespace to its org ID: "default" is org 1
// and "org-<id>" is org <id>. Anything else (Cloud's "stacks-<id>") is 0.
func namespaceOrg(ns string) int64 {
	if ns == "default" {
		return 1
	}
	if s, ok := strings.CutPrefix(ns, "org-"); ok {
		if id, err := strconv.ParseInt(s, 10, 64); err == nil && id > 0 {
			return id
		}
	}
	return 0
}

// Coverage is the share of the window after the log's first line, assuming
// no gaps. Grafana has no steady heartbeat in its log (a quiet night logs
// nothing), so gaps can't be told apart from idle time. An Archived log
// (rebuilt from Loki, say) ends at its last line instead of at now.
func (r *RouterLog) Coverage(ctx context.Context, since time.Time) (float64, error) {
	now := r.now()
	if !since.Before(now) {
		return 0, fmt.Errorf("grafana router log: coverage window starts at %s, not before now", since.Format(time.RFC3339))
	}
	// Lines before since still prove the log covers the window's start;
	// lines after now (clock skew, or a log newer than the scan's start)
	// are left out.
	cov := logfile.NewCoverage(since, now, 0)
	cov.Archived = r.Archived
	err := r.scan(ctx, time.Time{}, func(at time.Time, _ map[string]string) { cov.Add(at, false) })
	if err != nil {
		return 0, err
	}
	return cov.Value(), nil
}

// refererIsDashboard reports whether referer is the page of dashboard uid:
// a path with a "d" (dashboard) or "d-solo" (embedded panel) segment
// followed by exactly uid. Grafana may be served under a sub-path.
func refererIsDashboard(referer, uid string) bool {
	u, err := url.Parse(referer)
	if err != nil {
		return false
	}
	// Split the escaped path so an encoded "/" (%2F) stays inside its segment.
	segs := strings.Split(u.EscapedPath(), "/")
	for i := 0; i+1 < len(segs); i++ {
		if segs[i] != "d" && segs[i] != "d-solo" {
			continue
		}
		if next, err := url.PathUnescape(segs[i+1]); err == nil && next == uid {
			return true
		}
	}
	return false
}

var errNotGrafanaLog = errors.New("no line parsed as a Grafana log entry")

// parseLogLine parses one Grafana log line: logfmt with logger= and a valid
// t= timestamp. ok is false for anything else; requiring logger= keeps
// other logfmt logs from passing.
func parseLogLine(raw []byte) (at time.Time, kv map[string]string, ok bool) {
	kv = logfmt.Parse(raw)
	if kv["logger"] == "" {
		return time.Time{}, nil, false
	}
	at, err := time.Parse(time.RFC3339Nano, kv["t"])
	if err != nil {
		return time.Time{}, nil, false
	}
	return at, kv, true
}

// scan calls fn for every Grafana log line (logfmt with logger= and a valid
// t= timestamp) at or after since. A non-empty file without one such line is
// an error: requiring logger= keeps other logfmt logs from passing.
func (r *RouterLog) scan(ctx context.Context, since time.Time, fn func(time.Time, map[string]string)) error {
	files, err := logfile.Expand(r.Paths)
	if err != nil {
		return fmt.Errorf("grafana router log: %w", err)
	}
	for _, path := range files {
		var lines, parsed int
		err := logfile.ScanFile(ctx, path, func(raw []byte) {
			lines++
			at, kv, ok := parseLogLine(raw)
			if !ok {
				return
			}
			parsed++
			if !at.Before(since) {
				fn(at, kv)
			}
		})
		if err == nil && lines > 0 && parsed == 0 {
			err = errNotGrafanaLog
		}
		if err != nil {
			return fmt.Errorf("grafana router log %s: %w", path, err)
		}
	}
	return nil
}
