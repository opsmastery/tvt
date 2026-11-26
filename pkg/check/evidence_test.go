package check

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/opsmastery/tvt/pkg/report"
)

// TestAgentEvidenceFields (S15 item 7): the query argument of an agent's
// tool call is tvt's evidence of what the agent read. A cap passes; a
// delete passes only while the other signal's records keep a copy in the
// same config; deleting it from both, or from the only signal this config
// carries, is refused.
func TestAgentEvidenceFields(t *testing.T) {
	now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	m := report.Manifest{Version: 2, Repo: "r", GeneratedAt: now,
		PipelineDefs:  []report.PipelineDef{{Name: "agents", Kind: "otelcol", Files: []string{"config.yaml"}}},
		RecordMatches: report.BuiltinRecordMatches}
	const head = "receivers:\n  otlp:\n    protocols:\n      http:\nexporters:\n  debug:\n"
	config := func(traceStmts, logStmts []string, attrs string, signals ...string) Files {
		var b strings.Builder
		b.WriteString(head + "processors:\n")
		if len(traceStmts) > 0 {
			b.WriteString("  transform/spans:\n    trace_statements:\n")
			for _, s := range traceStmts {
				b.WriteString("      - '" + strings.ReplaceAll(s, "'", "''") + "'\n")
			}
		}
		if len(logStmts) > 0 {
			b.WriteString("  transform/logs:\n    log_statements:\n")
			for _, s := range logStmts {
				b.WriteString("      - '" + strings.ReplaceAll(s, "'", "''") + "'\n")
			}
		}
		if attrs != "" {
			b.WriteString("  attributes/logs:\n    actions:\n      - key: " + attrs + "\n        action: delete\n")
		}
		b.WriteString("service:\n  pipelines:\n")
		for _, sig := range signals {
			var procs []string
			switch {
			case sig == "traces" && len(traceStmts) > 0:
				procs = append(procs, "transform/spans")
			case sig == "logs" && len(logStmts) > 0:
				procs = append(procs, "transform/logs")
			}
			if sig == "logs" && attrs != "" {
				procs = append(procs, "attributes/logs")
			}
			b.WriteString("    " + sig + ":\n      receivers: [otlp]\n      processors: [" + strings.Join(procs, ", ") + "]\n      exporters: [debug]\n")
		}
		src := b.String()
		return func(path string) ([]byte, error) {
			if path == "config.yaml" {
				return []byte(src), nil
			}
			return nil, errors.New("no such file")
		}
	}
	base := config(nil, nil, "", "traces", "logs")
	refused := func(h Files) []string {
		var out []string
		for _, f := range Run(Input{Manifest: m, Base: base, Head: h, Now: now, SkipConfirmation: true}).Findings {
			if f.Rule == RuleRecord {
				out = append(out, f.Reason)
			}
		}
		return out
	}
	delSpanArgs := `delete_key(span.attributes, "gen_ai.tool.call.arguments")`
	delLogParams := `delete_key(log.attributes, "tool_parameters")`
	for _, tc := range []struct {
		name   string
		head   Files
		refuse bool
		want   string
	}{
		{name: "cap on spans", head: config([]string{`truncate_all(span.attributes, 512)`}, nil, "", "traces", "logs")},
		{name: "cap with a marker", head: config([]string{
			`set(span.attributes["gen_ai.tool.call.arguments"], Concat([Substring(span.attributes["gen_ai.tool.call.arguments"], 0, 256), "…"], "")) where Len(span.attributes["gen_ai.tool.call.arguments"]) > 256`,
		}, nil, "", "traces", "logs")},
		{name: "delete on spans, log events keep the copy", head: config([]string{delSpanArgs}, nil, "", "traces", "logs")},
		{name: "delete on log events, spans keep the copy", head: config(nil, []string{delLogParams}, "", "traces", "logs")},
		{name: "deleted from both", head: config([]string{delSpanArgs}, []string{delLogParams}, "", "traces", "logs"), refuse: true,
			want: "deletes gen_ai.tool.call.arguments from record spans with no copy kept on record log events"},
		{name: "deleted from both, attributes processor on logs", head: config([]string{delSpanArgs}, nil, "full_command", "traces", "logs"), refuse: true,
			want: "deletes full_command of record log events with no copy kept on record spans"},
		{name: "a traces-only config deletes it", head: config([]string{delSpanArgs}, nil, "", "traces"), refuse: true,
			want: "cap it with truncate_all instead"},
		{name: "keep_keys drops it from both", head: config(
			[]string{`keep_keys(span.attributes, ["gen_ai.operation.name", "gen_ai.tool.name", "gen_ai.tool.call.id", "success", "error.type"])`},
			[]string{`keep_keys(log.attributes, ["event.name", "tool_name", "success"])`}, "", "traces", "logs"), refuse: true},
		{name: "scoped away from records", head: config(
			[]string{delSpanArgs + ` where span.attributes["gen_ai.operation.name"] == "chat"`},
			[]string{delLogParams + ` where log.attributes["event.name"] == "user_prompt"`}, "", "traces", "logs")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := refused(tc.head)
			if tc.refuse != (len(got) > 0) {
				t.Fatalf("refused = %v, want %v: %q", len(got) > 0, tc.refuse, got)
			}
			if tc.want != "" && !strings.Contains(strings.Join(got, "\n"), tc.want) {
				t.Errorf("reasons %q, want one containing %q", got, tc.want)
			}
		})
	}
}
