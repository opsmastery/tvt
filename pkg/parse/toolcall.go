package parse

import (
	"encoding/json"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// ToolQuery is one telemetry query an AI agent's tool call ran (S15 item
// 7): read from the call's arguments (gen_ai.tool.call.arguments on a
// GenAI span, tool_parameters on a tool_result log event) or from the
// command line it ran (full_command).
type ToolQuery struct {
	Expr     string
	Language string // "promql" or "logql"
	// Capped: the argument was cut short (a truncate_all cap, or a marker
	// such as "…" or "[truncated]"). Expr is what was left; names it
	// spells out still count, as for any query that doesn't parse.
	Capped bool
}

// queryKeys are argument names that hold a query, lower case. A key that
// names its language decides it.
var queryKeys = map[string]string{
	"query": "", "expr": "", "expression": "", "q": "", "promql": "promql",
	"logql": "logql", "query_expr": "", "querystring": "", "query_string": "",
	"promql_query": "promql", "logql_query": "logql",
}

// commandKeys are argument names that hold a command line (a shell
// tool's command), lower case.
var commandKeys = map[string]bool{"command": true, "cmd": true, "script": true, "full_command": true}

// maxToolInput bounds the arguments and the command line read from one
// tool call (1 MiB), and maxToolQuery one query read from them (64 KiB).
// An agent's tool call can carry a whole file; a longer input is cut at
// the bound and what it yields is Capped, so names it spells out still
// count without parsing megabytes as a query.
const (
	maxToolInput = 1 << 20
	maxToolQuery = 64 << 10
)

// capMarkers end a value a cap cut short.
var capMarkers = []string{"…", "...", "[truncated]", "<truncated>", "(truncated)"}

// ToolCallQueries returns the PromQL and LogQL queries a tool call ran,
// from its tool name, its arguments (a JSON object, possibly cut short by
// a cap) and the command line it ran, either of which may be empty. A
// query is read from an argument whose name holds one (query, expr,
// promql, logql…), at any depth; from a Prometheus or Loki HTTP API URL
// or a Grafana Explore link in any string; and from logcli, promtool and
// curl command lines. The language comes from the argument's name, the
// URL's path, the command or the tool's name, and otherwise from what the
// query parses as.
//
// Arguments that aren't valid JSON (a cap cut them) are searched for
// "query": "…" pairs; what is found is Capped.
func ToolCallQueries(tool, args, command string) []ToolQuery {
	var out []ToolQuery
	seen := map[string]bool{}
	cut := false
	if len(args) > maxToolInput {
		args, cut = args[:maxToolInput], true
	}
	if len(command) > maxToolInput {
		command, cut = command[:maxToolInput], true
	}
	add := func(q ToolQuery) {
		if len(q.Expr) > maxToolQuery {
			q.Expr, q.Capped = q.Expr[:maxToolQuery], true
		}
		q.Capped = q.Capped || cut
		q.Expr = strings.TrimSpace(q.Expr)
		if q.Expr == "" {
			return
		}
		if stripped, ok := stripCapMarker(q.Expr); ok {
			q.Expr, q.Capped = stripped, true
		}
		if q.Expr == "" {
			return
		}
		langs := []string{q.Language}
		if q.Language == "" {
			langs = guessLanguages(q.Expr, tool)
		}
		for _, l := range langs {
			q.Language = l
			k := l + "\x00" + q.Expr
			if !seen[k] {
				seen[k] = true
				out = append(out, q)
			}
		}
	}
	if strings.TrimSpace(args) != "" {
		var v any
		if err := json.Unmarshal([]byte(args), &v); err == nil {
			walkArgs(v, "", add)
		} else {
			for _, q := range cappedArgQueries(args) {
				add(q)
			}
		}
	}
	if strings.TrimSpace(command) != "" {
		for _, q := range commandQueries(command) {
			add(q)
		}
	}
	return out
}

// walkArgs visits a decoded JSON value: object keys in sorted order, so
// the result doesn't depend on map order.
func walkArgs(v any, key string, add func(ToolQuery)) {
	switch x := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			walkArgs(x[k], k, add)
		}
	case []any:
		for _, e := range x {
			walkArgs(e, key, add)
		}
	case string:
		if lang, ok := queryKeys[strings.ToLower(key)]; ok {
			add(ToolQuery{Expr: x, Language: lang})
			return
		}
		if commandKeys[strings.ToLower(key)] {
			for _, q := range commandQueries(x) {
				add(q)
			}
		}
		for _, q := range stringQueries(x) {
			add(q)
		}
	}
}

// cappedPairRe finds "query": "…" pairs in arguments a cap cut short; the
// value may be unterminated.
var cappedPairRe = regexp.MustCompile(`"([A-Za-z_]+)"\s*:\s*"((?:[^"\\]|\\.)*)("?)`)

func cappedArgQueries(args string) []ToolQuery {
	var out []ToolQuery
	for _, m := range cappedPairRe.FindAllStringSubmatch(args, -1) {
		lang, ok := queryKeys[strings.ToLower(m[1])]
		if !ok {
			continue
		}
		out = append(out, ToolQuery{Expr: unescapeJSONString(m[2]), Language: lang, Capped: true})
	}
	return out
}

// unescapeJSONString decodes the escapes in the body of a JSON string
// (without its quotes). A malformed or cut-off escape is kept as written.
func unescapeJSONString(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '\\' || i+1 >= len(s) {
			b.WriteByte(c)
			continue
		}
		switch e := s[i+1]; e {
		case '"', '\\', '/':
			b.WriteByte(e)
		case 'b':
			b.WriteByte('\b')
		case 'f':
			b.WriteByte('\f')
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case 't':
			b.WriteByte('\t')
		case 'u':
			r, n := jsonUnicodeEscape(s[i:])
			if n == 0 {
				b.WriteByte(c)
				continue
			}
			b.WriteRune(r)
			i += n - 2
		default:
			b.WriteByte(c)
			continue
		}
		i++
	}
	return b.String()
}

// jsonUnicodeEscape decodes a \uXXXX escape at the start of s, with its
// low surrogate if it is a high one, and returns the rune and the bytes
// used (0 if s doesn't start with one). A lone surrogate is U+FFFD.
func jsonUnicodeEscape(s string) (rune, int) {
	hex := func(s string) (rune, bool) {
		if len(s) < 6 || s[0] != '\\' || s[1] != 'u' {
			return 0, false
		}
		v, err := strconv.ParseUint(s[2:6], 16, 16)
		return rune(v), err == nil
	}
	r, ok := hex(s)
	if !ok {
		return 0, 0
	}
	if utf16.IsSurrogate(r) {
		if r2, ok := hex(s[6:]); ok {
			if d := utf16.DecodeRune(r, r2); d != utf8.RuneError {
				return d, 12
			}
		}
		return utf8.RuneError, 6
	}
	return r, 6
}

// stringQueries: queries inside a free-text string, such as a URL.
func stringQueries(s string) []ToolQuery {
	var out []ToolQuery
	for _, m := range urlRe.FindAllString(s, -1) {
		out = append(out, urlQueries(m)...)
	}
	return out
}

var urlRe = regexp.MustCompile(`https?://[^\s"'<>` + "`" + `]+|/(?:loki/)?api/v1/(?:query|query_range|series)\?[^\s"'<>` + "`" + `]+|/explore\?[^\s"'<>` + "`" + `]+`)

// urlQueries reads a Prometheus or Loki HTTP API URL's query parameter,
// or a Grafana Explore link's queries.
func urlQueries(raw string) []ToolQuery {
	raw = strings.TrimRight(raw, ".,;:)")
	u, err := url.Parse(raw)
	if err != nil {
		return nil
	}
	if strings.HasSuffix(strings.TrimSuffix(u.Path, "/"), "/explore") {
		var out []ToolQuery
		for _, s := range GrafanaLinkSteps(raw) {
			if s.Kind == StepExplore && s.Language != "" {
				out = append(out, ToolQuery{Expr: s.Expr, Language: s.Language})
			}
		}
		return out
	}
	return apiQueries(u.Path, u.Query())
}

func apiQueries(path string, q url.Values) []ToolQuery {
	if !strings.Contains(path, "/api/v1/") {
		return nil
	}
	lang := "promql"
	if strings.Contains(path, "/loki/") {
		lang = "logql"
	}
	var out []ToolQuery
	for _, k := range []string{"query", "match[]"} {
		for _, v := range q[k] {
			out = append(out, ToolQuery{Expr: v, Language: lang})
		}
	}
	return out
}

// commandQueries reads logcli, promtool and curl/wget invocations in a
// command line (several may be joined with pipes, && or ;).
func commandQueries(command string) []ToolQuery {
	var out []ToolQuery
	words := shellWords(command)
	for i := 0; i < len(words); i++ {
		base := words[i]
		if j := strings.LastIndexByte(base, '/'); j >= 0 {
			base = base[j+1:]
		}
		switch base {
		case "logcli":
			if e, ok := firstArgAfter(words[i+1:], map[string]bool{"query": true, "instant-query": true, "series": true}, 0); ok {
				out = append(out, ToolQuery{Expr: e, Language: "logql"})
			}
		case "promtool":
			// promtool query instant <server> <expr>; range and series
			// take the server too.
			if e, ok := firstArgAfter(words[i+1:], map[string]bool{"instant": true, "range": true, "series": true}, 1); ok {
				out = append(out, ToolQuery{Expr: e, Language: "promql"})
			}
		case "curl", "wget", "http", "xh":
			out = append(out, curlQueries(words[i+1:])...)
		}
	}
	return out
}

// firstArgAfter returns the first positional word after one of subs,
// skipping skip positional words (promtool's server URL) and flags.
func firstArgAfter(words []string, subs map[string]bool, skip int) (string, bool) {
	found := false
	for _, w := range words {
		if isCommandBreak(w) {
			return "", false
		}
		if strings.HasPrefix(w, "-") {
			continue
		}
		if !found {
			found = subs[w]
			continue
		}
		if skip > 0 {
			skip--
			continue
		}
		return w, true
	}
	return "", false
}

func isCommandBreak(w string) bool { return w == "|" || w == "&&" || w == "||" || w == ";" }

// curlQueries: the query of an API URL, and of --data-urlencode or -d
// "query=…" arguments sent to one.
func curlQueries(words []string) []ToolQuery {
	var path string
	form := url.Values{}
	var out []ToolQuery
	for i := 0; i < len(words); i++ {
		w := words[i]
		if isCommandBreak(w) {
			break
		}
		switch {
		case w == "--data-urlencode" || w == "-d" || w == "--data" || w == "--data-raw" || w == "-G":
			if w == "-G" || i+1 >= len(words) {
				continue
			}
			i++
			k, v, ok := strings.Cut(words[i], "=")
			if !ok {
				continue
			}
			if w != "--data-urlencode" {
				if d, err := url.QueryUnescape(v); err == nil {
					v = d
				}
			}
			form.Add(k, v)
		case strings.HasPrefix(w, "http://") || strings.HasPrefix(w, "https://") || strings.HasPrefix(w, "/"):
			u, err := url.Parse(w)
			if err != nil {
				continue
			}
			path = u.Path
			out = append(out, urlQueries(w)...)
		}
	}
	if path != "" && len(form) > 0 {
		out = append(out, apiQueries(path, form)...)
	}
	return out
}

// shellWords splits a command line into words, honouring single and
// double quotes and backslash escapes, and keeping |, &&, || and ; as
// words of their own. It's a reader for logged commands, not a shell.
func shellWords(s string) []string {
	var out []string
	var b strings.Builder
	in := false // a word has started (quotes may make it empty)
	flush := func() {
		if in {
			out = append(out, b.String())
		}
		b.Reset()
		in = false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\'':
			in = true
			j := strings.IndexByte(s[i+1:], '\'')
			if j < 0 {
				b.WriteString(s[i+1:])
				i = len(s)
				continue
			}
			b.WriteString(s[i+1 : i+1+j])
			i += j + 1
		case c == '"':
			in = true
			for i++; i < len(s) && s[i] != '"'; i++ {
				if s[i] == '\\' && i+1 < len(s) && strings.IndexByte("\"\\$`", s[i+1]) >= 0 {
					i++
				}
				b.WriteByte(s[i])
			}
		case c == '\\' && i+1 < len(s):
			in = true
			i++
			b.WriteByte(s[i])
		case c == ' ' || c == '\t' || c == '\n':
			flush()
		case c == '|' || c == ';' || c == '&':
			flush()
			op := string(c)
			if (c == '|' || c == '&') && i+1 < len(s) && s[i+1] == c {
				op += string(c)
				i++
			}
			if op != "&" {
				out = append(out, op)
			}
		default:
			in = true
			b.WriteByte(c)
		}
	}
	flush()
	return out
}

// stripCapMarker removes a cap's marker from the end of a value.
func stripCapMarker(s string) (string, bool) {
	for _, m := range capMarkers {
		if strings.HasSuffix(s, m) {
			return strings.TrimSpace(strings.TrimSuffix(s, m)), true
		}
	}
	return s, false
}

// guessLanguages: the tool's name when it says Loki or Prometheus, then
// what the query parses as. A query that parses as both (a bare {a="b"},
// or rate({a="b"}[5m])) is read as both: unknown means used, so it
// protects what it selects in either language.
func guessLanguages(expr, tool string) []string {
	t := strings.ToLower(tool)
	switch {
	case strings.Contains(t, "loki") || strings.Contains(t, "logql"):
		return []string{"logql"}
	case strings.Contains(t, "prometheus") || strings.Contains(t, "promql") || strings.Contains(t, "mimir"):
		return []string{"promql"}
	}
	logOK, promOK := parses(expr, "logql"), parses(expr, "promql")
	switch {
	case logOK && promOK:
		return []string{"promql", "logql"}
	case logOK:
		return []string{"logql"}
	case promOK:
		return []string{"promql"}
	}
	// Neither parses (often a capped query): whichever it looks like. The
	// names it spells out still resolve against collected signals.
	if looksLogQL(expr) {
		return []string{"logql"}
	}
	return []string{"promql"}
}

var logRangeRe = regexp.MustCompile(`\(\s*\{`)

func looksLogQL(expr string) bool {
	e := strings.TrimSpace(expr)
	if strings.Contains(e, "__name__") {
		return false
	}
	return strings.HasPrefix(e, "{") || logRangeRe.MatchString(e) || strings.Contains(e, "|=") || strings.Contains(e, "|~")
}
