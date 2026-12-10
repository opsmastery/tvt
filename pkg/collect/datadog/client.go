// Package datadog reads monitors, dashboards and SLOs from the Datadog API,
// with the evidence of when each was last used (ADR 0014).
//
// Every call is a read-only GET to a documented v1 or v2 endpoint. The keys
// go only in the DD-API-KEY and DD-APPLICATION-KEY headers; they are never
// logged or included in errors. The site must be a Datadog domain, and no
// redirect is followed: Go forwards custom headers to a redirect target,
// so following one could send the keys to another host.
package datadog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/opsmastery/tvt/internal/httpx"
	"github.com/opsmastery/tvt/internal/telemetry"
)

// Client reads from one Datadog organization.
type Client struct {
	// BaseURL is the API root, https://api.<site>. Tests point it at a
	// local server.
	BaseURL string
	// APIKey and AppKey are an API key and an application key. The
	// application key needs monitors_read, dashboards_read and slos_read,
	// and events_read for monitor alert history.
	APIKey, AppKey string
	// HTTP is the client used for requests. Defaults to tvt's retrying
	// client with redirects refused.
	HTTP *http.Client
}

// siteDomains are the domains a Datadog site can be or end in.
var siteDomains = []string{"datadoghq.com", "datadoghq.eu", "ddog-gov.com"}

// New returns a client for site (empty means datadoghq.com).
func New(site, apiKey, appKey string) (*Client, error) {
	base, err := BaseURL(site)
	if err != nil {
		return nil, err
	}
	if apiKey == "" || appKey == "" {
		return nil, errors.New("datadog: an API key and an application key are required")
	}
	return &Client{BaseURL: base, APIKey: apiKey, AppKey: appKey}, nil
}

// BaseURL returns the API root for site, refusing anything that is not a
// Datadog domain: a typo or a planted value would otherwise get the keys.
func BaseURL(site string) (string, error) {
	site = strings.TrimSpace(site)
	if site == "" {
		site = "datadoghq.com"
	}
	for _, r := range site {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '.' && r != '-' {
			return "", fmt.Errorf("datadog: invalid site %q (lower-case host name, e.g. datadoghq.eu)", site)
		}
	}
	for _, d := range siteDomains {
		if site == d || strings.HasSuffix(site, "."+d) {
			return "https://api." + site, nil
		}
	}
	return "", fmt.Errorf("datadog: site %q is not a Datadog domain (%s)", site, strings.Join(siteDomains, ", "))
}

// NoRedirect refuses every redirect.
func NoRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

func (c *Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{CheckRedirect: NoRedirect, Transport: httpx.Retrying(telemetry.Transport(nil), httpx.DefaultTimeout)}
}

// HTTPError is a non-200 response.
type HTTPError struct {
	Path   string
	Status int
	Msg    string
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("datadog: %s: HTTP %d: %s", e.Path, e.Status, e.Msg)
}

// Forbidden reports a 401 or 403: the key lacks a scope, or the account
// lacks the feature.
func Forbidden(err error) bool {
	var h *HTTPError
	return errors.As(err, &h) && (h.Status == http.StatusForbidden || h.Status == http.StatusUnauthorized)
}

// getJSON GETs path with q and decodes the body into v.
func (c *Client) getJSON(ctx context.Context, path string, q url.Values, v any) error {
	req, err := httpx.NewRequest(ctx, c.BaseURL, path, q, "")
	if err != nil {
		return fmt.Errorf("datadog: %s: %w", path, err)
	}
	req.Header.Set("DD-API-KEY", c.APIKey)
	req.Header.Set("DD-APPLICATION-KEY", c.AppKey)
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return fmt.Errorf("datadog: %s: %w", path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg := httpx.ErrorBody(resp.Body)
		var e struct {
			Errors []string `json:"errors"`
		}
		if json.Unmarshal([]byte(msg), &e) == nil && len(e.Errors) > 0 {
			msg = strings.Join(e.Errors, "; ")
		}
		return &HTTPError{Path: path, Status: resp.StatusCode, Msg: msg}
	}
	if err := json.NewDecoder(httpx.Limit(resp.Body, httpx.MaxResponseBytes)).Decode(v); err != nil {
		return fmt.Errorf("datadog: %s: decode: %w", path, err)
	}
	return nil
}
