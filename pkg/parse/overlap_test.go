package parse

import (
	"fmt"
	"testing"
)

func TestNarrows(t *testing.T) {
	for _, c := range []struct {
		name, wide, specific string
		want                 string // "" when they don't overlap
	}{
		{"one queue", `queue_depth > 100`, `queue_depth{queue="payments"} > 50`, `[{queue="payments" queue!="payments"}]`},
		{"regex", `queue_depth > 100`, `queue_depth{queue=~"pay.*"} >= 100`, `[{queue=~"pay.*" queue!~"pay.*"}]`},
		{"wildcard regex", `queue_depth{queue=~".+"} > 100`, `queue_depth{queue="payments"} > 100`, `[{queue="payments" queue!="payments"}]`},
		{"shared matcher", `queue_depth{env="prod"} > 1`, `queue_depth{queue="a", env="prod"} > 1`, `[{queue="a" queue!="a"}]`},
		{"negated", `up == 0`, `up{env!="dev"} == 0`, `[{env!="dev" env="dev"}]`},
		{"two labels", `up == 0`, `up{job="a", env="prod"} == 0`, `[{env="prod" env!="prod"} {job="a" job!="a"}]`},
		{"other window", `rate(e_total[5m]) > 1`, `rate(e_total{route="/x"}[10m]) > 1`, `[{route="/x" route!="/x"}]`},
		{"ratio by route", `sum by (route) (rate(e_total[5m])) / sum by (route) (rate(r_total[5m])) > 0.05`,
			`sum(rate(e_total{route="/x"}[5m])) / sum(rate(r_total{route="/x"}[5m])) > 0.01`, `[{route="/x" route!="/x"}]`},
		{"quantile", `histogram_quantile(0.99, sum by (le, route) (rate(d_bucket[5m]))) > 1`,
			`histogram_quantile(0.99, sum by (route, le) (rate(d_bucket{route="/x"}[5m]))) > 2`, `[{route="/x" route!="/x"}]`},
		{"without", `sum without (pod) (q) > 1`, `sum without (pod) (q{queue="a"}) > 1`, `[{queue="a" queue!="a"}]`},

		{"identical", `up == 0`, `up == 0`, ""},
		{"only a threshold", `up{job="a"} > 1`, `up{job="a"} > 2`, ""},
		{"the wrong way round", `up{job="a"} == 0`, `up == 0`, ""},
		{"disjoint", `up{job="a"} == 0`, `up{job="b"} == 0`, ""},
		{"outside the wildcard", `up{job=~"a.*"} == 0`, `up{job="b"} == 0`, ""},
		{"any value", `up == 0`, `up{job=~".+"} == 0`, ""},
		{"other direction", `q > 1`, `q{queue="a"} < 1`, ""},
		{"other metric", `q > 1`, `p{queue="a"} > 1`, ""},
		{"other function", `rate(q[5m]) > 1`, `increase(q{queue="a"}[5m]) > 1`, ""},
		{"other quantile", `histogram_quantile(0.99, rate(d_bucket[5m])) > 1`, `histogram_quantile(0.5, rate(d_bucket{route="/x"}[5m])) > 1`, ""},
		{"other offset", `q > 1`, `q{queue="a"} offset 1d > 1`, ""},
		{"a sum over all", `sum(q) > 1`, `sum(q{queue="a"}) > 1`, ""},
		{"summed away", `sum by (job) (q) > 1`, `sum by (job) (q{queue="a"}) > 1`, ""},
		{"without the label", `sum without (queue) (q) > 1`, `sum without (queue) (q{queue="a"}) > 1`, ""},
		{"half a ratio", `sum by (code) (r) / sum by (code) (r) > 1`, `sum by (code) (r{code="500"}) / sum by (code) (r) > 1`, ""},
		{"matched away", `q / on (job) p > 1`, `q{queue="a"} / on (job) p{queue="a"} > 1`, ""},
		{"absent", `absent(q)`, `absent(q{queue="a"})`, ""},
		{"topk", `topk(3, q) > 1`, `topk(3, q{queue="a"}) > 1`, ""},
	} {
		w, ok1 := ParseAlert(c.wide)
		s, ok2 := ParseAlert(c.specific)
		if !ok1 || !ok2 {
			t.Fatalf("%s: didn't parse", c.name)
		}
		got := ""
		if n, ok := Narrows(w, s); ok {
			got = fmt.Sprint(n)
		}
		if got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
	for _, bad := range []string{``, `(`, `{job="a"} > 1`, `1 > 2`, `sum(rate({app="x"} |= "e" [5m])) > 1`} {
		if _, ok := ParseAlert(bad); ok {
			t.Errorf("ParseAlert(%q) accepted", bad)
		}
	}
}
