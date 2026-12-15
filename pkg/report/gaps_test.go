package report

import (
	"reflect"
	"testing"

	"github.com/opsmastery/tvt/pkg/graph"
)

// Readers assumed because their datasource type isn't parsed are one
// header gap per type (issue #228), however many panels there are; other
// assumed readers keep a gap each. Acknowledging by type works.
func TestAssumedGapsByDatasourceType(t *testing.T) {
	const cw = "on a cloudwatch datasource, which tvt doesn't parse: read as PromQL against collected metrics"
	const py = "on a grafana-pyroscope-datasource datasource, which tvt doesn't parse: read as PromQL against collected metrics"
	consumers := map[string]graph.Consumer{
		"c1": {ID: "c1", Name: "AWS / ELB"}, "c2": {ID: "c2", Name: "AWS / RDS"},
		"c3": {ID: "c3", Name: "AWS / SQS"}, "c4": {ID: "c4", Name: "AWS / EC2"},
		"c5": {ID: "c5", Name: "Profiles / CPU"}, "c6": {ID: "c6", Name: "Old / panel"},
	}
	refs := []graph.Reference{
		{SignalID: "prom:metric:a", ConsumerID: "c1", Assumed: true, Reasons: []string{"query didn't parse", cw}},
		{SignalID: "prom:metric:a", ConsumerID: "c2", Assumed: true, Reasons: []string{cw}},
		{SignalID: "prom:metric:b", ConsumerID: "c3", Assumed: true, Reasons: []string{cw}},
		{SignalID: "prom:metric:c", ConsumerID: "c4", Assumed: true, Reasons: []string{cw}},
		{SignalID: "prom:metric:a", ConsumerID: "c5", Assumed: true, Reasons: []string{py}},
		{SignalID: "prom:metric:a", ConsumerID: "c6", Assumed: true, Reasons: []string{"variable $metric"}},
		{SignalID: "prom:metric:d", ConsumerID: "c6"}, // not assumed: no gap
	}
	g := newGaps(nil, []Acknowledgement{{Source: SourceAssumedRefs, Match: "on cloudwatch datasources", Reason: "CloudWatch reads AWS, not Prometheus"}})
	got := g.assumedGaps(refs, consumers)
	want := []Gap{
		{Source: SourceAssumedRefs, Kind: GapAssumed, Text: "Old / panel is assumed to read 1 signal (variable $metric)"},
		{Source: SourceAssumedRefs, Kind: GapAssumed, Text: "4 readers on cloudwatch datasources, which tvt doesn't parse, are assumed to read 3 signals (AWS / EC2, AWS / ELB, AWS / RDS, 1 more)",
			Acknowledged: true, Reason: "CloudWatch reads AWS, not Prometheus"},
		{Source: SourceAssumedRefs, Kind: GapAssumed, Text: "1 reader on grafana-pyroscope-datasource datasources, which tvt doesn't parse, is assumed to read 1 signal (Profiles / CPU)"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("gaps:\n got %+v\nwant %+v", got, want)
	}
}
