package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/opsmastery/tvt/internal/testutil"
	"github.com/opsmastery/tvt/pkg/graph"
	"github.com/opsmastery/tvt/pkg/report"
	"github.com/opsmastery/tvt/pkg/scan"
	"github.com/opsmastery/tvt/pkg/score"
)

// dynatraceBenchState is the name the Dynatrace state is recorded under
// in testdata/bench/baseline.json (S23 item 5).
const dynatraceBenchState = "dynatrace"

// dynatraceGroundTruth is tvt-lab's dynatrace/ground-truth.yaml.
type dynatraceGroundTruth struct {
	Metrics map[string]struct {
		Class     string   `yaml:"class"`
		DropLabel []string `yaml:"drop_label"`
	} `yaml:"metrics"`
	Logs map[string]struct {
		Class string `yaml:"class"`
	} `yaml:"logs"`
	Gaps []string `yaml:"gaps"`
}

// dynatraceGapNames maps a ground-truth gap, by a phrase of it, to the
// gap source the scan must name it under.
var dynatraceGapNames = map[string]string{
	"classic dashboard": "classic reads",
	"private":           privateDocuments,
}

// scoreDynatraceState scans the Dynatrace fixtures, builds the report and
// scores both against tvt-lab's Dynatrace ground truth.
func scoreDynatraceState(t *testing.T) benchScore {
	t.Helper()
	var gt dynatraceGroundTruth
	if err := yaml.Unmarshal(testutil.ReadFile(t, "bench/dynatrace/ground-truth.yaml"), &gt); err != nil {
		t.Fatal(err)
	}
	if len(gt.Metrics) == 0 || len(gt.Gaps) == 0 {
		t.Fatalf("ground truth has %d metrics and %d gaps", len(gt.Metrics), len(gt.Gaps))
	}
	// The query log as the tenant answered it once the seed dashboard had
	// been opened: the two recorded cuts of that one read (the seed's API
	// queries, and the queries Dynatrace's apps sent), scanned just after.
	setNowAt(t, time.Date(2026, 12, 20, 4, 0, 0, 0, time.UTC))
	f := newFakeDynatrace(t)
	f.queryLogMore = "query/query_log_summary_apps_result.json"
	dir := t.TempDir()
	db, cfg := filepath.Join(dir, "tvt.db"), filepath.Join(dir, "tvt.yaml")
	if err := os.WriteFile(cfg, []byte("pricecard: dynatrace-dps\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := runScan(context.Background(), scanOptions{Source: "dynatrace", DB: db, Window: 30, Config: cfg}, dynatraceEnv, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	g := readGraph(t, db)
	in, _, err := loadReport(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	rep := report.Build(in, 0)

	// A signal's readers, sweeps left out as ground truth never counts
	// them, and the dimensions any of them uses.
	readers := map[string]int{}
	usesLabel := map[string]map[string]bool{}
	allLabels := map[string]bool{}
	for _, r := range g.refs {
		if r.Sweep {
			continue
		}
		readers[r.SignalID]++
		if r.AllLabels {
			allLabels[r.SignalID] = true
		}
		for _, l := range r.Labels {
			if usesLabel[r.SignalID] == nil {
				usesLabel[r.SignalID] = map[string]bool{}
			}
			usesLabel[r.SignalID][l.Name] = true
		}
	}

	var ev tally
	var rec recScore
	names := make([]string, 0, len(gt.Metrics))
	for name := range gt.Metrics {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		e := gt.Metrics[name]
		id := "dt:metric:" + name
		s, ok := g.signals[id]
		if !ok {
			ev.item(false, name+": no signal")
			if e.Class == "drop_metric" {
				rec.FalseNegatives++
				rec.Missed = append(rec.Missed, name+": no signal")
			}
			continue
		}
		// Evidence: the class the readers give it.
		switch e.Class {
		case "hard_keep":
			ev.item(s.Class == string(score.ClassHardKeep), fmt.Sprintf("%s: class %s, want hard_keep", name, s.Class))
		case "keep_high":
			ev.item(s.Class == string(score.ClassKeepHigh), fmt.Sprintf("%s: class %s, want keep_high", name, s.Class))
		case "keep_medium":
			ev.item(s.Class == string(score.ClassCandidate) && readers[id] > 0, fmt.Sprintf("%s: class %s with %d readers, want a candidate something reads", name, s.Class, readers[id]))
		case "drop_metric":
			ev.item(readers[id] == 0, fmt.Sprintf("%s: %d readers, want none", name, readers[id]))
		default:
			t.Fatalf("%s: ground-truth class %q is not scored", name, e.Class)
		}
		for _, l := range e.DropLabel {
			ev.item(readers[id] > 0 && !allLabels[id] && !usesLabel[id][l], fmt.Sprintf("%s{%s}: a reader uses the dimension, or every dimension", name, l))
		}
		// Recommendations: what tvt would raise as unread once the query
		// log covers the window. A candidate nothing reads.
		raised := s.Class == string(score.ClassCandidate) && readers[id] == 0
		switch {
		case e.Class == "drop_metric" && raised:
			rec.TruePositives++
		case e.Class == "drop_metric":
			rec.FalseNegatives++
			why := "class " + s.Class
			if s.Dormant != "" {
				why += ": " + s.Dormant
			}
			rec.Missed = append(rec.Missed, name+": not raised, "+why)
		case raised:
			rec.FalsePositives++
			rec.Wrong = append(rec.Wrong, name+": raised as unread, ground truth "+e.Class)
		}
	}

	// Every gap the ground truth lists is one the scan names.
	var named string
	for _, s := range in.Sources {
		if s.Source == scan.SourceDynatraceReaders {
			named = s.Gap
		}
	}
	for _, gap := range gt.Gaps {
		want := ""
		for phrase, source := range dynatraceGapNames {
			if strings.Contains(gap, phrase) {
				want = source
			}
		}
		if want == "" {
			t.Fatalf("ground-truth gap %q has no gap source to look for", gap)
		}
		ev.item(strings.Contains(named, want+": "), "gap not named: "+gap)
	}
	// The log covers hours of a 30-day window: nothing may be recommended.
	ev.item(len(rep.Recommendations) == 0, fmt.Sprintf("%d recommendations from a query log that covers hours", len(rep.Recommendations)))
	// And every held candidate is held for that reason.
	held := true
	for _, sc := range in.Scores {
		if sc.Held != score.HeldCoverage {
			held = false
		}
	}
	ev.item(held && len(in.Scores) > 0, "a candidate is not held for coverage")

	// Not scored yet: the logs section. tvt makes no Dynatrace log
	// signal until S24, so none may exist to be wrong about.
	for _, s := range g.signals {
		if s.Kind != graph.KindMetric {
			t.Errorf("signal %s of kind %s: score the ground truth's logs section now", s.ID, s.Kind)
		}
	}

	return benchScore{
		Evidence: evidenceScore{Found: ev.found, Total: ev.total, Score: ratio(ev.found, ev.total), Missed: orEmpty(ev.missed)},
		Recommendations: recScore{TruePositives: rec.TruePositives, FalsePositives: rec.FalsePositives, FalseNegatives: rec.FalseNegatives,
			Precision: ratio(rec.TruePositives, rec.TruePositives+rec.FalsePositives), Recall: ratio(rec.TruePositives, rec.TruePositives+rec.FalseNegatives),
			Wrong: orEmpty(rec.Wrong), Missed: orEmpty(rec.Missed)},
	}
}
