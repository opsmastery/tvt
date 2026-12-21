package dynatrace

import (
	"context"
	"errors"
	"fmt"
	"net/url"

	"github.com/opsmastery/tvt/internal/httpx"
)

const (
	workflowsPath = "/platform/automation/v1/workflows"
	// metricEventsSchema holds classic metric events: alerts made in the
	// classic apps, written as metric selectors.
	metricEventsSchema = "builtin:anomaly-detection.metric-events"
)

// Surfaces a reader can live on that tvt does not read. Each is a gap
// with one of these as its source.
const (
	SurfaceWorkflows    = "workflows"
	SurfaceMetricEvents = "classic metric events"
	SurfaceClassicReads = "classic reads"
)

// Skipped is a source the scan asked for and was refused.
type Skipped struct {
	Source, Reason string
}

// UnreadSurfaces names the places a reader of a metric can live that
// this scan did not read, each as a gap, and the sources it was refused.
// tvt would rather say a surface is unread than call its metrics unread.
//
//   - Workflows can run stored queries. tvt does not read them yet. A
//     token that may not list them is skipped. No workflows API (404) is
//     no gap.
//   - Classic metric events are alerts on metric selectors. tvt counts
//     them and reads none: any is a gap.
//   - Reads through the classic Metrics API and classic dashboards are
//     not in Grail's query log, and a platform token cannot list classic
//     dashboards. tvt cannot tell whether a tenant has them, so this gap
//     is always named.
//
// Any other failure is an error: a scan never goes on with part of an
// answer.
func (c *Client) UnreadSurfaces(ctx context.Context) ([]Gap, []Skipped, error) {
	var gaps []Gap
	var skipped []Skipped
	// A refusal here is an answer, not a failure: it becomes a gap.
	err := c.Get(httpx.Optional(ctx), Platform, workflowsPath, nil, nil)
	var he *HTTPError
	switch {
	case err == nil:
		gaps = append(gaps, Gap{Source: SurfaceWorkflows, Reason: "tvt does not read workflows yet: a query only a workflow runs is seen when it ran in the logged span, and not otherwise"})
	case Forbidden(err) && errors.As(err, &he):
		reason := fmt.Sprintf("skipped: the token may not list them (HTTP %d: %s)", he.Status, he.Msg)
		skipped = append(skipped, Skipped{Source: SurfaceWorkflows, Reason: reason})
		gaps = append(gaps, Gap{Source: SurfaceWorkflows, Reason: reason + ". A query only a workflow runs is seen when it ran in the logged span, and not otherwise"})
	case errors.As(err, &he) && he.Status == 404:
		// No workflows on this tenant.
	default:
		return nil, nil, err
	}

	var events struct {
		TotalCount *int64 `json:"totalCount"`
	}
	q := url.Values{"schemaIds": {metricEventsSchema}, "pageSize": {"1"}, "fields": {"objectId"}}
	if err := c.Get(ctx, Platform, settingsObjectsPath, q, &events); err != nil {
		return nil, nil, err
	}
	switch {
	case events.TotalCount == nil:
		return nil, nil, fmt.Errorf("dynatrace: %s: the answer has no totalCount", metricEventsSchema)
	case *events.TotalCount > 0:
		gaps = append(gaps, Gap{Source: SurfaceMetricEvents, Reason: fmt.Sprintf("%d classic metric event(s) exist and tvt does not read them: a metric only they alert on can look unread", *events.TotalCount)})
	}

	gaps = append(gaps, Gap{Source: SurfaceClassicReads, Reason: "reads through the classic Metrics API and classic dashboards are not in the query log, and a platform token cannot list classic dashboards: a metric read only there can look unread"})
	return gaps, skipped, nil
}
