package dynatrace

import (
	"context"
	"errors"
	"net/url"
)

// Check is one thing a scan reads and whether this token can read it.
type Check struct {
	// Source names what was probed, in the words a report uses.
	Source string
	// OK is true when the probe was answered.
	OK bool
	// Detail is Dynatrace's own refusal when OK is false. It usually
	// names the missing scope.
	Detail string
	// Unlocks says what a scan loses without this source.
	Unlocks string
}

// Preflight probes each source a scan reads with the smallest request
// that proves access, in a fixed order. A refusal (HTTP 401, 403 or 404)
// is a result, with Dynatrace's message. Anything else, such as a
// timeout or a 5xx, is an error: tvt cannot tell what the token may
// read, and must not guess.
//
// The two DQL probes read the metrics table and dt.system.events with a
// limit of one record. Both scanned no bytes on the tenant ADR 0015 was
// written from.
func (c *Client) Preflight(ctx context.Context) ([]Check, error) {
	one := Limits{ScanGiB: 1, Records: 2}
	probes := []struct {
		source, unlocks string
		run             func() error
	}{
		{"metric inventory (DQL metrics)", "the list of metrics and their series counts: without it there is nothing to scan", func() error {
			_, err := c.Query(ctx, "metrics | limit 1", one)
			return err
		}},
		{"query log (dt.system.events)", "which metrics and tables were queried, and by whom: without it no metric can be called unread", func() error {
			_, err := c.Query(ctx, `fetch dt.system.events, scanLimitGBytes: 1 | filter event.kind == "QUERY_EXECUTION_EVENT" | limit 1`, one)
			return err
		}},
		{"anomaly detectors (settings)", "metric alerts: without them an alerted metric can look unread", func() error {
			return c.Get(ctx, Platform, settingsObjectsPath, url.Values{"schemaIds": {anomalyDetectorsSchema}, "pageSize": {"1"}, "fields": {"objectId"}}, nil)
		}},
		{"SLOs", "SLO indicators: without them an SLO's metric can look unread", func() error {
			return c.Get(ctx, Platform, slosPath, url.Values{platformPageSizeParam: {"1"}}, nil)
		}},
		{"dashboards and notebooks (documents)", "dashboard tiles and notebook sections: without them a charted metric can look unread", func() error {
			return c.Get(ctx, Platform, documentsPath, url.Values{platformPageSizeParam: {"1"}}, nil)
		}},
	}
	out := make([]Check, 0, len(probes))
	for _, p := range probes {
		ck := Check{Source: p.source, Unlocks: p.unlocks}
		err := p.run()
		var he *HTTPError
		switch {
		case err == nil:
			ck.OK = true
		case errors.As(err, &he) && (he.Status == 401 || he.Status == 403 || he.Status == 404):
			ck.Detail = he.Msg
			if ck.Detail == "" {
				ck.Detail = he.Error()
			}
		default:
			return nil, err
		}
		out = append(out, ck)
	}
	return out, nil
}

// Ready reports whether the inventory and the query log are both
// readable: the least tvt needs to say anything about a tenant. tvt scan
// asks for more: it refuses to run unless every check passes, because a
// kind of reader it cannot list would make that reader's metrics look
// unread.
func Ready(checks []Check) bool {
	n := 0
	for i, c := range checks {
		if i < 2 && c.OK {
			n++
		}
	}
	return n == 2
}
