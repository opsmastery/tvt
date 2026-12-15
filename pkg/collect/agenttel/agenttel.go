// Package agenttel reads AI agent telemetry for the queries agents ran
// (S15 item 7). An agent that reads Prometheus, Mimir or Loki through a
// tool (an MCP server, a shell command, a fetch) leaves the query in its
// own telemetry: the GenAI execute_tool span's gen_ai.tool.call.arguments,
// or a tool_result log event's tool_parameters and full_command. Those
// queries are agent reads, and they are often the only record of them:
// an agent that queries a backend through a proxy, or one Grafana Cloud
// logs without the query text, shows up nowhere else.
//
// The input is OTLP JSON as the Collector's file exporter writes it, one
// export request (resourceSpans or resourceLogs) per line, plain or .gz.
// tvt reads files only; it never queries a trace or log backend for them.
package agenttel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/opsmastery/tvt/internal/logfile"
	"github.com/opsmastery/tvt/pkg/collect"
	"github.com/opsmastery/tvt/pkg/parse"
)

// Source is the LoggedQuery.Source of agent telemetry queries.
const Source = "agent-telemetry"

// Attribute names (GenAI semantic conventions, and the tool_result log
// events coding agents emit).
const (
	attrOperation = "gen_ai.operation.name"
	attrToolName  = "gen_ai.tool.name"
	attrCallID    = "gen_ai.tool.call.id"
	attrArgs      = "gen_ai.tool.call.arguments"
	attrEventName = "event.name"
)

var (
	toolNameAttrs = []string{attrToolName, "tool_name", "tool.name"}
	callIDAttrs   = []string{attrCallID, "tool_use_id", "tool_call_id"}
	argsAttrs     = []string{attrArgs, "tool_parameters", "tool_input", "tool_arguments"}
	commandAttrs  = []string{"full_command"}
)

// Log reads agent telemetry files.
type Log struct {
	Paths []string // files or glob patterns
}

// Result is what a read found.
type Result struct {
	// Queries are the telemetry queries tool calls ran, oldest first, each
	// with Agent set (the resource's service.name).
	Queries []collect.LoggedQuery
	// ToolCalls counts the tool calls in the window (a call seen as both
	// a span and a log event counts once); Capped counts those whose
	// arguments a cap cut short, so what they read may be incomplete.
	ToolCalls, Capped int
	// Agents are the agents whose tool calls ran a query, sorted.
	Agents []string
}

// errNotOTLP means no line in a non-empty file parsed as an OTLP export.
var errNotOTLP = errors.New("no line parsed as OTLP JSON (resourceSpans or resourceLogs)")

// Read returns the queries agents' tool calls ran at or after since.
func (l *Log) Read(ctx context.Context, since time.Time) (Result, error) {
	files, err := logfile.Expand(l.Paths)
	if err != nil {
		return Result{}, fmt.Errorf("agent telemetry: %w", err)
	}
	var res Result
	seenCall := map[string]bool{}
	agents := map[string]bool{}
	for _, path := range files {
		var lines, parsed int
		err := logfile.ScanFile(ctx, path, func(raw []byte) {
			lines++
			var req exportRequest
			if json.Unmarshal(raw, &req) != nil || (req.ResourceSpans == nil && req.ResourceLogs == nil) {
				return
			}
			parsed++
			for _, c := range req.toolCalls() {
				if c.at.Before(since) {
					continue
				}
				if c.callID != "" {
					k := c.agent + "\x00" + c.callID
					if seenCall[k] {
						continue
					}
					seenCall[k] = true
				}
				res.ToolCalls++
				qs := parse.ToolCallQueries(c.tool, c.args, c.command)
				capped := false
				for _, q := range qs {
					capped = capped || q.Capped
					res.Queries = append(res.Queries, collect.LoggedQuery{
						Source: Source, Expr: q.Expr, Language: q.Language, At: c.at,
						Actor: c.agent, Agent: c.agent,
					})
					agents[c.agent] = true
				}
				if capped {
					res.Capped++
				}
			}
		})
		if err == nil && lines > 0 && parsed == 0 {
			err = errNotOTLP
		}
		if err != nil {
			return Result{}, fmt.Errorf("agent telemetry %s: %w", path, err)
		}
	}
	sort.SliceStable(res.Queries, func(i, j int) bool { return res.Queries[i].At.Before(res.Queries[j].At) })
	for a := range agents {
		res.Agents = append(res.Agents, a)
	}
	sort.Strings(res.Agents)
	return res, nil
}

// toolCall is one tool call, from a span or a log event.
type toolCall struct {
	agent, tool, callID string
	args, command       string
	at                  time.Time
}

func (r exportRequest) toolCalls() []toolCall {
	var out []toolCall
	for _, rs := range r.ResourceSpans {
		agent := agentName(rs.Resource.Attributes)
		for _, ss := range rs.ScopeSpans {
			for _, sp := range ss.Spans {
				attrs := attrMap(sp.Attributes)
				if attrs[attrOperation] != "execute_tool" {
					continue
				}
				out = append(out, newCall(agent, attrs, unixNano(sp.StartTimeUnixNano)))
			}
		}
	}
	for _, rl := range r.ResourceLogs {
		agent := agentName(rl.Resource.Attributes)
		for _, sl := range rl.ScopeLogs {
			for _, lr := range sl.LogRecords {
				attrs := attrMap(lr.Attributes)
				name := lr.EventName
				if name == "" {
					name = attrs[attrEventName]
				}
				if !isToolResult(name) {
					continue
				}
				at := unixNano(lr.TimeUnixNano)
				if at.IsZero() {
					at = unixNano(lr.ObservedTimeUnixNano)
				}
				out = append(out, newCall(agent, attrs, at))
			}
		}
	}
	return out
}

func newCall(agent string, attrs map[string]string, at time.Time) toolCall {
	return toolCall{agent: agent, tool: first(attrs, toolNameAttrs), callID: first(attrs, callIDAttrs),
		args: first(attrs, argsAttrs), command: first(attrs, commandAttrs), at: at}
}

// isToolResult: a tool_result event, bare or with an agent's prefix
// (agent.tool_result), or the GenAI convention's name for one.
func isToolResult(name string) bool {
	return name == "tool_result" || strings.HasSuffix(name, ".tool_result") || name == "gen_ai.tool.result"
}

func first(attrs map[string]string, keys []string) string {
	for _, k := range keys {
		if v := attrs[k]; v != "" {
			return v
		}
	}
	return ""
}

func agentName(attrs []keyValue) string {
	if n := attrMap(attrs)["service.name"]; n != "" {
		return n
	}
	return "unknown-agent"
}

// unixNano reads an OTLP JSON timestamp: a decimal string (protojson's
// encoding of a 64-bit integer) or a number.
func unixNano(raw json.RawMessage) time.Time {
	s := strings.Trim(strings.TrimSpace(string(raw)), `"`)
	if s == "" || s == "0" {
		return time.Time{}
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		f, ferr := strconv.ParseFloat(s, 64)
		if ferr != nil || f <= 0 || f > 9.2e18 {
			return time.Time{}
		}
		n = int64(f)
	}
	if n <= 0 {
		return time.Time{}
	}
	return time.Unix(0, n).UTC()
}

// OTLP JSON, only the fields tvt reads.
type exportRequest struct {
	ResourceSpans []struct {
		Resource   resource `json:"resource"`
		ScopeSpans []struct {
			Spans []struct {
				Name              string          `json:"name"`
				StartTimeUnixNano json.RawMessage `json:"startTimeUnixNano"`
				Attributes        []keyValue      `json:"attributes"`
			} `json:"spans"`
		} `json:"scopeSpans"`
	} `json:"resourceSpans"`
	ResourceLogs []struct {
		Resource  resource `json:"resource"`
		ScopeLogs []struct {
			LogRecords []struct {
				TimeUnixNano         json.RawMessage `json:"timeUnixNano"`
				ObservedTimeUnixNano json.RawMessage `json:"observedTimeUnixNano"`
				EventName            string          `json:"eventName"`
				Attributes           []keyValue      `json:"attributes"`
			} `json:"logRecords"`
		} `json:"scopeLogs"`
	} `json:"resourceLogs"`
}

type resource struct {
	Attributes []keyValue `json:"attributes"`
}

type keyValue struct {
	Key   string   `json:"key"`
	Value anyValue `json:"value"`
}

type anyValue struct {
	StringValue *string         `json:"stringValue"`
	BoolValue   *bool           `json:"boolValue"`
	IntValue    json.RawMessage `json:"intValue"`
	DoubleValue *float64        `json:"doubleValue"`
	ArrayValue  *struct {
		Values []anyValue `json:"values"`
	} `json:"arrayValue"`
	KvlistValue *struct {
		Values []keyValue `json:"values"`
	} `json:"kvlistValue"`
}

// attrMap flattens attributes to strings. A structured value (an
// argument map recorded as a kvlist) becomes its JSON, which is how
// arguments recorded as a string read too.
func attrMap(kvs []keyValue) map[string]string {
	m := make(map[string]string, len(kvs))
	for _, kv := range kvs {
		switch v := kv.Value.native(0).(type) {
		case string:
			m[kv.Key] = v
		case nil:
		default:
			if b, err := json.Marshal(v); err == nil {
				m[kv.Key] = string(b)
			}
		}
	}
	return m
}

// maxDepth bounds how deep nested values are read.
const maxDepth = 32

func (v anyValue) native(depth int) any {
	if depth > maxDepth {
		return nil
	}
	switch {
	case v.StringValue != nil:
		return *v.StringValue
	case v.BoolValue != nil:
		return *v.BoolValue
	case len(v.IntValue) > 0:
		return strings.Trim(string(v.IntValue), `"`)
	case v.DoubleValue != nil:
		return *v.DoubleValue
	case v.ArrayValue != nil:
		out := make([]any, 0, len(v.ArrayValue.Values))
		for _, e := range v.ArrayValue.Values {
			out = append(out, e.native(depth+1))
		}
		return out
	case v.KvlistValue != nil:
		out := make(map[string]any, len(v.KvlistValue.Values))
		for _, kv := range v.KvlistValue.Values {
			out[kv.Key] = kv.Value.native(depth + 1)
		}
		return out
	}
	return nil
}
