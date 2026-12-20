package scan

import (
	"time"

	"github.com/opsmastery/tvt/pkg/graph"
)

// MetricsSourceDynatrace is the signal source of a Dynatrace scan: the
// prefix of its signal IDs.
const MetricsSourceDynatrace = "dt"

const (
	// SourceDynatraceQueryLog is Dynatrace's record of executed queries
	// (dt.system.events). It shows API queries and app queries alike, so
	// for a Dynatrace signal it stands for the view log too.
	SourceDynatraceQueryLog = "dynatrace query log"
	// SourceDynatraceReaders are the stored readers tvt lists on a
	// Dynatrace tenant: anomaly detectors, SLOs, dashboards and
	// notebooks. A definition source like SLO files: its gap names what
	// tvt could not read, and it is left out of LogCoverage.
	SourceDynatraceReaders = "dynatrace readers"
)

// DirectReader is a consumer whose reads the collector resolved itself,
// from a query language this package does not parse (Dynatrace's DQL).
type DirectReader struct {
	Consumer graph.Consumer
	Reads    []DirectRead
}

// DirectRead is one metric a DirectReader reads.
type DirectRead struct {
	Metric string
	// Labels are the dimensions the read names. AllLabels means it reads
	// every dimension.
	Labels    []graph.LabelRef
	AllLabels bool
	// Assumed means the read was not fully understood.
	Assumed bool
	Reasons []string
	// LastSeen is when the read was last observed. Zero for a stored
	// definition.
	LastSeen time.Time
	Actor    string
}

// addDirect records the readers' references. A read of a metric the scan
// did not collect has no signal to protect and is left out.
func (r *resolver) addDirect(readers []DirectReader) []graph.Consumer {
	var out []graph.Consumer
	for _, d := range readers {
		out = append(out, d.Consumer)
		evd := d.Consumer.Kind.Evidence()
		r.consumerEvd[d.Consumer.ID] = evd
		for _, rd := range d.Reads {
			id, ok := r.metricSignal(rd.Metric, true)
			if !ok {
				continue
			}
			r.add(graph.Reference{
				SignalID: id, ConsumerID: d.Consumer.ID, Evidence: evd,
				Labels: rd.Labels, AllLabels: rd.AllLabels, Assumed: rd.Assumed, Reasons: rd.Reasons,
				LastSeen: rd.LastSeen, Actor: rd.Actor,
			})
		}
	}
	return out
}
