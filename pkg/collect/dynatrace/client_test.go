package dynatrace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

const (
	platformToken = "dt0s16.SAMPLE.PLATFORMSECRETVALUE"
	apiToken      = "dt0c01.SAMPLE.CLASSICSECRETVALUE"
)

// testClient returns a client whose platform and classic APIs are both
// srv, reached through srv's own TLS transport.
func testClient(t *testing.T, srv *httptest.Server) *Client {
	t.Helper()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return &Client{
		PlatformURL: srv.URL, ClassicURL: srv.URL,
		PlatformToken: platformToken, APIToken: apiToken,
		ExtraHosts: []string{u.Host},
		Transport:  srv.Client().Transport,
	}
}

func TestNew(t *testing.T) {
	c, err := New(Options{Environment: "abc12345", PlatformToken: "p", APIToken: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if c.PlatformURL != "https://abc12345.apps.dynatrace.com" || c.ClassicURL != "https://abc12345.live.dynatrace.com" {
		t.Errorf("URLs = %q, %q", c.PlatformURL, c.ClassicURL)
	}
	c, err = New(Options{Environment: "abc12345", APIToken: "a"})
	if err != nil || c.PlatformURL != "" {
		t.Errorf("classic only: %v, platform URL %q", err, c.PlatformURL)
	}
	c, err = New(Options{Environment: "abc12345", APIToken: "a", ClassicHost: "managed.example.com/e/abc12345"})
	if err != nil || c.ClassicURL != "https://managed.example.com/e/abc12345" || len(c.ExtraHosts) != 1 || c.ExtraHosts[0] != "managed.example.com" {
		t.Errorf("managed: %v, %+v", err, c)
	}
	for _, o := range []Options{
		{Environment: "abc12345"},
		{Environment: "", PlatformToken: "p"},
		{Environment: "https://abc12345.apps.dynatrace.com", PlatformToken: "p"},
		{Environment: "abc12345.evil.example", PlatformToken: "p"},
		{Environment: "ABC12345", PlatformToken: "p"},
		{Environment: "abc12345/x", PlatformToken: "p"},
		{Environment: "abc12345", APIToken: "a", ClassicHost: "user:pw@managed.example.com"},
		{Environment: "abc12345", APIToken: "a", ClassicHost: "managed.example.com/?x=1"},
	} {
		if _, err := New(o); err == nil {
			t.Errorf("New(%+v): no error", o)
		}
	}
}

func TestAllowedHost(t *testing.T) {
	for host, want := range map[string]bool{
		"abc12345.apps.dynatrace.com":         true,
		"abc12345.live.dynatrace.com":         true,
		"ABC12345.Live.Dynatrace.com":         true,
		"api.dynatrace.com":                   true,
		"sso.dynatrace.com":                   true,
		"dynatrace.com":                       false,
		".apps.dynatrace.com":                 false,
		"evil.abc12345.apps.dynatrace.com":    false,
		"abc12345.apps.dynatrace.com.evil.io": false,
		"apps.dynatrace.com.evil.io":          false,
		"abc12345.apps.dynatrace.co":          false,
		"evildynatrace.com":                   false,
		"managed.example.com":                 false,
	} {
		if got := AllowedHost(host, nil); got != want {
			t.Errorf("AllowedHost(%q) = %v, want %v", host, got, want)
		}
	}
	if !AllowedHost("managed.example.com", []string{"Managed.example.com"}) {
		t.Error("a named host is refused")
	}
	if AllowedHost("other.example.com", []string{"managed.example.com", ""}) {
		t.Error("an unnamed host is allowed")
	}
}

// The guard refuses every method but GET, and POST anywhere but the query
// path, before anything is sent.
func TestGuardReadOnly(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		fmt.Fprint(w, `{}`)
	}))
	defer srv.Close()
	c := testClient(t, srv)
	hc := c.httpClient()
	for _, tc := range []struct {
		method, path string
		ok           bool
	}{
		{http.MethodGet, "/api/v2/metrics", true},
		{http.MethodPost, QueryExecutePath, true},
		{http.MethodPost, "/api/v2/settings/objects", false},
		{http.MethodPost, "/x" + QueryExecutePath, false},
		{http.MethodPost, QueryExecutePath + "/x", false},
		{http.MethodPost, "/platform/document/v1/documents", false},
		{http.MethodPut, "/api/v2/slo/1", false},
		{http.MethodPatch, "/platform/storage/management/v1/bucket-definitions/x", false},
		{http.MethodDelete, "/api/config/v1/dashboards/1", false},
		{http.MethodHead, "/api/v2/metrics", false},
	} {
		before := hits.Load()
		req, _ := http.NewRequest(tc.method, srv.URL+tc.path, nil)
		resp, err := hc.Do(req)
		if resp != nil {
			resp.Body.Close()
		}
		sent := hits.Load() != before
		if tc.ok && (err != nil || !sent) {
			t.Errorf("%s %s: refused: %v", tc.method, tc.path, err)
		}
		if !tc.ok && (!errors.Is(err, ErrRefused) || sent) {
			t.Errorf("%s %s: err = %v, sent = %v, want a refusal with nothing sent", tc.method, tc.path, err, sent)
		}
	}
}

// A host that is not Dynatrace's and was not named gets no request, and
// neither does plain http.
func TestGuardHost(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer srv.Close()
	c := testClient(t, srv)
	c.ExtraHosts = nil
	err := c.Get(context.Background(), Platform, "/platform/x", nil, nil)
	if !errors.Is(err, ErrRefused) || hits.Load() != 0 {
		t.Errorf("planted host: err = %v, hits = %d", err, hits.Load())
	}
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer plain.Close()
	u, _ := url.Parse(plain.URL)
	c = &Client{PlatformURL: plain.URL, PlatformToken: platformToken, ExtraHosts: []string{u.Host}}
	err = c.Get(context.Background(), Platform, "/platform/x", nil, nil)
	if !errors.Is(err, ErrRefused) || hits.Load() != 0 {
		t.Errorf("plain http: err = %v, hits = %d", err, hits.Load())
	}
}

// A redirect is not followed, so the token never reaches its target.
func TestNoRedirect(t *testing.T) {
	var leaked atomic.Bool
	other := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked.Store(true)
	}))
	defer other.Close()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/steal", http.StatusFound)
	}))
	defer srv.Close()
	c := testClient(t, srv)
	err := c.Get(context.Background(), Classic, "/api/v2/metrics", nil, nil)
	var h *HTTPError
	if !errors.As(err, &h) || h.Status != http.StatusFound {
		t.Errorf("err = %v, want HTTP 302", err)
	}
	if leaked.Load() {
		t.Error("the redirect was followed")
	}
}

// Each API gets its own token, in the Authorization header only.
func TestAuth(t *testing.T) {
	var got []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization"))
		if strings.Contains(r.URL.String(), "SECRETVALUE") {
			t.Errorf("token in the URL: %s", r.URL)
		}
		for k, v := range r.Header {
			if k != "Authorization" && strings.Contains(strings.Join(v, " "), "SECRETVALUE") {
				t.Errorf("token in header %s", k)
			}
		}
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), "SECRETVALUE") {
			t.Error("token in the body")
		}
		fmt.Fprint(w, `{"ok":true}`)
	}))
	defer srv.Close()
	c := testClient(t, srv)
	ctx := context.Background()
	var v struct{ OK bool }
	if err := c.Get(ctx, Platform, "/platform/storage/management/v1/bucket-definitions", url.Values{"a": {"b"}}, &v); err != nil || !v.OK {
		t.Fatalf("platform GET: %v", err)
	}
	if err := c.Get(ctx, Classic, "/api/v2/metrics", nil, &v); err != nil {
		t.Fatalf("classic GET: %v", err)
	}
	if err := c.PostQuery(ctx, []byte(`{"query":"timeseries avg(x)"}`), &v); err != nil {
		t.Fatalf("query POST: %v", err)
	}
	want := []string{
		"GET /platform/storage/management/v1/bucket-definitions Bearer " + platformToken,
		"GET /api/v2/metrics Api-Token " + apiToken,
		"POST " + QueryExecutePath + " Bearer " + platformToken,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("requests:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	c.PlatformToken = ""
	if err := c.Get(ctx, Platform, "/platform/x", nil, nil); err == nil {
		t.Error("a platform call with no platform token was sent")
	}
	c.APIToken = ""
	if err := c.Get(ctx, Classic, "/api/v2/metrics", nil, nil); err == nil {
		t.Error("a classic call with no API token was sent")
	}
}

// No error carries a token, even when the server echoes the request or
// the transport fails.
func TestErrorsNeverCarryTokens(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/echo":
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprintf(w, `{"error":{"code":403,"message":"token %s lacks scope"}}`, strings.TrimPrefix(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), "Api-Token "))
		case "/raw":
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, "upstream said: "+r.Header.Get("Authorization"))
		case "/bad":
			fmt.Fprint(w, `{"broken`)
		default:
			http.Error(w, "no such path for "+r.Header.Get("Authorization"), http.StatusNotFound)
		}
	}))
	c := testClient(t, srv)
	ctx := context.Background()
	var errs []error
	for _, api := range []API{Platform, Classic} {
		for _, p := range []string{"/echo", "/raw", "/bad"} {
			var v map[string]any
			errs = append(errs, c.Get(ctx, api, p, nil, &v))
		}
	}
	errs = append(errs, c.PostQuery(ctx, []byte(`{}`), nil))
	srv.Close()
	errs = append(errs, c.Get(ctx, Platform, "/down", nil, nil), c.Get(ctx, Classic, "/down", nil, nil))
	c.ExtraHosts = nil
	errs = append(errs, c.Get(ctx, Platform, "/refused", nil, nil))
	for i, err := range errs {
		if err == nil {
			t.Errorf("call %d: no error", i)
			continue
		}
		if s := err.Error(); strings.Contains(s, "SECRETVALUE") || strings.Contains(s, platformToken) || strings.Contains(s, apiToken) {
			t.Errorf("call %d: token in error: %s", i, s)
		}
	}
	if !Forbidden(errs[0]) || Forbidden(errs[1]) {
		t.Errorf("Forbidden: 403 = %v, 500 = %v", Forbidden(errs[0]), Forbidden(errs[1]))
	}
	var h *HTTPError
	if !errors.As(errs[0], &h) || h.Msg != "token [redacted] lacks scope" {
		t.Errorf("403 message = %v", errs[0])
	}
}

func TestPages(t *testing.T) {
	var queries []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.RawQuery)
		switch r.URL.Query().Get("nextPageKey") {
		case "":
			fmt.Fprint(w, `{"nextPageKey":"k2","metrics":[{"metricId":"a"}]}`)
		case "k2":
			fmt.Fprint(w, `{"nextPageKey":"k3","metrics":[{"metricId":"b"}]}`)
		case "k3":
			fmt.Fprint(w, `{"nextPageKey":null,"metrics":[{"metricId":"c"}]}`)
		}
	}))
	defer srv.Close()
	c := testClient(t, srv)
	var ids []string
	err := c.Pages(context.Background(), Classic, "/api/v2/metrics", url.Values{"pageSize": {"500"}, "fields": {"+billable"}}, func(page json.RawMessage) error {
		var p struct {
			Metrics []struct{ MetricID string } `json:"metrics"`
		}
		if err := json.Unmarshal(page, &p); err != nil {
			return err
		}
		for _, m := range p.Metrics {
			ids = append(ids, m.MetricID)
		}
		return nil
	})
	if err != nil || strings.Join(ids, ",") != "a,b,c" {
		t.Fatalf("ids = %v, err = %v", ids, err)
	}
	want := []string{"fields=%2Bbillable&pageSize=500", "nextPageKey=k2", "nextPageKey=k3"}
	if strings.Join(queries, " ") != strings.Join(want, " ") {
		t.Errorf("queries = %v, want %v", queries, want)
	}
}

// A failing page fails the read: nothing partial is returned as complete.
func TestPagesFailMidway(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("nextPageKey") == "" {
			fmt.Fprint(w, `{"nextPageKey":"k2"}`)
			return
		}
		http.Error(w, `{"error":{"code":403,"message":"nope"}}`, http.StatusForbidden)
	}))
	defer srv.Close()
	c := testClient(t, srv)
	pages := 0
	err := c.Pages(context.Background(), Classic, "/api/v2/metrics", nil, func(json.RawMessage) error { pages++; return nil })
	if !Forbidden(err) || pages != 1 {
		t.Errorf("err = %v, pages = %d", err, pages)
	}
	stop := errors.New("stop")
	err = c.Pages(context.Background(), Classic, "/api/v2/metrics", nil, func(json.RawMessage) error { return stop })
	if !errors.Is(err, stop) {
		t.Errorf("callback error not returned: %v", err)
	}
}

// A backend that never stops paging is cut off.
func TestPagesBounded(t *testing.T) {
	if testing.Short() {
		t.Skip("sends MaxPages requests")
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"nextPageKey":"again"}`)
	}))
	defer srv.Close()
	c := testClient(t, srv)
	err := c.Pages(context.Background(), Classic, "/api/v2/metrics", nil, func(json.RawMessage) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "more than") {
		t.Errorf("err = %v", err)
	}
}

// A tool that imports the client names itself, so Dynatrace's query
// events and the backend's own logs show which tool read, and tvt does
// not drop that tool's queries as its own.
func TestClientContext(t *testing.T) {
	type seen struct{ method, ctx, tags, agent string }
	var got []seen
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, seen{r.Method, r.Header.Get(ClientContextHeader), r.Header.Get(QueryTagsHeader), r.Header.Get("User-Agent")})
		io.WriteString(w, `{}`)
	}))
	defer srv.Close()
	send := func(c *Client) (get, post seen) {
		t.Helper()
		got = nil
		if err := c.Get(context.Background(), Platform, "/platform/x", nil, nil); err != nil {
			t.Fatal(err)
		}
		if err := c.PostQuery(context.Background(), []byte(`{}`), nil); err != nil {
			t.Fatal(err)
		}
		if len(got) != 2 || got[0].method != http.MethodGet || got[1].method != http.MethodPost {
			t.Fatalf("requests = %+v", got)
		}
		return got[0], got[1]
	}

	// The default is tvt, unchanged.
	get, post := send(testClient(t, srv))
	if post.ctx != "tvt" || get.ctx != "" {
		t.Errorf("default context: GET %q, POST %q, want none and tvt", get.ctx, post.ctx)
	}
	for _, s := range []seen{get, post} {
		if s.tags != "Source=tvt" || !strings.HasPrefix(s.agent, "tvt/") {
			t.Errorf("default %s: tags %q, agent %q", s.method, s.tags, s.agent)
		}
	}

	// Another tool's name replaces tvt in all three places.
	c := testClient(t, srv)
	c.ClientContext = "other-tool"
	get, post = send(c)
	if post.ctx != "other-tool" || get.ctx != "" {
		t.Errorf("other context: GET %q, POST %q, want none and other-tool", get.ctx, post.ctx)
	}
	for _, s := range []seen{get, post} {
		if s.tags != "Source=other-tool" || !strings.HasPrefix(s.agent, "other-tool/") {
			t.Errorf("other %s: tags %q, agent %q", s.method, s.tags, s.agent)
		}
	}

	// A value that could not come through New falls back to tvt: it never
	// reaches a header.
	for _, bad := range []string{"OTHER", "o t h", "other\r\nX-Evil: 1", "1other", strings.Repeat("a", 33), "other/1"} {
		c.ClientContext = bad
		get, post = send(c)
		if post.ctx != "tvt" || get.tags != "Source=tvt" || !strings.HasPrefix(post.agent, "tvt/") {
			t.Errorf("%q: context %q, tags %q, agent %q, want tvt's", bad, post.ctx, get.tags, post.agent)
		}
		if _, err := New(Options{Environment: "abc12345", PlatformToken: "p", ClientContext: bad}); err == nil {
			t.Errorf("New accepted client context %q", bad)
		}
	}
	nc, err := New(Options{Environment: "abc12345", PlatformToken: "p", ClientContext: "other-tool2"})
	if err != nil || nc.ClientContext != "other-tool2" {
		t.Errorf("New with a valid client context: %v, %+v", err, nc)
	}
}
