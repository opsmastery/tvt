package parse

import (
	"strings"
	"testing"
)

// A query over maxQueryBytes isn't parsed (code scanning alert 4: the
// per-byte context slice is sized from the query). It gets the reading of
// a query that doesn't parse: an error and assumed refs, never "reads
// nothing".
func TestOversizedQueryIsConservative(t *testing.T) {
	prom := strings.Repeat(`up{job="$job"} or `, maxQueryBytes/17) + `up{job="$job"}`
	logs := strings.Repeat(`{app="$app"} |= "x" or `, maxQueryBytes/20)
	if len(prom) <= maxQueryBytes || len(logs) <= maxQueryBytes {
		t.Fatalf("test queries too short: %d, %d", len(prom), len(logs))
	}
	for name, parse := range map[string]func(string) ([]Ref, error){"PromQL": PromQL, "LogQL": LogQL} {
		q := prom
		if name == "LogQL" {
			q = logs
		}
		refs, err := parse(q)
		if err == nil || !strings.Contains(err.Error(), "limit") {
			t.Errorf("%s: err %v, want the size limit", name, err)
		}
		if len(refs) == 0 {
			t.Errorf("%s: no refs, want the assumed fallback", name)
		}
		for _, r := range refs {
			if !r.Assumed {
				t.Errorf("%s: %+v not assumed", name, r)
			}
		}
	}
	if ctx := scanContexts(prom); ctx != nil {
		t.Errorf("scanContexts over the limit: %d contexts, want nil", len(ctx))
	}
	if got, vars := substituteGrafanaVars(prom); got != prom || vars != nil {
		t.Error("substituteGrafanaVars changed a query over the limit")
	}
}
