package prometheus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"time"

	"github.com/opsmastery/tvt/pkg/collect"
)

// tsdbStatus is the subset of /api/v1/status/tsdb that tvt uses.
type tsdbStatus struct {
	HeadStats struct {
		NumSeries int64 `json:"numSeries"`
	} `json:"headStats"`
	SeriesCountByMetricName []struct {
		Name  string `json:"name"`
		Value int64  `json:"value"`
	} `json:"seriesCountByMetricName"`
}

// tsdbStartLimit is the first limit tried. It doubles until the result is
// complete, up to tsdbMaxLimit (a variable so tests can lower it).
const tsdbStartLimit = 10000

var tsdbMaxLimit = 10_000_000

// MetricCardinality returns active (head block) series per metric name, from
// /api/v1/status/tsdb. Results are sorted by series, largest first.
//
// The endpoint returns only the top `limit` metrics. The result is complete
// when the per-metric counts sum to headStats.numSeries; until then the limit
// doubles. A result that never completes returns ErrTruncated.
func (c *Client) MetricCardinality(ctx context.Context) ([]collect.MetricCardinality, error) {
	for limit := tsdbStartLimit; limit <= tsdbMaxLimit; limit *= 2 {
		var st tsdbStatus
		q := url.Values{"limit": {strconv.Itoa(limit)}}
		if _, err := getJSON(ctx, c, "/api/v1/status/tsdb", q, &st); err != nil {
			if c.source() == "mimir" && errors.Is(err, ErrNotFound) {
				return nil, fmt.Errorf("%w (Mimir has no TSDB status endpoint; read its cardinality with pkg/collect/mimir)", err)
			}
			return nil, err
		}
		var sum int64
		for _, m := range st.SeriesCountByMetricName {
			sum += m.Value
		}
		// Fewer rows than the limit means nothing was cut off, even if the
		// head changed between computing the two numbers.
		if sum != st.HeadStats.NumSeries && len(st.SeriesCountByMetricName) >= limit {
			continue
		}
		out := make([]collect.MetricCardinality, 0, len(st.SeriesCountByMetricName))
		for _, m := range st.SeriesCountByMetricName {
			out = append(out, collect.MetricCardinality{Metric: m.Name, ActiveSeries: m.Value})
		}
		sort.Slice(out, func(i, j int) bool {
			if out[i].ActiveSeries != out[j].ActiveSeries {
				return out[i].ActiveSeries > out[j].ActiveSeries
			}
			return out[i].Metric < out[j].Metric
		})
		return out, nil
	}
	return nil, fmt.Errorf("%w: /api/v1/status/tsdb still incomplete at limit %d", ErrTruncated, tsdbMaxLimit)
}

// LabelCardinality returns, for each label on metric, how many distinct values
// it has and how many series carry it, from /api/v1/series over the last
// SeriesLookback. __name__ is omitted.
//
// The response is decoded as a stream, so memory grows with the number of
// distinct label values, not with the number of series.
func (c *Client) LabelCardinality(ctx context.Context, metric string) ([]collect.LabelCardinality, error) {
	lookback := c.SeriesLookback
	if lookback <= 0 {
		lookback = defaultSeriesLookback
	}
	end := c.now()
	q := url.Values{
		"match[]": {fmt.Sprintf("{__name__=%q}", metric)},
		"start":   {strconv.FormatInt(end.Add(-lookback).Unix(), 10)},
		"end":     {strconv.FormatInt(end.Unix(), 10)},
	}
	if c.SeriesLimit > 0 {
		q.Set("limit", strconv.Itoa(c.SeriesLimit))
	}

	body, err := c.get(ctx, "/api/v1/series", q)
	if err != nil {
		return nil, err
	}
	defer body.Close()

	values := map[string]map[string]struct{}{}
	series := map[string]int64{}
	// without[label] holds a hash of each carrying series' other labels;
	// fulls is every series' hash and has[label] which series carry the
	// label. A series without the label is itself once it's dropped, so it
	// can collide with a carrying series that loses it (S6 item 7).
	without := map[string][]uint64{}
	has := map[string][]uint64{} // bitset over series index
	var fulls []uint64
	var total int64
	var warnings []string
	var status string
	s := map[string]string{} // reused: one map per series was most of the decode's garbage
	var keys []string
	var hashes []uint64
	err = decodeEnvelopeStream(json.NewDecoder(body), &status, &warnings, func(dec *json.Decoder) error {
		clear(s)
		if err := dec.Decode(&s); err != nil {
			return err
		}
		total++
		keys, hashes = keys[:0], hashes[:0]
		var full uint64
		for k, v := range s {
			if k == "__name__" {
				continue
			}
			h := pairHash(k, v)
			keys = append(keys, k)
			hashes = append(hashes, h)
			full += h
			if values[k] == nil {
				values[k] = map[string]struct{}{}
			}
			values[k][v] = struct{}{}
			series[k]++
		}
		i := len(fulls)
		fulls = append(fulls, full)
		for j, drop := range keys {
			without[drop] = append(without[drop], full-hashes[j])
			b := has[drop]
			for len(b) <= i/64 {
				b = append(b, 0)
			}
			b[i/64] |= 1 << (i % 64)
			has[drop] = b
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("prometheus: /api/v1/series: decode: %w", err)
	}
	if status != "success" {
		return nil, fmt.Errorf("prometheus: /api/v1/series: status %q", status)
	}
	if truncated(warnings) {
		return nil, fmt.Errorf("%w: series for %s (limit %d)", ErrTruncated, metric, c.SeriesLimit)
	}

	out := make([]collect.LabelCardinality, 0, len(values))
	for label, vals := range values {
		classes := map[string]struct{}{}
		for v := range vals {
			classes[collect.BucketValue(v)] = struct{}{}
		}
		out = append(out, collect.LabelCardinality{
			Classes:       int64(len(classes)),
			Metric:        metric,
			Label:         label,
			Values:        int64(len(vals)),
			ActiveSeries:  series[label],
			Series:        total,
			SeriesWithout: distinctWithout(without[label], has[label], fulls),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Values != out[j].Values {
			return out[i].Values > out[j].Values
		}
		return out[i].Label < out[j].Label
	})
	return out, nil
}

const defaultSeriesLookback = 10 * time.Minute

// distinctWithout counts the distinct series once a label is dropped: the
// carrying series' reduced hashes, plus every series without the label
// (bit unset in has) that none of them became. reduced is sorted in place.
func distinctWithout(reduced []uint64, has []uint64, fulls []uint64) int64 {
	slices.Sort(reduced)
	reduced = slices.Compact(reduced)
	n := int64(len(reduced))
	for i, h := range fulls {
		if i/64 < len(has) && has[i/64]&(1<<(i%64)) != 0 {
			continue
		}
		if _, found := slices.BinarySearch(reduced, h); !found {
			n++
		}
	}
	return n
}

// pairHash hashes one label: FNV-1a over name and value, then a mixing step
// so that hashes can be summed. A series hashes to the sum over its labels,
// so dropping a label is one subtraction.
func pairHash(name, value string) uint64 {
	const prime = 1099511628211
	h := uint64(14695981039346656037)
	for i := 0; i < len(name); i++ {
		h ^= uint64(name[i])
		h *= prime
	}
	h *= prime // a 0 separator: h ^= 0 changes nothing
	for i := 0; i < len(value); i++ {
		h ^= uint64(value[i])
		h *= prime
	}
	h ^= h >> 30
	h *= 0xbf58476d1ce4e5b9
	h ^= h >> 27
	h *= 0x94d049bb133111eb
	return h ^ h>>31
}

// decodeEnvelopeStream walks a Prometheus API envelope without buffering
// "data". data must be an array; each element is handed to elem, which must
// consume exactly one JSON value.
func decodeEnvelopeStream(dec *json.Decoder, status *string, warnings *[]string, elem func(*json.Decoder) error) error {
	if err := expectDelim(dec, '{'); err != nil {
		return err
	}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		key, _ := tok.(string)
		switch key {
		case "status":
			if err := dec.Decode(status); err != nil {
				return err
			}
		case "warnings":
			if err := dec.Decode(warnings); err != nil {
				return err
			}
		case "data":
			if err := expectDelim(dec, '['); err != nil {
				return err
			}
			for dec.More() {
				if err := elem(dec); err != nil {
					return err
				}
			}
			if err := expectDelim(dec, ']'); err != nil {
				return err
			}
		default:
			var skip json.RawMessage
			if err := dec.Decode(&skip); err != nil {
				return err
			}
		}
	}
	return expectDelim(dec, '}')
}

func expectDelim(dec *json.Decoder, want json.Delim) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if d, ok := tok.(json.Delim); !ok || d != want {
		return fmt.Errorf("expected %q, got %v", want, tok)
	}
	return nil
}
