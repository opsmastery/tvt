package report

import (
	"sort"
	"time"

	"github.com/opsmastery/tvt/pkg/graph"
)

// BillingEstimate is said wherever a figure comes from a vendor's billing
// records and not from an invoice.
const BillingEstimate = "From the vendor's billing usage events: its own near real-time estimate of the bill, not the invoice."

// Billing is what the vendor's billing records hold for the scan's
// window, next to what tvt attributed (S22, S23 item 1; version 12).
// Report only: no row here is a recommendation or part of a total.
type Billing struct {
	// Note says what the figures are. Empty when there are none.
	Note string `json:"note,omitempty"`
	// Cost is the sum of the priced rows, for the window, not a month.
	Cost float64 `json:"cost"`
	// Usage is one row per capability, bucket, metric source and host.
	Usage []BilledUsage `json:"usage"`
	// Reconciliation is one row per capability tvt compared.
	Reconciliation []Reconciliation `json:"reconciliation"`
	// Unreconciled counts the capabilities outside tolerance.
	Unreconciled int `json:"unreconciled"`
}

// BilledUsage is one row of the vendor's billed usage.
type BilledUsage struct {
	Capability   string    `json:"capability"`
	Key          string    `json:"key,omitempty"`
	Bucket       string    `json:"bucket,omitempty"`
	MetricSource string    `json:"metric_source,omitempty"`
	Host         string    `json:"host,omitempty"`
	Events       int64     `json:"events"`
	Quantity     float64   `json:"quantity"`
	Unit         string    `json:"unit,omitempty"`
	First        time.Time `json:"first"`
	Last         time.Time `json:"last"`
	Cost         float64   `json:"cost"`
	Priced       bool      `json:"priced"`
	Method       string    `json:"method"`
}

// Reconciliation is tvt's attribution in one capability against its
// billed total for the same days.
type Reconciliation struct {
	Capability string  `json:"capability"`
	Key        string  `json:"key,omitempty"`
	Unit       string  `json:"unit,omitempty"`
	Days       int     `json:"days"`
	Billed     float64 `json:"billed"`
	Attributed float64 `json:"attributed"`
	// Unattributed is billed less attributed: negative when tvt's signals
	// add up to more than was billed. Share is its size against billed.
	Unattributed     float64 `json:"unattributed"`
	Share            float64 `json:"share"`
	UnattributedCost float64 `json:"unattributed_cost"`
	Tolerance        float64 `json:"tolerance"`
	Within           bool    `json:"within"`
	Note             string  `json:"note"`
}

func billing(usage []graph.BilledUsage, recs []graph.Reconciliation) Billing {
	b := Billing{Usage: []BilledUsage{}, Reconciliation: []Reconciliation{}}
	if len(usage) > 0 || len(recs) > 0 {
		b.Note = BillingEstimate
	}
	for _, u := range usage {
		b.Cost += u.Cost
		b.Usage = append(b.Usage, BilledUsage{Capability: u.Capability, Key: u.Key, Bucket: u.Bucket, MetricSource: u.MetricSource, Host: u.Host,
			Events: u.Events, Quantity: u.Quantity, Unit: u.Unit, First: u.First, Last: u.Last, Cost: u.Cost, Priced: u.Cost > 0, Method: u.Method})
	}
	// The dearest first: that is where an unread signal is worth finding.
	sort.SliceStable(b.Usage, func(i, j int) bool { return b.Usage[i].Cost > b.Usage[j].Cost })
	for _, r := range recs {
		row := Reconciliation{Capability: r.Capability, Key: r.Key, Unit: r.Unit, Days: r.Days, Billed: r.Billed, Attributed: r.Attributed,
			Unattributed: r.Unattributed, UnattributedCost: r.UnattributedCost, Tolerance: r.Tolerance, Within: r.Within, Note: r.Note}
		if r.Billed > 0 {
			row.Share = r.Unattributed / r.Billed
			if row.Share < 0 {
				row.Share = -row.Share
			}
		}
		if !r.Within {
			b.Unreconciled++
		}
		b.Reconciliation = append(b.Reconciliation, row)
	}
	return b
}

// Footprint is what the scan sent the backend it read (S23 item 1;
// version 12), so a user can check tvt against their own audit log.
type Footprint struct {
	// Requests is every request sent, a retried one counted once, and
	// Writes how many could change anything: counted, 0 for a scan.
	Requests int64 `json:"requests"`
	Writes   int64 `json:"writes"`
	// ScannedBytes is what the backend said tvt's queries scanned,
	// LimitBytes the cap each query carried, and Cost the most those
	// bytes can have cost at the scan's price card.
	ScannedBytes int64   `json:"scanned_bytes"`
	LimitBytes   int64   `json:"limit_bytes"`
	Cost         float64 `json:"cost"`
	// APIs is one row per API, and Skipped the sources the scan went on
	// without, each with why.
	APIs    []FootprintAPI `json:"apis"`
	Skipped []Skipped      `json:"skipped"`
}

// FootprintAPI is the requests one API was sent.
type FootprintAPI struct {
	API      string `json:"api"`
	Requests int64  `json:"requests"`
}

// Skipped is a source the scan was refused and went on without.
type Skipped struct {
	Source string `json:"source"`
	Reason string `json:"reason"`
}

func footprint(rows []graph.Footprint) *Footprint {
	if len(rows) == 0 {
		return nil // a backend whose collector does not count its requests
	}
	f := &Footprint{APIs: []FootprintAPI{}, Skipped: []Skipped{}}
	for _, r := range rows {
		f.Requests += r.Requests
		f.Writes += r.Writes
		f.ScannedBytes += r.ScannedBytes
		f.Cost += r.Cost
		f.LimitBytes = max(f.LimitBytes, r.LimitBytes)
		f.APIs = append(f.APIs, FootprintAPI{API: r.API, Requests: r.Requests})
		if r.Skipped != "" {
			f.Skipped = append(f.Skipped, Skipped{Source: r.API, Reason: r.Skipped})
		}
	}
	return f
}
