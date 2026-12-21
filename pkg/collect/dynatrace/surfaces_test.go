package dynatrace

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/opsmastery/tvt/internal/httpx"
)

func TestUnreadSurfaces(t *testing.T) {
	_, c := newMock(t)
	gaps, skipped, err := c.UnreadSurfaces(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// As recorded on the trial tenant: workflows refused, no classic
	// metric event, and the classic reads no token of this kind can see.
	if len(gaps) != 2 || gaps[0].Source != SurfaceWorkflows || gaps[1].Source != SurfaceClassicReads {
		t.Fatalf("gaps = %+v", gaps)
	}
	if !strings.Contains(gaps[0].Reason, "skipped: the token may not list them (HTTP 403: Forbidden)") {
		t.Errorf("workflows gap = %q", gaps[0].Reason)
	}
	if want := []Skipped{{Source: SurfaceWorkflows, Reason: "skipped: the token may not list them (HTTP 403: Forbidden)"}}; !reflect.DeepEqual(skipped, want) {
		t.Errorf("skipped = %+v", skipped)
	}
}

func TestUnreadSurfacesOtherAnswers(t *testing.T) {
	sources := func(gaps []Gap) string {
		var s []string
		for _, g := range gaps {
			s = append(s, g.Source)
		}
		return strings.Join(s, ", ")
	}
	const events = `{"items":[{"objectId":"a"}],"totalCount":3,"pageSize":1}`
	for _, c := range []struct {
		name            string
		workflows       int
		events          string
		gaps            string
		skipped, failed bool
	}{
		{"workflows listed, not read", 200, "", "workflows, classic reads", false, false},
		{"no workflows API", 404, "", "classic reads", false, false},
		{"workflows unauthorized", 401, "", "workflows, classic reads", true, false},
		{"workflows down", 503, "", "", false, true},
		{"classic metric events", 404, events, "classic metric events, classic reads", false, false},
		{"metric events without a count", 404, `{"items":[]}`, "", false, true},
	} {
		m, cl := newMock(t)
		m.override[workflowsPath] = answer(c.workflows, `{"error":{"code":0,"message":"x"}}`)
		if c.events != "" {
			body := c.events
			m.override[settingsObjectsPath] = func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("schemaIds") != metricEventsSchema {
					t.Errorf("%s: unexpected settings read %s", c.name, r.URL.RawQuery)
				}
				answer(200, body)(w, r)
			}
		}
		gaps, skipped, err := cl.UnreadSurfaces(context.Background())
		if (err != nil) != c.failed {
			t.Errorf("%s: err = %v", c.name, err)
			continue
		}
		if got := sources(gaps); got != c.gaps || (len(skipped) > 0) != c.skipped {
			t.Errorf("%s: gaps %q, skipped %+v; want %q, skipped %v", c.name, got, skipped, c.gaps, c.skipped)
		}
	}
	m, cl := newMock(t)
	m.override[workflowsPath] = answer(404, `{}`)
	m.override[settingsObjectsPath] = answer(200, `{"items":[{"objectId":"a"}],"totalCount":3,"pageSize":1}`)
	gaps, _, err := cl.UnreadSurfaces(context.Background())
	if err != nil || !strings.Contains(gaps[0].Reason, "3 classic metric event(s) exist and tvt does not read them") {
		t.Errorf("metric events gap = %+v, %v", gaps, err)
	}
}

// The footprint counts what was sent, by API, and no write: the guard
// lets none through, and a refused request is not counted.
func TestFootprint(t *testing.T) {
	_, c := newMock(t)
	ctx := context.Background()
	if apis, writes := c.Footprint(); len(apis) != 0 || writes != 0 {
		t.Errorf("before any request: %+v, %d writes", apis, writes)
	}
	if _, _, err := c.BillingUsage(ctx, 30); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SLOs(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.AnomalyDetectors(ctx); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.UnreadSurfaces(ctx); err != nil {
		t.Fatal(err)
	}
	// A write is refused before it is sent, so it is not in the count.
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.PlatformURL+slosPath+"/x", nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp, err := c.httpClient().Do(req); err == nil {
		resp.Body.Close()
		t.Fatal("a DELETE was sent")
	}
	apis, writes := c.Footprint()
	want := []APIRequests{{APIGrailQuery, 1}, {APISLOs, 1}, {APISettings, 2}, {APIWorkflows, 1}}
	if !reflect.DeepEqual(apis, want) || writes != 0 {
		t.Errorf("footprint = %+v, %d writes; want %+v, 0", apis, writes, want)
	}
}

func TestAPIOf(t *testing.T) {
	for path, want := range map[string]string{
		QueryExecutePath: APIGrailQuery, QueryPollPath: APIGrailQuery, settingsObjectsPath: APISettings,
		slosPath: APISLOs, documentsPath + "/x/content": APIDocuments, workflowsPath: APIWorkflows, "/platform/else": APIOther,
	} {
		if got := apiOf(path); got != want {
			t.Errorf("%s is %q, want %q", path, got, want)
		}
	}
}

// A refusal tvt turns into a gap must not also be booked as a refused
// required request, which fails the scan at its end (httpx.Rejections).
// The other tests skip tvt's retrying transport, which does the booking,
// so this one sends through it: the first live scan with the workflows
// probe failed exactly there.
func TestRefusalsThatAreGapsDoNotFailTheScan(t *testing.T) {
	m, c := newMock(t)
	c.Transport = httpx.Retrying(c.Transport, time.Second)
	httpx.ResetFailures()
	t.Cleanup(httpx.ResetFailures)
	ctx := context.Background()
	if _, _, err := c.UnreadSurfaces(ctx); err != nil {
		t.Fatal(err)
	}
	if rej := httpx.Rejections(); len(rej) != 0 {
		t.Errorf("the refused workflows list was booked as a failed required request: %v", rej[0])
	}
	// A document whose content the token may not read is a gap too.
	m.override[documentsPath+"/00000000-0000-4000-8000-000000000003/content"] = answer(403, `{"error":{"code":403,"message":"Forbidden"}}`)
	_, gaps, err := c.Documents(ctx)
	if err != nil || len(gaps) != 1 {
		t.Fatalf("documents: %d gaps, %v", len(gaps), err)
	}
	if rej := httpx.Rejections(); len(rej) != 0 {
		t.Errorf("an unreadable document was booked as a failed required request: %v", rej[0])
	}
	// A required read that is refused still is.
	m.override[slosPath] = answer(403, `{"error":{"code":403,"message":"Forbidden"}}`)
	if _, err := c.SLOs(ctx); err == nil {
		t.Fatal("a refused SLO list was read")
	}
	if rej := httpx.Rejections(); len(rej) != 1 {
		t.Errorf("a refused required read booked %d rejections, want 1", len(rej))
	}
}
