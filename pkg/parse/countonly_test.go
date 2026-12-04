package parse

import "testing"

// CountOnly marks a selector whose series count or group only checks for
// existence: their values never reach the result.
func TestPromQLCountOnly(t *testing.T) {
	for expr, want := range map[string][]bool{
		`count({job="shop"})`:                           {true},
		`topk(8, count by (__name__) ({job="shop"}))`:   {true},
		`group by (__name__) (({job="shop"}))`:          {true},
		`count without (instance) (up)`:                 {true},
		`count(rate(http_requests_total[5m]))`:          {false},
		`sum({job="shop"})`:                             {false},
		`count({job="shop"}) + shop_queue_backlog`:      {true, false},
		`count(count by (__name__) ({job="shop"}) > 1)`: {true},
		`count_values("v", up)`:                         {false},
	} {
		refs, err := PromQL(expr)
		if err != nil {
			t.Fatalf("%s: %v", expr, err)
		}
		if len(refs) != len(want) {
			t.Fatalf("%s: %d refs, want %d", expr, len(refs), len(want))
		}
		for i, r := range refs {
			if r.CountOnly != want[i] {
				t.Errorf("%s: ref %d (%s %v): CountOnly %v, want %v", expr, i, r.Metric, r.Matchers, r.CountOnly, want[i])
			}
		}
	}
}
