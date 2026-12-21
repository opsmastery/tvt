package dynatrace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"

	"github.com/opsmastery/tvt/internal/httpx"
	"github.com/opsmastery/tvt/pkg/parse/dql"
)

// Reader kinds: the four places a platform-only tenant keeps a DQL query
// that reads telemetry (ADR 0015, decision 3).
const (
	KindAnomalyDetector = "anomaly_detector"
	KindSLO             = "slo"
	KindDashboard       = "dashboard"
	KindNotebook        = "notebook"
)

const (
	settingsObjectsPath     = "/platform/classic/environment-api/v2/settings/objects"
	anomalyDetectorsSchema  = "builtin:davis.anomaly-detectors"
	slosPath                = "/platform/slo/v1/slos"
	documentsPath           = "/platform/document/v1/documents"
	platformPageSize        = "500"
	platformPageKeyParam    = "page-key"
	platformPageSizeParam   = "page-size"
	maxDocumentContentBytes = 8 << 20
)

// Reader is something in the tenant that reads telemetry by a stored
// query: an alert, an SLO, a dashboard or a notebook.
type Reader struct {
	Kind, ID, Name string
	// Disabled is true for a detector that is switched off. It is still
	// listed: someone may switch it back on.
	Disabled bool
	// ReadyMade is true for a document a Dynatrace app shipped, and
	// OriginApp names the app. Its content is not read and it keeps no
	// metric (ADR 0015, decision 4).
	ReadyMade bool
	OriginApp string
	// Queries are the DQL queries the reader holds, in the order found.
	Queries []string
}

// Gap is evidence tvt could not get. A gap is reported, and never turns
// a signal into an unread one.
type Gap struct {
	// Source is what could not be read, for example `notebook "Latency"`.
	Source string
	// Reason says why, in words a report can show.
	Reason string
}

// AnomalyDetectors lists the Davis anomaly detectors, the metric alerts
// of a tenant without classic apps. Each holds one DQL query.
func (c *Client) AnomalyDetectors(ctx context.Context) ([]Reader, error) {
	var out []Reader
	q := url.Values{"schemaIds": {anomalyDetectorsSchema}, "pageSize": {platformPageSize}, "fields": {"objectId,value"}}
	err := c.Pages(ctx, Platform, settingsObjectsPath, q, func(page json.RawMessage) error {
		var p struct {
			Items []struct {
				ObjectID string `json:"objectId"`
				Value    struct {
					Enabled  *bool  `json:"enabled"`
					Title    string `json:"title"`
					Analyzer struct {
						Input []struct {
							Key   string `json:"key"`
							Value string `json:"value"`
						} `json:"input"`
					} `json:"analyzer"`
				} `json:"value"`
			} `json:"items"`
		}
		if err := json.Unmarshal(page, &p); err != nil {
			return fmt.Errorf("dynatrace: anomaly detectors: decode: %w", err)
		}
		for _, it := range p.Items {
			r := Reader{Kind: KindAnomalyDetector, ID: it.ObjectID, Name: it.Value.Title,
				Disabled: it.Value.Enabled != nil && !*it.Value.Enabled}
			for _, in := range it.Value.Analyzer.Input {
				if in.Key == "query" && in.Value != "" {
					r.Queries = append(r.Queries, in.Value)
				}
			}
			if len(r.Queries) == 0 {
				return fmt.Errorf("dynatrace: anomaly detector %q has no query input: its shape is not one tvt knows", it.Value.Title)
			}
			out = append(out, r)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sortReaders(out)
	return out, nil
}

// platformList reads every page of a platform list endpoint whose
// answer is {"<field>": [...], "totalCount": n, "nextPageKey": "..."},
// and fails unless it ends up with totalCount items: a short list would
// hide readers.
//
// Only the first page was seen on a tenant (ADR 0015). The page-key
// parameter is from the public reference.
func (c *Client) platformList(ctx context.Context, path, field string, each func(item json.RawMessage) error) error {
	q := url.Values{platformPageSizeParam: {platformPageSize}}
	seen := 0
	for n := 0; ; n++ {
		if n >= MaxPages {
			return fmt.Errorf("dynatrace: %s: more than %d pages", path, MaxPages)
		}
		var page map[string]json.RawMessage
		if err := c.Get(ctx, Platform, path, q, &page); err != nil {
			return err
		}
		var items []json.RawMessage
		if raw, ok := page[field]; ok {
			if err := json.Unmarshal(raw, &items); err != nil {
				return fmt.Errorf("dynatrace: %s: decode %s: %w", path, field, err)
			}
		} else {
			return fmt.Errorf("dynatrace: %s: answer has no %q list", path, field)
		}
		for _, it := range items {
			if err := each(it); err != nil {
				return err
			}
		}
		seen += len(items)
		var total *int
		if raw, ok := page["totalCount"]; ok {
			if err := json.Unmarshal(raw, &total); err != nil {
				return fmt.Errorf("dynatrace: %s: decode totalCount: %w", path, err)
			}
		}
		var next string
		if raw, ok := page["nextPageKey"]; ok {
			_ = json.Unmarshal(raw, &next)
		}
		if next == "" {
			if total != nil && *total != seen {
				return fmt.Errorf("dynatrace: %s: read %d of %d %s", path, seen, *total, field)
			}
			return nil
		}
		if len(items) == 0 {
			return fmt.Errorf("dynatrace: %s: an empty page names a next page", path)
		}
		q = url.Values{platformPageKeyParam: {next}}
	}
}

// SLOs lists the platform SLOs. Each holds its indicator as DQL.
func (c *Client) SLOs(ctx context.Context) ([]Reader, error) {
	var out []Reader
	err := c.platformList(ctx, slosPath, "slos", func(item json.RawMessage) error {
		var s struct {
			ID        string `json:"id"`
			Name      string `json:"name"`
			CustomSLI *struct {
				Indicator string `json:"indicator"`
			} `json:"customSli"`
		}
		if err := json.Unmarshal(item, &s); err != nil {
			return fmt.Errorf("dynatrace: SLOs: decode: %w", err)
		}
		if s.CustomSLI == nil || s.CustomSLI.Indicator == "" {
			return fmt.Errorf("dynatrace: SLO %q has no customSli.indicator: its shape is not one tvt knows", s.Name)
		}
		out = append(out, Reader{Kind: KindSLO, ID: s.ID, Name: s.Name, Queries: []string{s.CustomSLI.Indicator}})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sortReaders(out)
	return out, nil
}

// Documents lists the Dashboards and Notebooks the token can see and
// reads the queries of the tenant's own. A ready-made document is
// listed without its content. An own document whose content cannot be
// read, or holds nothing tvt recognizes, is a gap. A failure to list is
// an error.
//
// A document private to another user is not in the list at all: the
// caller reports that as a standing gap.
func (c *Client) Documents(ctx context.Context) ([]Reader, []Gap, error) {
	var out []Reader
	err := c.platformList(ctx, documentsPath, "documents", func(item json.RawMessage) error {
		var d struct {
			ID          string  `json:"id"`
			Name        string  `json:"name"`
			Type        string  `json:"type"`
			OriginAppID *string `json:"originAppId"`
		}
		if err := json.Unmarshal(item, &d); err != nil {
			return fmt.Errorf("dynatrace: documents: decode: %w", err)
		}
		var kind string
		switch d.Type {
		case "dashboard":
			kind = KindDashboard
		case "notebook":
			kind = KindNotebook
		default:
			return nil
		}
		r := Reader{Kind: kind, ID: d.ID, Name: d.Name}
		if d.OriginAppID != nil && *d.OriginAppID != "" {
			r.ReadyMade, r.OriginApp = true, *d.OriginAppID
		}
		out = append(out, r)
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	sortReaders(out)
	var gaps []Gap
	for i := range out {
		r := &out[i]
		if r.ReadyMade {
			continue
		}
		source := fmt.Sprintf("%s %q", r.Kind, r.Name)
		var raw json.RawMessage
		// A document whose content is refused or gone becomes a gap below.
		if err := c.Get(httpx.Optional(ctx), Platform, documentsPath+"/"+url.PathEscape(r.ID)+"/content", nil, &raw); err != nil {
			var he *HTTPError
			if errors.As(err, &he) && (he.Status == 403 || he.Status == 404) {
				gaps = append(gaps, Gap{Source: source, Reason: fmt.Sprintf("its content could not be read (HTTP %d)", he.Status)})
				continue
			}
			return nil, nil, err
		}
		queries, ok := documentQueries(r.Kind, raw)
		if !ok {
			gaps = append(gaps, Gap{Source: source, Reason: "its content is not in a shape tvt knows"})
			continue
		}
		r.Queries = queries
	}
	return out, gaps, nil
}

// documentQueries pulls the DQL out of a Dashboard (tiles.<n>.query) or
// a Notebook (sections[].state.input.value). ok is false when the
// content has neither tiles nor sections, so an unknown format is a gap
// and not an empty reader.
func documentQueries(kind string, raw json.RawMessage) (queries []string, ok bool) {
	if len(raw) > maxDocumentContentBytes {
		return nil, false
	}
	switch kind {
	case KindDashboard:
		var d struct {
			Tiles map[string]struct {
				Query string `json:"query"`
			} `json:"tiles"`
		}
		if json.Unmarshal(raw, &d) != nil || d.Tiles == nil {
			return nil, false
		}
		ids := make([]string, 0, len(d.Tiles))
		for id := range d.Tiles {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			if q := d.Tiles[id].Query; q != "" {
				queries = append(queries, q)
			}
		}
		return queries, true
	case KindNotebook:
		var n struct {
			Sections []struct {
				State struct {
					Input struct {
						Value string `json:"value"`
					} `json:"input"`
				} `json:"state"`
			} `json:"sections"`
		}
		if json.Unmarshal(raw, &n) != nil || n.Sections == nil {
			return nil, false
		}
		for _, s := range n.Sections {
			if q := s.State.Input.Value; q != "" {
				queries = append(queries, q)
			}
		}
		return queries, true
	}
	return nil, false
}

func sortReaders(rs []Reader) {
	sort.Slice(rs, func(i, j int) bool {
		if rs[i].Kind != rs[j].Kind {
			return rs[i].Kind < rs[j].Kind
		}
		if rs[i].Name != rs[j].Name {
			return rs[i].Name < rs[j].Name
		}
		return rs[i].ID < rs[j].ID
	})
}

// MetricRef is one metric a reader's query reads.
type MetricRef struct {
	Metric string
	// Kind, ID and Name are the reader's.
	Kind, ID, Name string
	// By and Filtered are the dimensions the query groups by and filters
	// on. AllDims means every dimension is read.
	By, Filtered []string
	AllDims      bool
	// Assumed means the query was not fully understood, so the metric
	// must be treated as read in full.
	Assumed bool
}

// MetricRefs resolves the readers' queries to the metrics they read,
// sorted by metric then reader. Ready-made readers are skipped. A query
// the extractor fails on is returned in unread, with whatever metrics it
// did find, so the caller reports it and treats the reader as one that
// may read anything.
func MetricRefs(readers []Reader) (refs []MetricRef, unread []Gap) {
	for _, r := range readers {
		if r.ReadyMade {
			continue
		}
		for _, q := range r.Queries {
			res, err := dql.Parse(q)
			if err != nil {
				unread = append(unread, Gap{Source: fmt.Sprintf("%s %q", r.Kind, r.Name),
					Reason: "a query could not be read in full, so it may read any metric"})
			}
			for _, m := range res.Metrics {
				all := m.AllDims || res.Assumed || err != nil
				refs = append(refs, MetricRef{Metric: m.Key, Kind: r.Kind, ID: r.ID, Name: r.Name,
					By: m.By, Filtered: m.Filtered, AllDims: all, Assumed: res.Assumed || err != nil})
			}
		}
	}
	sort.SliceStable(refs, func(i, j int) bool {
		a, b := refs[i], refs[j]
		if a.Metric != b.Metric {
			return a.Metric < b.Metric
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.ID < b.ID
	})
	return refs, unread
}
