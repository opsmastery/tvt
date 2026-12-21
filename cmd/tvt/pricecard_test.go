package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/opsmastery/tvt/pkg/collect/dynatrace"
	"github.com/opsmastery/tvt/pkg/cost"
)

const (
	fakeAccountUUID   = "00000000-0000-4000-8000-000000000000"
	fakeOAuthClientID = "dt0s02.SAMPLE"
	fakeOAuthSecret   = "dt0s02.SAMPLE.NOTASECRETNOTASECRETNOTASECRET"
)

// fakeDynatraceAccount serves SSO and the rate card fixture
// (testdata/dynatrace/account) and records every request.
func fakeDynatraceAccount(t *testing.T, at string) *[]string {
	t.Helper()
	var hits []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits = append(hits, r.Method+" "+r.URL.Path)
		switch r.URL.Path {
		case "/sso/oauth2/token":
			io.WriteString(w, `{"access_token":"access-token-1"}`)
		case "/sub/v1/accounts/" + fakeAccountUUID + "/rate-cards":
			b, err := os.ReadFile("../../testdata/dynatrace/account/rate_cards.json")
			if err != nil {
				t.Fatal(err)
			}
			w.Write(b)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "not found", 404)
		}
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	oldNew, oldNow := newDynatraceAccount, pricecardNow
	newDynatraceAccount = func(uuid, id, secret string) (*dynatrace.Account, error) {
		a, err := dynatrace.NewAccount(uuid, id, secret)
		if err != nil {
			return nil, err
		}
		a.APIURL, a.TokenURL = srv.URL, srv.URL+"/sso/oauth2/token"
		a.ExtraHosts, a.Transport = []string{u.Host}, srv.Client().Transport
		return a, nil
	}
	now, err := time.Parse(time.RFC3339, at)
	if err != nil {
		t.Fatal(err)
	}
	pricecardNow = func() time.Time { return now }
	t.Cleanup(func() { newDynatraceAccount, pricecardNow = oldNew, oldNow })
	return &hits
}

func accountEnv(k string) string {
	return map[string]string{"DT_ACCOUNT_UUID": fakeAccountUUID, "DT_OAUTH_CLIENT_ID": fakeOAuthClientID, "DT_OAUTH_CLIENT_SECRET": fakeOAuthSecret}[k]
}

func TestPricecardImportDynatrace(t *testing.T) {
	hits := fakeDynatraceAccount(t, "2026-12-20T12:00:00Z")
	out := filepath.Join(t.TempDir(), "rates.yaml")
	var stdout bytes.Buffer
	if err := runPricecardImport(context.Background(), pricecardOptions{Source: "dynatrace", Out: out}, accountEnv, &stdout); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(*hits, ", "); got != "POST /sso/oauth2/token, GET /sub/v1/accounts/"+fakeAccountUUID+"/rate-cards" {
		t.Errorf("requests = %s, want one token request and one GET", got)
	}
	card, err := cost.Load(out)
	if err != nil {
		t.Fatalf("the imported card does not load: %v", err)
	}
	if card.Name != importedCardName || card.Currency != "USD" || card.Preset {
		t.Errorf("card = %q in %q, preset %v", card.Name, card.Currency, card.Preset)
	}
	if !strings.Contains(card.Source, "2026-12-19 to 2027-01-03") {
		t.Errorf("source = %q, want the rate card's period", card.Source)
	}
	caps := card.Dynatrace.Capabilities
	if len(caps) != 34 {
		t.Errorf("%d capabilities, want the fixture's 34", len(caps))
	}
	for k, want := range map[string]float64{"METRICS_INGEST": 0.0000015, "LOG_MANAGEMENT_INGEST": 0.2, "LOG_MANAGEMENT_RETAIN": 0.0007,
		"LOG_MANAGEMENT_ANALYZE": 0.0035, "FULLSTACK_MONITORING": 0.01, "INFRASTRUCTURE_MONITORING": 0.04, "METRICS_QUERY": 0} {
		if got, ok := caps[k]; !ok || got != want {
			t.Errorf("%s = %v (present %v), want %v", k, got, ok, want)
		}
	}
	if card.DataPointPrice() != 0.0000015 {
		t.Errorf("data point price = %v", card.DataPointPrice())
	}
	// The trial's rate card is the list price: it must agree with the
	// preset wherever the preset has a number.
	preset, err := cost.Load("dynatrace-dps")
	if err != nil {
		t.Fatal(err)
	}
	for k, want := range preset.Dynatrace.Capabilities {
		if caps[k] != want {
			t.Errorf("%s: imported %v, preset dynatrace-dps %v", k, caps[k], want)
		}
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{fakeAccountUUID, fakeOAuthClientID, fakeOAuthSecret, "access-token-1"} {
		if bytes.Contains(b, []byte(private)) || strings.Contains(stdout.String(), private) {
			t.Errorf("%q is in the card or the output", private)
		}
	}
	if !bytes.Contains(b, []byte("    METRICS_INGEST: 0.0000015  # Metrics - Ingest & Process: 150 Per 100,000,000 metric data points\n")) {
		t.Errorf("the card does not carry the contract's quote next to the price:\n%s", b)
	}
	if !strings.Contains(stdout.String(), "34 capabilities, 33 with a price, in USD") {
		t.Errorf("summary = %q", stdout.String())
	}

	// A second import writes the same bytes, and does not replace a file
	// unasked.
	if err := runPricecardImport(context.Background(), pricecardOptions{Source: "dynatrace", Out: out}, accountEnv, io.Discard); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Errorf("an existing card was replaced without --force: %v", err)
	}
	if err := runPricecardImport(context.Background(), pricecardOptions{Source: "dynatrace", Out: out, Force: true}, accountEnv, io.Discard); err != nil {
		t.Fatal(err)
	}
	again, _ := os.ReadFile(out)
	if !bytes.Equal(b, again) {
		t.Error("two imports of one rate card differ")
	}
}

func TestPricecardImportNoCardInForce(t *testing.T) {
	hits := fakeDynatraceAccount(t, "2027-03-01T00:00:00Z")
	out := filepath.Join(t.TempDir(), "rates.yaml")
	err := runPricecardImport(context.Background(), pricecardOptions{Source: "dynatrace", Out: out}, accountEnv, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "no rate card is in force on 2027-03-01") {
		t.Errorf("err = %v, want no card in force", err)
	}
	if _, statErr := os.Stat(out); statErr == nil {
		t.Error("a card was written from a rate card that is not in force")
	}
	if len(*hits) != 2 {
		t.Errorf("requests = %v", *hits)
	}
}

func TestPricecardImportFlags(t *testing.T) {
	for _, tc := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"pricecard"}, exitUsage, "usage: tvt pricecard import"},
		{[]string{"pricecard", "export"}, exitUsage, "usage: tvt pricecard import"},
		{[]string{"pricecard", "import"}, exitUsage, "--source must be dynatrace"},
		{[]string{"pricecard", "import", "--source", "datadog"}, exitUsage, "--source must be dynatrace"},
		{[]string{"pricecard", "import", "--source", "dynatrace", "extra"}, exitUsage, "usage: tvt pricecard import"},
		{[]string{"pricecard", "import", "-h"}, exitOK, "DT_OAUTH_CLIENT_SECRET"},
	} {
		var stdout, stderr bytes.Buffer
		if code := run(tc.args, &stdout, &stderr); code != tc.code || !strings.Contains(stderr.String(), tc.want) {
			t.Errorf("tvt %s: exit %d, stderr %q; want exit %d with %q", strings.Join(tc.args, " "), code, stderr.String(), tc.code, tc.want)
		}
	}
}

func TestPricecardImportNeedsCredentials(t *testing.T) {
	err := runPricecardImport(context.Background(), pricecardOptions{Source: "dynatrace", Out: filepath.Join(t.TempDir(), "r.yaml")},
		func(string) string { return "" }, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "DT_OAUTH_CLIENT_ID") {
		t.Errorf("err = %v, want the variables named", err)
	}
}
