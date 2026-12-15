package store

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/opsmastery/tvt/pkg/graph"
)

// testdata/schema/vN.sql is graph.Schema as it first shipped at version N,
// frozen. A database built from any of them and upgraded by Open must have
// exactly the columns of a fresh database: that catches a column added to
// schema.sql (or to an existing upgrade step) without a new version, which
// databases already past that version would never get.
//
// When you bump SchemaVersion, copy schema.sql to testdata/schema/vN.sql and
// never edit it again.

func TestCurrentSchemaIsFrozen(t *testing.T) {
	b, err := os.ReadFile(fmt.Sprintf("testdata/schema/v%d.sql", SchemaVersion))
	if err != nil {
		t.Fatalf("no frozen schema for version %d (copy pkg/graph/schema.sql there when you bump SchemaVersion): %v", SchemaVersion, err)
	}
	if string(b) != graph.Schema {
		t.Fatalf("pkg/graph/schema.sql differs from testdata/schema/v%d.sql: a schema change needs a new SchemaVersion, an upgrade step and a new frozen file", SchemaVersion)
	}
}

func TestUpgradeFromEveryShippedSchema(t *testing.T) {
	fresh, _ := open(t)
	want := columns(t, fresh.db)
	for v := 1; v < SchemaVersion; v++ {
		t.Run("v"+strconv.Itoa(v), func(t *testing.T) {
			b, err := os.ReadFile(fmt.Sprintf("testdata/schema/v%d.sql", v))
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "old.db")
			db, err := sql.Open("sqlite", path)
			must(t, err)
			_, err = db.Exec(string(b))
			must(t, err)
			_, err = db.Exec(`INSERT INTO meta (key, value) VALUES ('schema_version', ?)`, strconv.Itoa(v))
			must(t, err)
			must(t, db.Close())

			s, err := Open(ctx, path)
			if err != nil {
				t.Fatalf("open version %d database: %v", v, err)
			}
			defer s.Close()
			got := columns(t, s.db)
			if !reflect.DeepEqual(got, want) {
				for table, cols := range want {
					if !reflect.DeepEqual(got[table], cols) {
						t.Errorf("%s columns after upgrade from v%d:\n got %v\nwant %v", table, v, got[table], cols)
					}
				}
			}
		})
	}
}

// columns maps each table to its column names, sorted (ALTER TABLE appends,
// so an upgraded table's order differs from a fresh one's).
func columns(t *testing.T, db *sql.DB) map[string][]string {
	t.Helper()
	rows, err := db.Query(`SELECT m.name, p.name FROM sqlite_schema m, pragma_table_info(m.name) p
		WHERE m.type = 'table' ORDER BY m.name, p.name`)
	must(t, err)
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var table, col string
		must(t, rows.Scan(&table, &col))
		out[table] = append(out[table], col)
	}
	must(t, rows.Err())
	return out
}

// Version 32 rebuilds scores to let held be 'views' (issue #228): the rows
// survive, and the new value is accepted.
func TestUpgradeTo32KeepsScores(t *testing.T) {
	b, err := os.ReadFile("testdata/schema/v31.sql")
	must(t, err)
	path := filepath.Join(t.TempDir(), "v31.db")
	db, err := sql.Open("sqlite", path)
	must(t, err)
	for _, q := range []string{
		string(b),
		`INSERT INTO meta (key, value) VALUES ('schema_version', '31')`,
		`INSERT INTO scans (id, started_at, finished_at, window_days) VALUES (1, 1, 2, 30)`,
		`INSERT INTO signals (id, kind, name, source, first_seen, last_scan, class) VALUES
			('prom:metric:a', 'metric', 'a', 'prom', 1, 1, 'candidate'),
			('prom:metric:b', 'metric', 'b', 'prom', 1, 1, 'candidate')`,
		`INSERT INTO scores (scan_id, signal_id, monthly_cost, usage_weight, strongest, confidence, priority, held) VALUES
			(1, 'prom:metric:a', 10, 0.5, 'stale_dashboard', 0.7, 4.6, ''),
			(1, 'prom:metric:b', 20, 0, 'none', 0, 0, 'new')`,
	} {
		_, err = db.Exec(q)
		must(t, err)
	}
	must(t, db.Close())

	s, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("open version 31 database: %v", err)
	}
	defer s.Close()
	rows, err := s.db.Query(`SELECT signal_id, monthly_cost, strongest, held FROM scores ORDER BY signal_id`)
	must(t, err)
	var got []string
	for rows.Next() {
		var id, strongest, held string
		var cost float64
		must(t, rows.Scan(&id, &cost, &strongest, &held))
		got = append(got, fmt.Sprintf("%s %v %s %q", id, cost, strongest, held))
	}
	must(t, rows.Err())
	rows.Close()
	want := []string{`prom:metric:a 10 stale_dashboard ""`, `prom:metric:b 20 none "new"`}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("scores after upgrade = %v, want %v", got, want)
	}
	if _, err := s.db.Exec(`UPDATE scores SET held = 'views' WHERE signal_id = 'prom:metric:a'`); err != nil {
		t.Errorf("held = 'views' after upgrade: %v", err)
	}
	if _, err := s.db.Exec(`UPDATE scores SET held = 'bogus' WHERE signal_id = 'prom:metric:a'`); err == nil {
		t.Error("the CHECK on held was lost")
	}
}

// Version 33 records which tvt wrote each scan (issue #228). A scan from
// before keeps an empty version; a new one stores the writer's.
func TestUpgradeTo33RecordsTvtVersion(t *testing.T) {
	b, err := os.ReadFile("testdata/schema/v32.sql")
	must(t, err)
	path := filepath.Join(t.TempDir(), "v32.db")
	db, err := sql.Open("sqlite", path)
	must(t, err)
	for _, q := range []string{
		string(b),
		`INSERT INTO meta (key, value) VALUES ('schema_version', '32')`,
		`INSERT INTO scans (id, started_at, finished_at, window_days) VALUES (1, 1, 2, 30)`,
	} {
		_, err = db.Exec(q)
		must(t, err)
	}
	must(t, db.Close())

	s, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("open version 32 database: %v", err)
	}
	defer s.Close()
	old, err := s.LatestScan(ctx)
	must(t, err)
	if old.ID != 1 || old.TvtVersion != "" {
		t.Errorf("upgraded scan = %d, version %q; want 1, empty", old.ID, old.TvtVersion)
	}
	sc, err := s.BeginScan(ctx, time.UnixMilli(10), 30)
	must(t, err)
	sc.TvtVersion = "v0.1.1"
	must(t, sc.Finish(ctx, 0))
	latest, err := s.LatestScan(ctx)
	must(t, err)
	if latest.ID != 2 || latest.TvtVersion != "v0.1.1" {
		t.Errorf("new scan = %d, version %q; want 2, v0.1.1", latest.ID, latest.TvtVersion)
	}
}
