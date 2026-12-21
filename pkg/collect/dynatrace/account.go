package dynatrace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/opsmastery/tvt/internal/httpx"
	"github.com/opsmastery/tvt/internal/telemetry"
)

// The Account Management API and the SSO endpoint that issues its tokens.
const (
	AccountAPIURL = "https://api.dynatrace.com"
	SSOTokenURL   = "https://sso.dynatrace.com/sso/oauth2/token"
)

// AccountScopes are the OAuth scopes the account reads need. Both read.
const AccountScopes = "account-uac-read account-env-read"

// Account reads one Dynatrace account's subscription data with an OAuth
// client (the client credentials flow). The access token is held in
// memory only: it is never written, logged or returned.
type Account struct {
	// UUID is the account, ClientID and ClientSecret the OAuth client an
	// account admin created.
	UUID, ClientID, ClientSecret string
	// APIURL and TokenURL default to Dynatrace's. Tests set them.
	APIURL, TokenURL string
	// ExtraHosts and Transport are as on Client. Tests set them.
	ExtraHosts []string
	Transport  http.RoundTripper

	token string
}

var uuidRE = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// NewAccount returns a reader for one account.
func NewAccount(uuid, clientID, clientSecret string) (*Account, error) {
	uuid = strings.ToLower(strings.TrimSpace(uuid))
	if !uuidRE.MatchString(uuid) {
		return nil, errors.New("dynatrace: the account UUID is not a UUID (Account Management shows it in the URL)")
	}
	if clientID == "" || clientSecret == "" {
		return nil, errors.New("dynatrace: an OAuth client ID and secret are required")
	}
	return &Account{UUID: uuid, ClientID: clientID, ClientSecret: clientSecret, APIURL: AccountAPIURL, TokenURL: SSOTokenURL}, nil
}

func (a *Account) redact(s string) string {
	for _, t := range []string{a.ClientSecret, a.token, a.ClientID, a.UUID} {
		if t != "" {
			s = strings.ReplaceAll(s, t, "[redacted]")
		}
	}
	return s
}

func (a *Account) httpClient() *http.Client {
	next := a.Transport
	if next == nil {
		next = httpx.Retrying(telemetry.Transport(nil), httpx.DefaultTimeout)
	}
	return &http.Client{CheckRedirect: NoRedirect, Transport: &guard{next: next, extra: a.ExtraHosts, tokenURL: a.TokenURL}}
}

// authorize asks SSO for an access token. It is the one request that
// carries the client secret, in the body of a POST to the token URL.
func (a *Account) authorize(ctx context.Context) error {
	if a.token != "" {
		return nil
	}
	form := url.Values{
		"grant_type":    {"client_credentials"},
		"client_id":     {a.ClientID},
		"client_secret": {a.ClientSecret},
		"scope":         {AccountScopes},
		"resource":      {"urn:dtaccount:" + a.UUID},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return errors.New("dynatrace: account: invalid token URL")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := a.httpClient().Do(req)
	if err != nil {
		return fmt.Errorf("dynatrace: account: token request: %s", a.redact(unwrapURL(err).Error()))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("dynatrace: account: the OAuth client was refused a token (HTTP %d): check the client ID, its secret and that it holds %s: %s",
			resp.StatusCode, AccountScopes, a.redact(oauthError(httpx.ErrorBody(resp.Body))))
	}
	var t struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(httpx.Limit(resp.Body, httpx.MaxResponseBytes)).Decode(&t); err != nil || t.AccessToken == "" {
		return errors.New("dynatrace: account: the token answer holds no access token")
	}
	a.token = t.AccessToken
	return nil
}

// oauthError keeps the error name and description of an OAuth error body
// and nothing else of it.
func oauthError(body string) string {
	var e struct {
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	if json.Unmarshal([]byte(body), &e) == nil && e.Error != "" {
		return strings.TrimSpace(e.Error + " " + e.Description)
	}
	return "no error detail"
}

// get GETs an account path and decodes the body into v.
func (a *Account) get(ctx context.Context, path string, q url.Values, v any) error {
	if err := a.authorize(ctx); err != nil {
		return err
	}
	req, err := httpx.NewRequest(ctx, a.APIURL, path, q, "")
	if err != nil {
		return fmt.Errorf("dynatrace: account: %s", a.redact(err.Error()))
	}
	req.Header.Set("Authorization", "Bearer "+a.token)
	shown := a.redact(path)
	resp, err := a.httpClient().Do(req)
	if err != nil {
		return fmt.Errorf("dynatrace: account %s: %s", shown, a.redact(unwrapURL(err).Error()))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("dynatrace: account %s: HTTP %d: %s", shown, resp.StatusCode, a.redact(errorMessage(httpx.ErrorBody(resp.Body))))
	}
	if err := json.NewDecoder(httpx.Limit(resp.Body, httpx.MaxResponseBytes)).Decode(v); err != nil {
		return fmt.Errorf("dynatrace: account %s: decode: %w", shown, err)
	}
	return nil
}

// RateCard is one period of an account's negotiated prices.
type RateCard struct {
	Start, End   time.Time
	Currency     string
	Capabilities []RateCapability
}

// RateCapability is the price of one unit of a capability.
type RateCapability struct {
	// Key is the capability as the API keys it, METRICS_INGEST. Name is
	// its name on the bill.
	Key, Name string
	// Price is the price of one unit: one data point, one GiB, one
	// GiB-day, one host-hour.
	Price float64
	// Quoted is the price as the contract quotes it, "150 Per
	// 100,000,000 metric data points". Empty when the API gives none.
	Quoted string
}

// RateCards reads the account's rate cards, oldest first, each with its
// capabilities sorted by key. A capability with no price is an error: a
// card that silently lacked one would price that capability at nothing.
func (a *Account) RateCards(ctx context.Context) ([]RateCard, error) {
	var raw []struct {
		StartTime    string `json:"startTime"`
		EndTime      string `json:"endTime"`
		CurrencyCode string `json:"currencyCode"`
		Capabilities []struct {
			Key                 string `json:"key"`
			Name                string `json:"name"`
			Price               string `json:"price"`
			QuotedPrice         string `json:"quotedPrice"`
			QuotedUnitOfMeasure string `json:"quotedUnitOfMeasure"`
		} `json:"capabilities"`
	}
	if err := a.get(ctx, "/sub/v1/accounts/"+a.UUID+"/rate-cards", nil, &raw); err != nil {
		return nil, err
	}
	out := make([]RateCard, 0, len(raw))
	for i, r := range raw {
		c := RateCard{Currency: r.CurrencyCode}
		var err error
		if c.Start, err = time.Parse(time.RFC3339, r.StartTime); err != nil {
			return nil, fmt.Errorf("dynatrace: rate card %d: startTime: %w", i, err)
		}
		if c.End, err = time.Parse(time.RFC3339, r.EndTime); err != nil {
			return nil, fmt.Errorf("dynatrace: rate card %d: endTime: %w", i, err)
		}
		if c.Currency == "" {
			return nil, fmt.Errorf("dynatrace: rate card %d has no currency", i)
		}
		seen := map[string]bool{}
		for _, k := range r.Capabilities {
			if k.Key == "" || seen[k.Key] {
				return nil, fmt.Errorf("dynatrace: rate card %d: capability key %q is empty or repeated", i, k.Key)
			}
			seen[k.Key] = true
			p, err := strconv.ParseFloat(k.Price, 64)
			if err != nil || p < 0 {
				return nil, fmt.Errorf("dynatrace: rate card %d: %s: price %q is not a price", i, k.Key, k.Price)
			}
			rc := RateCapability{Key: k.Key, Name: k.Name, Price: p}
			if k.QuotedPrice != "" {
				rc.Quoted = strings.TrimSpace(k.QuotedPrice + " " + k.QuotedUnitOfMeasure)
			}
			c.Capabilities = append(c.Capabilities, rc)
		}
		sort.Slice(c.Capabilities, func(x, y int) bool { return c.Capabilities[x].Key < c.Capabilities[y].Key })
		out = append(out, c)
	}
	sort.SliceStable(out, func(x, y int) bool { return out[x].Start.Before(out[y].Start) })
	return out, nil
}

// CurrentRateCard picks the card in force at at: the one whose period
// holds it. With none, it is an error naming the periods: a price from
// another period is not the customer's price.
func CurrentRateCard(cards []RateCard, at time.Time) (RateCard, error) {
	var periods []string
	for i := len(cards) - 1; i >= 0; i-- {
		c := cards[i]
		if !at.Before(c.Start) && !at.After(c.End) {
			return c, nil
		}
		periods = append(periods, c.Start.Format("2006-01-02")+" to "+c.End.Format("2006-01-02"))
	}
	if len(cards) == 0 {
		return RateCard{}, errors.New("dynatrace: the account has no rate card")
	}
	sort.Strings(periods)
	return RateCard{}, fmt.Errorf("dynatrace: no rate card is in force on %s (the account has: %s)", at.Format("2006-01-02"), strings.Join(periods, "; "))
}
