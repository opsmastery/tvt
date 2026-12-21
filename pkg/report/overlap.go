package report

import (
	"fmt"
	"slices"
	"strings"

	"github.com/opsmastery/tvt/pkg/parse"
)

// RuleOverlapsSpecific is the finding on a wildcard alert that fires for a
// target another alert already covers (S13 item 4).
const RuleOverlapsSpecific = "overlaps_specific_alert"

// overlapShown caps the alerts and matchers one finding spells out.
const overlapShown = 5

// overlaps adds a finding to each alert that fires for the same targets as
// a more specific one on the same metric and ruler, with the matcher that
// takes them out of the wildcard. It reads the expressions alone, so it
// can't tell whether the pair is on purpose: the fix says what to check.
// Grafana-managed alerts are left out: their stored expression has no
// threshold. It returns how many findings it added.
func overlaps(rows []Rule) int {
	type alert struct {
		row  int
		expr parse.AlertExpr
	}
	groups := map[string][]alert{}
	for i, r := range rows {
		if r.Kind != "alert" || r.EvaluatedBy != "" || r.Source == "loki" || r.Source == "grafana" {
			continue
		}
		if e, ok := parse.ParseAlert(r.Expr); ok {
			k := r.Source + "\x00" + e.Metrics
			groups[k] = append(groups[k], alert{i, e})
		}
	}
	n := 0
	for _, g := range groups {
		for _, w := range g {
			var names, exclude, several []string
			var narrowed [][]parse.Narrowing
			for _, s := range g {
				extra, ok := parse.Narrows(w.expr, s.expr)
				if !ok {
					continue
				}
				var ms []string
				for _, x := range extra {
					ms = append(ms, x.Matcher)
				}
				name := fmt.Sprintf("%s {%s}", rows[s.row].Name, strings.Join(ms, ", "))
				names = append(names, name)
				if len(extra) == 1 {
					exclude = append(exclude, extra[0].Exclude)
				} else {
					narrowed = append(narrowed, extra)
				}
			}
			for _, extra := range narrowed {
				// Already out when a matcher for another alert covers it.
				if slices.ContainsFunc(extra, func(x parse.Narrowing) bool { return slices.Contains(exclude, x.Exclude) }) {
					continue
				}
				var ms []string
				for _, x := range extra {
					ms = append(ms, x.Matcher)
				}
				several = append(several, "{"+strings.Join(ms, ", ")+"}")
			}
			if len(names) == 0 {
				continue
			}
			rows[w.row].Findings = append(rows[w.row].Findings, RuleFinding{Kind: RuleOverlapsSpecific,
				Detail: "one problem can page twice: the same condition on the same metric is also alerted on by " + some(names),
				Fix:    overlapFix(exclude, several)})
			n++
		}
	}
	return n
}

func overlapFix(exclude, several []string) string {
	var out []string
	if len(exclude) > 0 {
		slices.Sort(exclude)
		out = append(out, "add "+some(slices.Compact(exclude))+" to every selector of this alert")
	}
	if len(several) > 0 {
		slices.Sort(several)
		out = append(out, "no single matcher excludes "+some(slices.Compact(several))+": leave those out with unless")
	}
	return strings.Join(out, "; ") + ". Check first that the specific alert's threshold, for and severity cover what this one did there"
}

// some joins the first few of xs and counts the rest.
func some(xs []string) string {
	if len(xs) <= overlapShown {
		return strings.Join(xs, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(xs[:overlapShown], ", "), len(xs)-overlapShown)
}
