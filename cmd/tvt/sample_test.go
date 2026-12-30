package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opsmastery/tvt/internal/testutil"
)

// The sample scan (S29 item 1): the usage graph database a release archive
// ships as sample/tvt.db, so the first report needs no backend. It is a scan
// of the recorded lab answers in testdata/lab at the fixed clock the other
// lab tests use. It is not kept in the repo: the release build writes it with
//
//	go test ./cmd/tvt -run '^TestSampleScan$' -sample-out sample/tvt.db
var sampleOut = flag.String("sample-out", "", "also write the sample scan to this path, relative to the repo root (the release build does)")

// sampleSignal is the signal the offline first run in docs/install.md asks
// tvt why about.
const sampleSignal = "shop_cart_operations_total"

// sampleDoc is where the offline first run is documented. The test holds
// the commands there to the ones it runs.
const sampleDoc = "docs/install.md"

// TestSampleScan builds the sample scan and runs the documented offline
// commands on it: tvt report and tvt why. It fails if the database names
// the machine that built it, because the file ships in a public archive.
func TestSampleScan(t *testing.T) {
	root, err := filepath.Abs(filepath.Join(testutil.Testdata, ".."))
	if err != nil {
		t.Fatal(err)
	}
	// Relative paths only: the scan records the files it read.
	t.Chdir(root)
	setNow(t)
	// The fixture servers read the snapshot by its absolute path. The scan
	// gets the same folder as a relative one.
	const dir = "testdata/lab"
	l := newLab(t, nil)
	tmp := t.TempDir()
	db := filepath.Join(tmp, "tvt.db")
	ctx := context.Background()

	var out bytes.Buffer
	o := labOptionsAt(dir, l, db)
	if err := runScan(ctx, o, env, &out); err != nil {
		t.Fatalf("scan: %v\n%s", err, out.String())
	}
	for _, f := range []string{db + "-wal", db + "-shm", db + "-journal"} {
		if _, err := os.Stat(f); err == nil {
			t.Errorf("%s is left beside the database: the sample must be one file", filepath.Base(f))
		}
	}
	raw, err := os.ReadFile(db)
	if err != nil {
		t.Fatal(err)
	}
	// The same commit must give the same file, so a release archive's
	// checksum can be reproduced: nothing in the scan may come from the
	// wall clock, a port or a temporary path.
	l2 := newLab(t, nil)
	db2 := filepath.Join(t.TempDir(), "tvt.db")
	if err := runScan(ctx, labOptionsAt(dir, l2, db2), env, &out); err != nil {
		t.Fatalf("second scan: %v\n%s", err, out.String())
	}
	if raw2, err := os.ReadFile(db2); err != nil || !bytes.Equal(raw, raw2) {
		t.Errorf("two scans of the same recorded answers wrote different databases (%v)", err)
	}
	home, _ := os.UserHomeDir()
	for what, s := range map[string]string{
		"the repo's path":            root,
		"the temporary folder":       tmp,
		"the system temp folder":     os.TempDir(),
		"the home folder":            home,
		"the Prometheus fixture URL": strings.TrimPrefix(l.prom.URL, "http://"),
		"the Grafana fixture URL":    strings.TrimPrefix(l.grafana.URL, "http://"),
		"the Loki fixture URL":       strings.TrimPrefix(l.loki.URL, "http://"),
		"the fixture token":          "test-grafana-token",
	} {
		if s != "" && bytes.Contains(raw, []byte(s)) {
			t.Errorf("the sample database holds %s (%q)", what, s)
		}
	}

	// tvt report --db sample/tvt.db
	jsonPath, htmlPath := filepath.Join(tmp, "report.json"), filepath.Join(tmp, "report.html")
	out.Reset()
	if err := runReport(ctx, reportOptions{DB: db, JSON: jsonPath, HTML: htmlPath, Top: 50}, &out); err != nil {
		t.Fatalf("report: %v\n%s", err, out.String())
	}
	t.Log(out.String())
	if strings.Contains(out.String(), "note: scan") {
		t.Errorf("report warns that the sample scan is old:\n%s", out.String())
	}
	var rep struct {
		Recommendations []json.RawMessage `json:"recommendations"`
	}
	b, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &rep); err != nil {
		t.Fatalf("report.json: %v", err)
	}
	if len(rep.Recommendations) == 0 {
		t.Errorf("the report of the sample scan recommends nothing")
	}
	if h, err := os.ReadFile(htmlPath); err != nil || !bytes.Contains(h, []byte("<html")) {
		t.Errorf("report.html is missing or not HTML (%v)", err)
	}

	// tvt why --db sample/tvt.db <signal>
	out.Reset()
	if err := runWhy(ctx, whyOptions{DB: db, Signal: sampleSignal}, &out); err != nil {
		t.Fatalf("why %s: %v\n%s", sampleSignal, err, out.String())
	}
	t.Log(out.String())
	if !strings.Contains(out.String(), sampleSignal) {
		t.Errorf("why does not name %s:\n%s", sampleSignal, out.String())
	}

	doc, err := os.ReadFile(sampleDoc)
	if err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{
		"tvt report --db sample/tvt.db",
		"tvt why --db sample/tvt.db " + sampleSignal,
	} {
		if !bytes.Contains(doc, []byte(cmd)) {
			t.Errorf("%s does not show %q: the offline first run and this test must run the same commands", sampleDoc, cmd)
		}
	}

	// tvt -h and the "no such database" errors point at the sample.
	if !strings.Contains(usageText, "tvt report --db sample/tvt.db") {
		t.Errorf("tvt -h does not show the sample scan command")
	}
	for name, run := range map[string]func() error{
		"report": func() error { return runReport(ctx, reportOptions{DB: filepath.Join(tmp, "none.db")}, &out) },
		"why": func() error {
			return runWhy(ctx, whyOptions{DB: filepath.Join(tmp, "none.db"), Signal: sampleSignal}, &out)
		},
	} {
		if err := run(); err == nil || !strings.Contains(err.Error(), "--db sample/tvt.db") {
			t.Errorf("%s on a missing database does not point at the sample scan: %v", name, err)
		}
	}

	if *sampleOut == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(*sampleOut), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(*sampleOut, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("sample scan written to %s (%d bytes)", *sampleOut, len(raw))
}
