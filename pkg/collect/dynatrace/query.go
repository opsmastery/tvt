package dynatrace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// QueryPollPath is where a running DQL query's answer is fetched.
const QueryPollPath = "/platform/storage/query/v1/query:poll"

// Limits bound one DQL query. Both are required: a query with no scan
// limit can be billed without bound, and one with no record limit can
// return a truncated answer that looks whole.
type Limits struct {
	// ScanGiB is the most data Grail may scan, in GiB.
	ScanGiB int
	// Records is the most records the answer may hold. An answer that
	// reaches it is refused as possibly truncated.
	Records int
	// Sampled says the query asks Grail for a sample (samplingRatio above
	// 1), so an answer marked sampled is the one asked for. Without it a
	// sampled answer is refused.
	Sampled bool
}

// IncompleteError is a query Grail answered in part: a scan limit was
// reached, or the answer carries another notification. The answer is
// never returned. ScannedBytes is what Grail read all the same, which
// is billed on a logs, spans or events table and counts against a scan
// budget.
type IncompleteError struct {
	// Type is Grail's notification type ("SCAN_LIMIT_GBYTES").
	Type         string
	ScannedBytes int64
	msg          string
}

func (e *IncompleteError) Error() string { return e.msg }

// QueryResult is a finished DQL query.
type QueryResult struct {
	Records []map[string]any
	// ScannedBytes is what Grail read to answer, the figure Dynatrace
	// bills log, span and event queries by.
	ScannedBytes int64
	// QueryID is Grail's ID for the query.
	QueryID string
}

type queryAnswer struct {
	State        string `json:"state"`
	RequestToken string `json:"requestToken"`
	Result       *struct {
		Records  []map[string]any `json:"records"`
		Metadata struct {
			Grail struct {
				ScannedBytes  int64  `json:"scannedBytes"`
				QueryID       string `json:"queryId"`
				Sampled       bool   `json:"sampled"`
				Notifications []struct {
					Severity         string `json:"severity"`
					Message          string `json:"message"`
					NotificationType string `json:"notificationType"`
				} `json:"notifications"`
			} `json:"grail"`
		} `json:"metadata"`
	} `json:"result"`
}

// pollWait and maxPolls bound how long Query waits for Grail. Tests
// shorten pollWait.
var pollWait = 2 * time.Second

const maxPolls = 60

// Query runs a DQL query and returns its whole answer or an error. It
// never returns part of an answer: a query that fails, is sampled,
// carries any Grail notification (a scan limit reached, a partial
// result) or fills its record limit is an error, because a caller that
// took a short list for the full one would report telemetry as unread.
func (c *Client) Query(ctx context.Context, dql string, lim Limits) (*QueryResult, error) {
	if lim.ScanGiB <= 0 || lim.Records <= 0 {
		return nil, errors.New("dynatrace: a DQL query needs a scan limit and a record limit")
	}
	body, err := json.Marshal(map[string]any{
		"query":                      dql,
		"maxResultRecords":           lim.Records,
		"defaultScanLimitGbytes":     lim.ScanGiB,
		"requestTimeoutMilliseconds": 30000,
		"fetchTimeoutSeconds":        120,
	})
	if err != nil {
		return nil, err
	}
	var a queryAnswer
	if err := c.PostQuery(ctx, body, &a); err != nil {
		return nil, err
	}
	for n := 0; a.State == "RUNNING" || a.State == "NOT_STARTED"; n++ {
		if a.RequestToken == "" {
			return nil, fmt.Errorf("dynatrace: query is %s with no request token", strings.ToLower(a.State))
		}
		if n >= maxPolls {
			return nil, fmt.Errorf("dynatrace: query still running after %d polls", maxPolls)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(pollWait):
		}
		token := a.RequestToken
		a = queryAnswer{}
		q := url.Values{"request-token": {token}, "request-timeout-milliseconds": {"10000"}}
		if err := c.Get(ctx, Platform, QueryPollPath, q, &a); err != nil {
			return nil, err
		}
		if a.RequestToken == "" {
			a.RequestToken = token
		}
	}
	if a.State != "SUCCEEDED" || a.Result == nil {
		return nil, fmt.Errorf("dynatrace: query did not succeed (state %q)", a.State)
	}
	g := a.Result.Metadata.Grail
	if len(g.Notifications) > 0 {
		n := g.Notifications[0]
		return nil, &IncompleteError{Type: n.NotificationType, ScannedBytes: g.ScannedBytes,
			msg: fmt.Sprintf("dynatrace: query answer is not complete: %s %s: %s", n.Severity, n.NotificationType, c.redact(n.Message))}
	}
	if g.Sampled != lim.Sampled {
		if lim.Sampled {
			return nil, errors.New("dynatrace: query asked for a sample and the answer is not marked sampled")
		}
		return nil, errors.New("dynatrace: query answer is sampled")
	}
	if len(a.Result.Records) >= lim.Records {
		return nil, fmt.Errorf("dynatrace: query returned %d records, its limit: the answer may be cut short", len(a.Result.Records))
	}
	return &QueryResult{Records: a.Result.Records, ScannedBytes: g.ScannedBytes, QueryID: g.QueryID}, nil
}
