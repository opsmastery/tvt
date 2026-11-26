package parse

import (
	"reflect"
	"testing"
)

func TestToolCallQueries(t *testing.T) {
	for _, tc := range []struct {
		name, tool, args, cmd string
		want                  []ToolQuery
	}{
		{name: "MCP Prometheus tool", tool: "query_prometheus",
			args: `{"datasourceUid":"prom","expr":"sum(rate(http_requests_total[5m])) by (route)","queryType":"range"}`,
			want: []ToolQuery{{Expr: "sum(rate(http_requests_total[5m])) by (route)", Language: "promql"}}},
		{name: "MCP Loki tool", tool: "mcp__grafana__query_loki_logs",
			args: `{"logql":"{app=\"shop\"} |= \"timeout\"","limit":50}`,
			want: []ToolQuery{{Expr: `{app="shop"} |= "timeout"`, Language: "logql"}}},
		{name: "key names the language", tool: "run",
			args: `{"params":{"promql":"up{job=\"api\"}"}}`,
			want: []ToolQuery{{Expr: `up{job="api"}`, Language: "promql"}}},
		{name: "unnamed tool, parses only as PromQL", tool: "metrics",
			args: `{"query":"histogram_quantile(0.99, sum by (le) (rate(rpc_duration_seconds_bucket[5m])))"}`,
			want: []ToolQuery{{Expr: "histogram_quantile(0.99, sum by (le) (rate(rpc_duration_seconds_bucket[5m])))", Language: "promql"}}},
		{name: "unnamed tool, parses only as LogQL", tool: "search",
			args: `{"query":"{app=\"shop\"} | json | level=\"error\""}`,
			want: []ToolQuery{{Expr: `{app="shop"} | json | level="error"`, Language: "logql"}}},
		{name: "ambiguous selector is read as both", tool: "search",
			args: `{"query":"{app=\"shop\"}"}`,
			want: []ToolQuery{{Expr: `{app="shop"}`, Language: "promql"}, {Expr: `{app="shop"}`, Language: "logql"}}},
		{name: "API URL in a fetch tool", tool: "fetch",
			args: `{"url":"http://prometheus:9090/api/v1/query?query=node_load1%7Binstance%3D%22a%22%7D&time=1"}`,
			want: []ToolQuery{{Expr: `node_load1{instance="a"}`, Language: "promql"}}},
		{name: "Loki API URL", tool: "fetch",
			args: `{"url":"https://loki.example.com/loki/api/v1/query_range?query=%7Bapp%3D%22shop%22%7D"}`,
			want: []ToolQuery{{Expr: `{app="shop"}`, Language: "logql"}}},
		{name: "no query", tool: "Read", args: `{"file_path":"/tmp/x"}`},
		{name: "logcli command", tool: "Bash",
			args: `{"command":"logcli query --since=1h '{app=\"shop\"} |= \"panic\"' | head"}`,
			cmd:  `logcli query --since=1h '{app="shop"} |= "panic"' | head`,
			want: []ToolQuery{{Expr: `{app="shop"} |= "panic"`, Language: "logql"}}},
		{name: "shell tool's command argument", tool: "Bash",
			args: `{"command":"curl -s 'http://loki:3100/loki/api/v1/query_range?query=%7Bjob%3D%22nginx%22%7D'","description":"check nginx logs"}`,
			want: []ToolQuery{{Expr: `{job="nginx"}`, Language: "logql"}}},
		{name: "promtool command", tool: "Bash",
			cmd:  `promtool query instant http://localhost:9090 'rate(shop_cart_operations_total[5m])'`,
			want: []ToolQuery{{Expr: "rate(shop_cart_operations_total[5m])", Language: "promql"}}},
		{name: "curl with data-urlencode", tool: "Bash",
			cmd:  `curl -s -G http://prom:9090/api/v1/query --data-urlencode 'query=sum(up) by (job)' && echo done`,
			want: []ToolQuery{{Expr: "sum(up) by (job)", Language: "promql"}}},
		{name: "capped arguments", tool: "query_prometheus",
			args: `{"expr":"sum by (route) (rate(http_server_request_duration_seconds_count{service=\"checko`,
			want: []ToolQuery{{Expr: `sum by (route) (rate(http_server_request_duration_seconds_count{service="checko`, Language: "promql", Capped: true}}},
		{name: "cap marker", tool: "query_loki",
			args: `{"query":"{service_name=\"checkout\"} | json | duration > 2s…"}`,
			want: []ToolQuery{{Expr: `{service_name="checkout"} | json | duration > 2s`, Language: "logql", Capped: true}}},
		{name: "Explore link", tool: "fetch",
			args: `{"url":"https://grafana.example.com/explore?left=%7B%22datasource%22:%22loki%22,%22queries%22:%5B%7B%22expr%22:%22%7Bapp%3D%5C%22shop%5C%22%7D%22,%22datasource%22:%7B%22type%22:%22loki%22%7D%7D%5D%7D"}`,
			want: []ToolQuery{{Expr: `{app="shop"}`, Language: "logql"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := ToolCallQueries(tc.tool, tc.args, tc.cmd)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got  %+v\nwant %+v", got, tc.want)
			}
		})
	}
}

func TestShellWords(t *testing.T) {
	got := shellWords(`a 'b c' "d \"e\"" f\ g|h && i;j`)
	want := []string{"a", "b c", `d "e"`, "f g", "|", "h", "&&", "i", ";", "j"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func FuzzToolCallQueries(f *testing.F) {
	f.Add("query_loki", `{"query":"{a=\"b\"}"}`, `logcli query '{a="b"}'`)
	f.Add("", `{"expr":"up`, `curl -G http://p/api/v1/query --data-urlencode 'query=up'`)
	f.Fuzz(func(t *testing.T, tool, args, cmd string) {
		for _, q := range ToolCallQueries(tool, args, cmd) {
			if q.Expr == "" || (q.Language != "promql" && q.Language != "logql") {
				t.Fatalf("bad query %+v", q)
			}
		}
	})
}
