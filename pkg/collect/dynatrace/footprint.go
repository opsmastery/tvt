package dynatrace

import (
	"net/http"
	"sort"
	"strings"
	"sync"
)

// The APIs a scan's requests are counted under.
const (
	APIGrailQuery = "Grail query"
	APISettings   = "Settings"
	APISLOs       = "SLOs"
	APIDocuments  = "Documents"
	APIWorkflows  = "Workflows"
	APIBuckets    = "Buckets"
	APIOther      = "other"
)

// apiOf names the API a request path belongs to.
func apiOf(path string) string {
	switch {
	case strings.HasPrefix(path, "/platform/storage/query/"):
		return APIGrailQuery
	case strings.HasPrefix(path, "/platform/classic/environment-api/v2/settings/"):
		return APISettings
	case strings.HasPrefix(path, slosPath):
		return APISLOs
	case strings.HasPrefix(path, documentsPath):
		return APIDocuments
	case strings.HasPrefix(path, workflowsPath):
		return APIWorkflows
	case strings.HasPrefix(path, bucketDefinitionsPath):
		return APIBuckets
	}
	return APIOther
}

// sentCounts counts requests by API. The guard is its only writer, so a
// request it refused is never counted: it was never sent.
type sentCounts struct {
	mu       sync.Mutex
	requests map[string]int64
	writes   int64
}

func (s *sentCounts) add(req *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.requests == nil {
		s.requests = map[string]int64{}
	}
	s.requests[apiOf(req.URL.Path)]++
	// A DQL query is POSTed and reads. Anything else that is not a GET
	// would be a write: the guard lets none through, so this stays 0,
	// counted and not assumed.
	if req.Method != http.MethodGet && req.URL.Path != QueryExecutePath {
		s.writes++
	}
}

// APIRequests is how many requests one API was sent.
type APIRequests struct {
	API      string
	Requests int64
}

// Footprint is what the client has sent the tenant so far: requests by
// API, sorted by API, and how many of them could change anything. A
// request the transport retried counts once.
func (c *Client) Footprint() (apis []APIRequests, writes int64) {
	c.sent.mu.Lock()
	defer c.sent.mu.Unlock()
	for api, n := range c.sent.requests {
		apis = append(apis, APIRequests{API: api, Requests: n})
	}
	sort.Slice(apis, func(i, j int) bool { return apis[i].API < apis[j].API })
	return apis, c.sent.writes
}
