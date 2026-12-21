package dynatrace

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	testAccount = "00000000-0000-4000-8000-000000000000"
	testSecret  = "dt0s02.SAMPLE.NOTASECRETNOTASECRETNOTASECRET"
)

// accountMock is SSO and the Account Management API in one server. It
// serves the scrubbed rate card fixture and records what it was sent.
type accountMock struct {
	t         *testing.T
	mu        sync.Mutex
	hits      []string
	tokens    int
	tokenCode int
	rateCards func(http.ResponseWriter)
}

func (m *accountMock) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	m.hits = append(m.hits, r.Method+" "+r.URL.Path)
	m.mu.Unlock()
	switch r.URL.Path {
	case "/sso/oauth2/token":
		m.mu.Lock()
		m.tokens++
		m.mu.Unlock()
		body, _ := io.ReadAll(r.Body)
		form, _ := url.ParseQuery(string(body))
		if r.Method != http.MethodPost || form.Get("grant_type") != "client_credentials" || form.Get("client_secret") != testSecret ||
			form.Get("scope") != AccountScopes || form.Get("resource") != "urn:dtaccount:"+testAccount {
			m.t.Errorf("token request = %s with grant %q, scope %q, resource %q", r.Method, form.Get("grant_type"), form.Get("scope"), form.Get("resource"))
		}
		if r.URL.RawQuery != "" || r.Header.Get("Authorization") != "" {
			m.t.Errorf("the client secret must travel in the body only")
		}
		if m.tokenCode != 0 {
			w.WriteHeader(m.tokenCode)
			io.WriteString(w, `{"error":"invalid_client","error_description":"bad secret `+testSecret+`"}`)
			return
		}
		io.WriteString(w, `{"access_token":"access-token-1","token_type":"Bearer","expires_in":300}`)
	case "/sub/v1/accounts/" + testAccount + "/rate-cards":
		if r.Header.Get("Authorization") != "Bearer access-token-1" {
			m.t.Errorf("rate cards were asked for without the access token")
		}
		if m.rateCards != nil {
			m.rateCards(w)
			return
		}
		b, err := os.ReadFile("../../../testdata/dynatrace/account/rate_cards.json")
		if err != nil {
			m.t.Fatal(err)
		}
		w.Write(b)
	default:
		m.t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		http.Error(w, "not found", 404)
	}
}

func newAccountMock(t *testing.T) (*accountMock, *Account) {
	t.Helper()
	m := &accountMock{t: t}
	srv := httptest.NewTLSServer(m)
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	a, err := NewAccount(testAccount, "dt0s02.SAMPLE", testSecret)
	if err != nil {
		t.Fatal(err)
	}
	a.APIURL, a.TokenURL = srv.URL, srv.URL+"/sso/oauth2/token"
	a.ExtraHosts, a.Transport = []string{u.Host}, srv.Client().Transport
	return m, a
}

func TestRateCards(t *testing.T) {
	m, a := newAccountMock(t)
	cards, err := a.RateCards(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(cards) != 1 {
		t.Fatalf("%d rate cards, want the fixture's one", len(cards))
	}
	rc := cards[0]
	if rc.Currency != "USD" || rc.Start.Format(time.RFC3339) != "2026-12-19T21:00:00Z" || rc.End.Format(time.RFC3339) != "2027-01-03T20:59:59Z" {
		t.Errorf("card = %s, %s to %s", rc.Currency, rc.Start, rc.End)
	}
	if len(rc.Capabilities) != 34 {
		t.Errorf("%d capabilities, want the fixture's 34", len(rc.Capabilities))
	}
	want := map[string]RateCapability{
		"METRICS_INGEST":        {Key: "METRICS_INGEST", Name: "Metrics - Ingest & Process", Price: 0.0000015, Quoted: "150 Per 100,000,000 metric data points"},
		"LOG_MANAGEMENT_INGEST": {Key: "LOG_MANAGEMENT_INGEST", Name: "Log Management & Analytics - Ingest & Process", Price: 0.2, Quoted: "2000 Per 10,000 gibibytes"},
		"METRICS_QUERY":         {Key: "METRICS_QUERY", Name: "Metrics - Query", Price: 0},
	}
	for i, c := range rc.Capabilities {
		if i > 0 && rc.Capabilities[i-1].Key >= c.Key {
			t.Errorf("capabilities are not sorted at %s", c.Key)
		}
		if w, ok := want[c.Key]; ok {
			if c != w {
				t.Errorf("%s = %+v, want %+v", c.Key, c, w)
			}
			delete(want, c.Key)
		}
	}
	if len(want) > 0 {
		t.Errorf("capabilities not found: %v", want)
	}
	// One token serves every read of a run.
	if _, err := a.RateCards(context.Background()); err != nil {
		t.Fatal(err)
	}
	if m.tokens != 1 {
		t.Errorf("%d token requests for two reads, want 1", m.tokens)
	}
	for _, h := range m.hits {
		if strings.HasPrefix(h, "POST ") && h != "POST /sso/oauth2/token" {
			t.Errorf("a write was sent: %s", h)
		}
	}
}

func TestAccountTokenRefusedNamesNoSecret(t *testing.T) {
	m, a := newAccountMock(t)
	m.tokenCode = 401
	_, err := a.RateCards(context.Background())
	if err == nil {
		t.Fatal("a refused OAuth client read rate cards")
	}
	msg := err.Error()
	if !strings.Contains(msg, "HTTP 401") || !strings.Contains(msg, "invalid_client") {
		t.Errorf("error = %q, want the status and the OAuth error", msg)
	}
	for _, secret := range []string{testSecret, testAccount, "dt0s02.SAMPLE"} {
		if strings.Contains(msg, secret) {
			t.Errorf("the error names %q: %s", secret, msg)
		}
	}
	if len(m.hits) != 1 {
		t.Errorf("requests after a refused token: %v", m.hits)
	}
}

func TestRateCardsRefuseAMissingPrice(t *testing.T) {
	m, a := newAccountMock(t)
	for name, body := range map[string]string{
		"no price":    `[{"startTime":"2026-01-01T00:00:00Z","endTime":"2026-12-31T00:00:00Z","currencyCode":"USD","capabilities":[{"key":"METRICS_INGEST","price":""}]}]`,
		"negative":    `[{"startTime":"2026-01-01T00:00:00Z","endTime":"2026-12-31T00:00:00Z","currencyCode":"USD","capabilities":[{"key":"METRICS_INGEST","price":"-1"}]}]`,
		"repeated":    `[{"startTime":"2026-01-01T00:00:00Z","endTime":"2026-12-31T00:00:00Z","currencyCode":"USD","capabilities":[{"key":"A","price":"1"},{"key":"A","price":"2"}]}]`,
		"no currency": `[{"startTime":"2026-01-01T00:00:00Z","endTime":"2026-12-31T00:00:00Z","capabilities":[]}]`,
		"bad date":    `[{"startTime":"yesterday","endTime":"2026-12-31T00:00:00Z","currencyCode":"USD","capabilities":[]}]`,
	} {
		m.rateCards = func(w http.ResponseWriter) { io.WriteString(w, body) }
		if cards, err := a.RateCards(context.Background()); err == nil {
			t.Errorf("%s: read as %+v, want an error", name, cards)
		}
	}
}

func TestCurrentRateCard(t *testing.T) {
	day := func(s string) time.Time {
		d, err := time.Parse("2006-01-02", s)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	cards := []RateCard{
		{Start: day("2025-01-01"), End: day("2025-12-31"), Currency: "USD"},
		{Start: day("2026-01-01"), End: day("2026-12-31"), Currency: "EUR"},
	}
	rc, err := CurrentRateCard(cards, day("2026-06-01"))
	if err != nil || rc.Currency != "EUR" {
		t.Errorf("card on 2026-06-01 = %+v, %v", rc, err)
	}
	if _, err := CurrentRateCard(cards, day("2027-02-01")); err == nil || !strings.Contains(err.Error(), "2025-01-01 to 2025-12-31; 2026-01-01 to 2026-12-31") {
		t.Errorf("no card in force: err = %v, want the periods named", err)
	}
	if _, err := CurrentRateCard(nil, day("2026-06-01")); err == nil {
		t.Error("an account with no rate card gave one")
	}
}

func TestNewAccount(t *testing.T) {
	for _, bad := range [][3]string{
		{"not-a-uuid", "id", "secret"},
		{"https://api.dynatrace.com/" + testAccount, "id", "secret"},
		{testAccount, "", "secret"},
		{testAccount, "id", ""},
	} {
		if _, err := NewAccount(bad[0], bad[1], bad[2]); err == nil {
			t.Errorf("NewAccount(%q, %q, ...) succeeded", bad[0], bad[1])
		}
	}
}

// The guard lets a POST reach the token URL and nothing else, and the
// environment client cannot POST there at all.
func TestGuardTokenURL(t *testing.T) {
	sent := 0
	next := roundTrip(func(*http.Request) (*http.Response, error) {
		sent++
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("{}"))}, nil
	})
	post := func(g *guard, u string) error {
		req, _ := http.NewRequest(http.MethodPost, u, strings.NewReader("x"))
		_, err := g.RoundTrip(req)
		return err
	}
	account := &guard{next: next, tokenURL: SSOTokenURL}
	if err := post(account, SSOTokenURL); err != nil {
		t.Errorf("the token request was refused: %v", err)
	}
	for _, u := range []string{
		SSOTokenURL + "?client_secret=x",
		"https://sso.dynatrace.com/sso/oauth2/revoke",
		"https://api.dynatrace.com/sub/v1/accounts/x/rate-cards",
		"https://abc12345.apps.dynatrace.com/platform/classic/environment-api/v2/settings/objects",
	} {
		if err := post(account, u); err == nil {
			t.Errorf("POST %s was let through", u)
		}
	}
	if err := post(&guard{next: next}, SSOTokenURL); err == nil {
		t.Error("the environment client could POST to SSO")
	}
	if sent != 1 {
		t.Errorf("%d requests left, want 1", sent)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
