package logfile

import (
	"testing"
	"time"
)

func TestCoverage(t *testing.T) {
	now := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	since := now.Add(-10 * 24 * time.Hour)
	day := 24 * time.Hour
	for _, tc := range []struct {
		name      string
		at        []time.Time
		heartbeat bool
		archived  bool
		want      float64
	}{
		{"empty", nil, false, false, 0},
		{"live, starts before the window", []time.Time{since.Add(-day), now.Add(-4 * day)}, false, false, 1},
		{"live, starts halfway", []time.Time{since.Add(5 * day)}, false, false, 0.5},
		// A rebuilt file that stops 4 days ago covers nothing after that.
		{"archived, stops early", []time.Time{since.Add(-day), now.Add(-4 * day)}, false, true, 0.6},
		{"archived, runs to now", []time.Time{since.Add(-day), now}, false, true, 1},
		{"archived, ends before the window", []time.Time{since.Add(-2 * day), since.Add(-day)}, false, true, 0},
		// Heartbeats: buckets with an entry, here 1 of 1,440.
		{"heartbeat", []time.Time{since.Add(time.Minute)}, true, false, 1.0 / 1440},
		{"archived heartbeat", []time.Time{since.Add(time.Minute), since.Add(day)}, true, true, 2.0 / 1440},
	} {
		c := NewCoverage(since, now, 0)
		c.Archived = tc.archived
		for _, at := range tc.at {
			c.Add(at, tc.heartbeat)
		}
		if got := c.Value(); got < tc.want-1e-9 || got > tc.want+1e-9 {
			t.Errorf("%s: coverage %v, want %v", tc.name, got, tc.want)
		}
	}
}
