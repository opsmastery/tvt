// Package dynatrace is tvt's read-only client for the Dynatrace APIs.
//
// It talks to three API families: the platform (Grail) API on
// <env>.apps.dynatrace.com with a platform token, the classic Environment
// and Config APIs on <env>.live.dynatrace.com with an Api-Token, and, for
// a Managed cluster or an ActiveGate, a host the user names.
//
// The client cannot write. Every request passes a guard that allows GET,
// and POST only to the Grail query path, which reads. Requests go only to
// Dynatrace hosts or a host the user named, and no redirect is followed:
// Go forwards custom headers to a redirect target, so following one could
// send a token to another host. Tokens go only in the Authorization
// header and are cut out of every error.
package dynatrace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/opsmastery/tvt/internal/httpx"
	"github.com/opsmastery/tvt/internal/telemetry"
	"github.com/opsmastery/tvt/internal/version"
)

// QueryExecutePath is the only path the client may POST to: it starts a
// DQL query, which reads.
const QueryExecutePath = "/platform/storage/query/v1/query:execute"

// ClientContextHeader marks a DQL query with who sent it. Dynatrace
// records the value in the query event's client.client_context field
// (ADR 0015), which is how tvt finds its own queries and drops them.
// ClientContext is tvt's own value, and the default. Another tool that
// imports this client names itself in Options.ClientContext, so its
// queries are not taken for tvt's.
const (
	ClientContextHeader = "dt-client-context"
	ClientContext       = "tvt"
)

// QueryTagsHeader carries the same name on every request, as
// "Source=<name>", next to the User-Agent "<name>/<version>".
const QueryTagsHeader = "X-Query-Tags"

// MaxPages bounds a paged read, so a backend that keeps returning a next
// page key cannot hold a scan forever.
const MaxPages = 10000

// API is one of the API families a request goes to.
type API int

const (
	// Platform is <env>.apps.dynatrace.com, authorized with a platform
	// token as a bearer token.
	Platform API = iota
	// Classic is <env>.live.dynatrace.com (or a named Managed or
	// ActiveGate host), authorized with "Api-Token <token>".
	Classic
)

func (a API) String() string {
	if a == Classic {
		return "classic"
	}
	return "platform"
}

// Client reads from one Dynatrace environment.
type Client struct {
	// PlatformURL and ClassicURL are the API roots. Either may be empty
	// when its token is: a call to that API then fails.
	PlatformURL, ClassicURL string
	// PlatformToken is a platform token (dt0s16). APIToken is a classic
	// access token (dt0c01).
	PlatformToken, APIToken string
	// ExtraHosts are hosts outside the Dynatrace domains the user named
	// in tvt.yaml: a Managed cluster or an ActiveGate.
	ExtraHosts []string
	// ClientContext names the tool sending the requests, for a tool other
	// than tvt that imports this client. It replaces tvt in the
	// dt-client-context header, the X-Query-Tags header and the
	// User-Agent. Empty means tvt.
	ClientContext string
	// Transport sends the requests the guard lets through. Defaults to
	// tvt's retrying transport. Tests set it.
	Transport http.RoundTripper

	// sent counts the requests the guard let through, by API.
	sent sentCounts
}

// Options is what New builds a client from.
type Options struct {
	// Environment is the environment ID, the abc12345 in
	// abc12345.apps.dynatrace.com.
	Environment string
	// PlatformToken and APIToken: at least one is required.
	PlatformToken, APIToken string
	// ClassicHost replaces <env>.live.dynatrace.com for a Managed cluster
	// or an ActiveGate, as "host" or "host/e/<env>". It becomes an allowed
	// host.
	ClassicHost string
	// ClientContext names the tool sending the requests when it is not
	// tvt: lower-case letters, digits and hyphens, at most 32, starting
	// with a letter. Empty means tvt.
	ClientContext string
}

// New returns a client for one environment.
func New(o Options) (*Client, error) {
	env := strings.TrimSpace(o.Environment)
	if err := checkEnvironment(env); err != nil {
		return nil, err
	}
	if o.PlatformToken == "" && o.APIToken == "" {
		return nil, errors.New("dynatrace: a platform token or an API token is required")
	}
	if o.ClientContext != "" && !validClientContext(o.ClientContext) {
		return nil, fmt.Errorf("dynatrace: invalid client context %q (lower-case letters, digits and hyphens, at most 32, starting with a letter)", o.ClientContext)
	}
	c := &Client{PlatformToken: o.PlatformToken, APIToken: o.APIToken, ClientContext: o.ClientContext}
	if o.PlatformToken != "" {
		c.PlatformURL = "https://" + env + ".apps.dynatrace.com"
	}
	if o.APIToken != "" {
		c.ClassicURL = "https://" + env + ".live.dynatrace.com"
	}
	if h := strings.TrimSpace(o.ClassicHost); h != "" {
		u, err := url.Parse("https://" + strings.TrimPrefix(h, "https://"))
		if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return nil, fmt.Errorf("dynatrace: invalid classic host %q (host or host/e/<environment>)", h)
		}
		c.ClassicURL = strings.TrimRight(u.String(), "/")
		c.ExtraHosts = []string{u.Host}
	}
	return c, nil
}

// validClientContext reports whether s can name a tool in a header: a
// short lower-case word, so it cannot carry a second header or a space.
func validClientContext(s string) bool {
	if len(s) == 0 || len(s) > 32 || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

// clientContext is the name requests carry: the caller's when it set a
// valid one, tvt's otherwise. A Client built without New is checked here.
func (c *Client) clientContext() string {
	if validClientContext(c.ClientContext) {
		return c.ClientContext
	}
	return ClientContext
}

// checkEnvironment refuses anything that is not a bare environment ID: a
// URL, a typo with a dot or a planted host would otherwise get the token.
func checkEnvironment(env string) error {
	if len(env) < 3 || len(env) > 63 {
		return fmt.Errorf("dynatrace: invalid environment %q (the ID only, e.g. abc12345)", env)
	}
	for _, r := range env {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') {
			return fmt.Errorf("dynatrace: invalid environment %q (lower-case letters and digits only, e.g. abc12345)", env)
		}
	}
	return nil
}

// dynatraceSuffixes are the domains an environment's APIs live under.
var dynatraceSuffixes = []string{".apps.dynatrace.com", ".live.dynatrace.com"}

// dynatraceHosts are the account-level hosts: the Account Management API
// and the SSO token endpoint.
var dynatraceHosts = []string{"api.dynatrace.com", "sso.dynatrace.com"}

// AllowedHost reports whether a request may go to host: a Dynatrace
// domain, or one of extra.
func AllowedHost(host string, extra []string) bool {
	host = strings.ToLower(host)
	for _, h := range dynatraceHosts {
		if host == h {
			return true
		}
	}
	for _, s := range dynatraceSuffixes {
		if strings.HasSuffix(host, s) && len(host) > len(s) && !strings.Contains(strings.TrimSuffix(host, s), ".") {
			return true
		}
	}
	for _, h := range extra {
		if h != "" && host == strings.ToLower(h) {
			return true
		}
	}
	return false
}

// ErrRefused is wrapped by every error the guard returns.
var ErrRefused = errors.New("request refused")

// guard is the last check before a request leaves: https only, an allowed
// host, and a method that reads. It sits outside the retrying transport,
// so nothing in the client can get past it.
type guard struct {
	next  http.RoundTripper
	extra []string
	// tokenURL, when set, is the OAuth token endpoint the account reader
	// may POST its client credentials to. Nothing else may be POSTed
	// there, and the environment client leaves it empty.
	tokenURL string
	// count, when set, is told of every request let through.
	count func(req *http.Request)
}

func (g *guard) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme != "https" {
		return nil, fmt.Errorf("dynatrace: %w: %s is not https", ErrRefused, req.URL.Host)
	}
	if !AllowedHost(req.URL.Host, g.extra) {
		return nil, fmt.Errorf("dynatrace: %w: %s is not a Dynatrace host or a host named in tvt.yaml", ErrRefused, req.URL.Host)
	}
	switch {
	case req.Method == http.MethodGet:
	case req.Method == http.MethodPost && req.URL.Path == QueryExecutePath:
	case req.Method == http.MethodPost && g.tokenURL != "" && req.URL.RawQuery == "" && req.URL.String() == g.tokenURL:
	default:
		return nil, fmt.Errorf("dynatrace: %w: %s %s: the client only reads", ErrRefused, req.Method, req.URL.Path)
	}
	if g.count != nil {
		g.count(req)
	}
	return g.next.RoundTrip(req)
}

// NoRedirect refuses every redirect.
func NoRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

func (c *Client) httpClient() *http.Client {
	next := c.Transport
	if next == nil {
		next = httpx.Retrying(telemetry.Transport(nil), httpx.DefaultTimeout)
	}
	return &http.Client{CheckRedirect: NoRedirect, Transport: &guard{next: next, extra: c.ExtraHosts, count: c.sent.add}}
}

// HTTPError is a response that is not a 200.
type HTTPError struct {
	API    API
	Path   string
	Status int
	Msg    string
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("dynatrace: %s %s: HTTP %d: %s", e.API, e.Path, e.Status, e.Msg)
}

// Forbidden reports a 401 or 403: the token lacks a scope, or the
// environment lacks the feature.
func Forbidden(err error) bool {
	var h *HTTPError
	return errors.As(err, &h) && (h.Status == http.StatusForbidden || h.Status == http.StatusUnauthorized)
}

// redact cuts both tokens out of s. A server that echoes a request, or a
// transport error that quotes one, must not put a token in an error.
func (c *Client) redact(s string) string {
	for _, t := range []string{c.PlatformToken, c.APIToken} {
		if t != "" {
			s = strings.ReplaceAll(s, t, "[redacted]")
		}
	}
	return s
}

func (c *Client) base(api API) (string, string, error) {
	switch api {
	case Platform:
		if c.PlatformURL == "" || c.PlatformToken == "" {
			return "", "", errors.New("dynatrace: no platform token is set")
		}
		return c.PlatformURL, "Bearer " + c.PlatformToken, nil
	case Classic:
		if c.ClassicURL == "" || c.APIToken == "" {
			return "", "", errors.New("dynatrace: no API token is set")
		}
		return c.ClassicURL, "Api-Token " + c.APIToken, nil
	}
	return "", "", fmt.Errorf("dynatrace: unknown API %d", api)
}

// do sends one request and decodes a 200 body into v.
func (c *Client) do(ctx context.Context, api API, method, path string, q url.Values, body []byte, v any) error {
	base, auth, err := c.base(api)
	if err != nil {
		return err
	}
	req, err := httpx.NewRequest(ctx, base, path, q, "")
	if err != nil {
		return fmt.Errorf("dynatrace: %s %s: %w", api, path, err)
	}
	if method == http.MethodPost {
		post, err := http.NewRequestWithContext(ctx, http.MethodPost, req.URL.String(), bytes.NewReader(body))
		if err != nil {
			return fmt.Errorf("dynatrace: %s %s: %w", api, path, err)
		}
		post.Header = req.Header
		post.Header.Set("Content-Type", "application/json")
		post.Header.Set(ClientContextHeader, c.clientContext())
		req = post
	}
	if name := c.clientContext(); name != ClientContext {
		req.Header.Set("User-Agent", name+"/"+version.Version)
		req.Header.Set(QueryTagsHeader, "Source="+name)
	}
	req.Header.Set("Authorization", auth)
	resp, err := c.httpClient().Do(req)
	if err != nil {
		err = unwrapURL(err)
		if msg := err.Error(); c.redact(msg) != msg {
			err = errors.New(c.redact(msg))
		}
		return fmt.Errorf("dynatrace: %s %s: %w", api, path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return &HTTPError{API: api, Path: path, Status: resp.StatusCode, Msg: c.redact(errorMessage(httpx.ErrorBody(resp.Body)))}
	}
	if v == nil {
		return nil
	}
	if err := json.NewDecoder(httpx.Limit(resp.Body, httpx.MaxResponseBytes)).Decode(v); err != nil {
		return fmt.Errorf("dynatrace: %s %s: decode: %w", api, path, err)
	}
	return nil
}

// unwrapURL drops the *url.Error wrapper, which repeats the full URL.
func unwrapURL(err error) error {
	var u *url.Error
	if errors.As(err, &u) {
		return u.Err
	}
	return err
}

// errorMessage pulls the message out of Dynatrace's error envelope,
// {"error":{"code":403,"message":"..."}}, and returns body unchanged when
// it is something else.
func errorMessage(body string) string {
	var e struct {
		Error struct {
			Message string `json:"message"`
			Details struct {
				ErrorMessage string `json:"errorMessage"`
			} `json:"details"`
		} `json:"error"`
	}
	if json.Unmarshal([]byte(body), &e) == nil && e.Error.Message != "" {
		// Grail puts a code in message and the sentence in details.
		if d := e.Error.Details.ErrorMessage; d != "" && d != e.Error.Message {
			return e.Error.Message + ": " + d
		}
		return e.Error.Message
	}
	return body
}

// Get GETs path on api with q and decodes the body into v.
func (c *Client) Get(ctx context.Context, api API, path string, q url.Values, v any) error {
	return c.do(ctx, api, http.MethodGet, path, q, nil, v)
}

// PostQuery POSTs a DQL request body to the Grail query path and decodes
// the answer into v. It is the client's only POST.
func (c *Client) PostQuery(ctx context.Context, body []byte, v any) error {
	return c.do(ctx, Platform, http.MethodPost, QueryExecutePath, nil, body, v)
}

// Pages reads every page of a classic list endpoint that pages with
// nextPageKey, calling each with one page's body. The first request
// carries q. Later ones carry only nextPageKey: the Environment API
// rejects other parameters next to it.
func (c *Client) Pages(ctx context.Context, api API, path string, q url.Values, each func(page json.RawMessage) error) error {
	for n := 0; ; n++ {
		if n >= MaxPages {
			return fmt.Errorf("dynatrace: %s %s: more than %d pages", api, path, MaxPages)
		}
		var raw json.RawMessage
		if err := c.Get(ctx, api, path, q, &raw); err != nil {
			return err
		}
		if err := each(raw); err != nil {
			return err
		}
		var next struct {
			NextPageKey string `json:"nextPageKey"`
		}
		if err := json.Unmarshal(raw, &next); err != nil {
			return fmt.Errorf("dynatrace: %s %s: decode: %w", api, path, err)
		}
		if next.NextPageKey == "" {
			return nil
		}
		q = url.Values{"nextPageKey": {next.NextPageKey}}
	}
}
