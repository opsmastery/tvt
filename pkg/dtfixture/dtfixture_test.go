package dtfixture

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// jwt is shaped like an SSO access token. It is put together here so that
// no token-shaped literal sits in the source for a secret scanner to flag.
var jwt = strings.Join([]string{"eyJhbGciOiJFUzI1NiJ9", "eyJzdWIiOiJ4eXoiLCJhdWQiOiJkdCJ9", "c2lnbmF0dXJlLXZhbHVlLWhlcmU"}, ".")

// Tokens in the shapes Dynatrace issues, put together the same way.
var (
	apiTok      = "dt0c01." + strings.Repeat("ABCDEFGH", 3) + "." + strings.Repeat("ABCDEFGH", 8)
	platformTok = "dt0s16." + "ABCDEFGH" + "." + strings.Repeat("ABCDEFGH", 4)
)

var raw = `{
 "environment": "qrs98765",
 "url": "https://qrs98765.apps.dynatrace.com/platform/x and https://xyz11111.live.dynatrace.com/api",
 "accountUuid": "1B2C3D4E-aaaa-4bbb-8ccc-1234567890ab",
 "records": [
  {"user.email": "Pat.Lee@corp.example.org", "user.id": "9f8e7d6c-1111-4222-8333-abcdefabcdef", "host.name": "db-prod-eu-17", "dt.entity.host": "HOST-0123456789ABCDEF", "ip": "10.20.30.40"},
  {"user.email": "pat.lee@corp.example.org", "user.id": "9f8e7d6c-1111-4222-8333-abcdefabcdef", "host.name": "web-1", "dt.entity.host": "HOST-FEDCBA9876543210", "ip": "10.20.30.41"},
  {"query_string": "fetch logs | filter host.name == \"db-prod-eu-17\"", "owner": "Pat Lee", "dt.entity.service": "SERVICE-0123456789ABCDEF"}
 ],
 "note": "created by Pat Lee for Initech on db-prod-eu-17, token ` + apiTok + `",
 "platformToken": "` + platformTok + `",
 "access_token": "` + jwt + `",
 "kept": {"metricId": "builtin:host.cpu.usage", "lastWritten": 1797000000000, "billable": true, "version": "1.2.3", "localhost": "127.0.0.1"}
}`

func TestScrub(t *testing.T) {
	s := New("qrs98765", "1b2c3d4e-aaaa-4bbb-8ccc-1234567890ab", "Initech")
	got := string(s.Scrub([]byte(raw)))
	for _, gone := range []string{
		"qrs98765", "xyz11111", "1B2C3D4E", "1b2c3d4e", "corp.example.org", "Pat.Lee", "pat.lee", "Pat Lee",
		"9f8e7d6c", "db-prod-eu-17", "web-1\"", "0123456789ABCDEF", "FEDCBA9876543210", "10.20.30.4",
		"Initech", "ABCDEFGHABCDEFGH", "eyJhbGci", "c2lnbmF0dXJl",
	} {
		if strings.Contains(got, gone) {
			t.Errorf("%q is still there", gone)
		}
	}
	for _, kept := range []string{
		`"environment": "abc12345"`, "https://abc12345.apps.dynatrace.com/platform/x", "https://abc12345.live.dynatrace.com/api",
		`"accountUuid": "` + FakeAccount + `"`, `"builtin:host.cpu.usage"`, "1797000000000", `"billable": true`, `"1.2.3"`, `"127.0.0.1"`,
		// The same user, host and entity keep one fake everywhere.
		`"user.email": "user-1@example.com", "user.id": "00000000-0000-4000-8000-000000000001", "host.name": "host-1", "dt.entity.host": "HOST-0000000000000001", "ip": "192.0.2.1"`,
		`"user.email": "user-1@example.com", "user.id": "00000000-0000-4000-8000-000000000001", "host.name": "host-2", "dt.entity.host": "HOST-0000000000000002", "ip": "192.0.2.2"`,
		`host.name == \"host-1\"`, `"owner": "user-1"`, `"dt.entity.service": "SERVICE-0000000000000001"`,
		"created by user-1 for SCRUBBED on host-1, token " + FakeToken,
		`"platformToken": "` + FakeToken + `"`,
	} {
		if !strings.Contains(got, kept) {
			t.Errorf("missing %q in:\n%s", kept, got)
		}
	}
	if leaks := Check([]byte(got), "qrs98765", "1b2c3d4e-aaaa-4bbb-8ccc-1234567890ab"); len(leaks) != 0 {
		t.Errorf("Check on scrubbed output: %v", leaks)
	}
	// Scrubbing is stable: the same input again, and the output itself,
	// give the same bytes.
	if again := string(New("qrs98765", "1b2c3d4e-aaaa-4bbb-8ccc-1234567890ab", "Initech").Scrub([]byte(raw))); again != got {
		t.Error("two runs differ")
	}
	if twice := string(New("qrs98765", "", "Initech").Scrub([]byte(got))); twice != got {
		t.Errorf("scrubbing the output changed it:\n%s", twice)
	}
}

func TestCheck(t *testing.T) {
	leaks := Check([]byte(raw), "qrs98765", "1b2c3d4e-aaaa-4bbb-8ccc-1234567890ab")
	joined := strings.Join(leaks, "\n")
	for _, want := range []string{"token: dt0c01...", "token: dt0s16...", "token: a JWT", "email: Pat.Lee@corp.example.org", "environment: qrs98765", "environment: xyz11111", "account: 1b2c3d4e"} {
		if !strings.Contains(joined, want) {
			t.Errorf("Check missed %q in %v", want, leaks)
		}
	}
	if strings.Contains(joined, "ABCDEFGHABCDEFGH") {
		t.Errorf("Check printed a token: %v", leaks)
	}
	if leaks := Check([]byte(`{"e":"user-1@example.com","u":"https://abc12345.apps.dynatrace.com","t":"`+FakeToken+`"}`), "", ""); len(leaks) != 0 {
		t.Errorf("fakes reported: %v", leaks)
	}
}

// A settings change by one of Dynatrace's own jobs has the user "system".
// That is not a person: it stays, and so does the word wherever else it
// appears, in this file and in every file scrubbed after it.
func TestScrubKeepsSystemUser(t *testing.T) {
	s := New("qrs98765", "")
	audit := `{"event.provider":"SETTINGS","user.id":"system","details.source":"system","dt.openpipeline.source":"system_events","owner":"System"}`
	if got := string(s.Scrub([]byte(audit))); got != audit {
		t.Errorf("a system-made audit event changed:\n%s", got)
	}
	query := `{"query":"fetch dt.system.events | filter event.kind == \"AUDIT_EVENT\"","user.id":"Pat Lee"}`
	got := string(s.Scrub([]byte(query)))
	if !strings.Contains(got, "fetch dt.system.events") {
		t.Errorf("the table name was rewritten: %s", got)
	}
	if strings.Contains(got, "Pat Lee") || !strings.Contains(got, `"user.id":"user-1"`) {
		t.Errorf("a person's name was kept, or numbered after system: %s", got)
	}
}

// Nothing committed under testdata/dynatrace may hold a token, a real
// environment ID or an email outside example.com. Raw captures live in
// testdata/dynatrace/raw, which is gitignored and skipped here.
func TestCommittedFixturesAreScrubbed(t *testing.T) {
	root := filepath.Join("..", "..", "testdata", "dynatrace")
	env, account := os.Getenv("DT_ENVIRONMENT"), os.Getenv("DT_ACCOUNT_UUID")
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "raw" {
				return filepath.SkipDir
			}
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for _, l := range Check(b, env, account) {
			t.Errorf("%s holds %s", p, l)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
