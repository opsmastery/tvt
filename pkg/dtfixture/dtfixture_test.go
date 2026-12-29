package dtfixture

import (
	"encoding/json"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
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

// hostRaw is shaped like what a tenant with a OneAgent host answers: the
// host under its name and its Smartscape ID, its disks and interfaces
// under theirs, and the addresses its metrics carry as dimensions. Every
// value is made up.
var hostRaw = `{"records": [
 {"metric.key": "dt.host.cpu.usage", "host.name": "shop-vm-07", "dt.smartscape.host": "HOST-A1B2C3D4E5F60718", "dt.source_entity": "HOST-A1B2C3D4E5F60718", "dt.source_entity.type": "host"},
 {"metric.key": "dt.host.disk.used", "host.name": "shop-vm-07", "dt.smartscape.host": "HOST-A1B2C3D4E5F60718", "dt.entity.disk": "DISK-0F1E2D3C4B5A6978", "dt.smartscape.disk": "DISK-0F1E2D3C4B5A6978"},
 {"metric.key": "dt.host.net.nic.bytes_rx", "dt.smartscape.network_interface": "NETWORK_INTERFACE-99AA88BB77CC66DD", "mac": "0A:1B:2C:3D:4E:5F", "mac.dashed": "0a-1b-2c-3d-4e-5f", "mac.dotted": "0a1b.2c3d.4e5f"},
 {"metric.key": "dt.host.dns.query_count", "dnsServerIp": "10.20.30.1"},
 {"metric.key": "dt.host.dns.query_count", "dnsServerIp": "fe80::a1b2:c3ff:fed4:e5f6"},
 {"metric.key": "dt.host.dns.errors", "dnsServerIp": "FE80:0:0:0:A1B2:C3FF:FED4:E5F6", "errorType": "NXDomain(3)"},
 {"note": "shop-vm-07 (fe80::7, mapped ::ffff:192.0.2.7) resolves through 10.20.30.1 and [fe80::2:3]:53."},
 {"labels": "ipv6:fe80::9 on eth0:fe80::a, arch x86:fe80::b"}
 ],
 "kept": {"first": "2026-12-27T23:05:54.950000000Z", "window": "11:15:00 to 11:30:00", "loopback": "::1", "any": "::", "frame": "std::add at tvt::scan::bad",
  "pipelines": ["system.events:default"], "null": "00:00:00:00:00:00", "broadcast": "ff:ff:ff:ff:ff:ff", "schema": "builtin:host.monitoring.mode", "version": "1.329.73.20261201"}
}`

// A host's entity IDs, addresses and name are replaced, each with a fake
// from a documentation range, and what only looks like one is left alone.
func TestScrubHostData(t *testing.T) {
	s := New("qrs98765", "")
	got := string(s.Scrub([]byte(hostRaw)))
	for _, gone := range []string{
		"shop-vm-07", "A1B2C3D4E5F60718", "0F1E2D3C4B5A6978", "99AA88BB77CC66DD",
		"10.20.30", "fe80", "FE80", "a1b2:c3ff", "A1B2:C3FF", "ffff:192", "0A:1B:2C", "0a-1b-2c", "0a1b.2c3d",
	} {
		if strings.Contains(got, gone) {
			t.Errorf("%q is still there", gone)
		}
	}
	for _, kept := range []string{
		// One host, one fake, under its name and both of its IDs.
		`"host.name": "host-1", "dt.smartscape.host": "HOST-0000000000000001", "dt.source_entity": "HOST-0000000000000001", "dt.source_entity.type": "host"`,
		`"dt.entity.disk": "DISK-0000000000000001", "dt.smartscape.disk": "DISK-0000000000000001"`,
		`"dt.smartscape.network_interface": "NETWORK_INTERFACE-0000000000000001"`,
		// A MAC address keeps the way it was written.
		`"mac": "00:00:5e:00:53:00", "mac.dashed": "00-00-5e-00-53-00", "mac.dotted": "0000.5e00.5300"`,
		`"dnsServerIp": "192.0.2.1"`,
		// One IPv6 address written two ways is one fake.
		`"dnsServerIp": "2001:db8::1"}`, `"dnsServerIp": "2001:db8::1", "errorType": "NXDomain(3)"`,
		// In free text: the name, an address before a comma, one that ends
		// in an IPv4 address, and one in brackets with a port.
		"host-1 (2001:db8::2, mapped 2001:db8::3) resolves through 192.0.2.1 and [2001:db8::4]:53.",
		// After a label that ends in a letter and a digit: the label stays.
		"ipv6:2001:db8::5 on eth0:2001:db8::6, arch x86:2001:db8::7",
		// Not addresses: times, the loopback and unspecified addresses,
		// code, a pipeline name, the null and broadcast MAC, a version.
		`"first": "2026-12-27T23:05:54.950000000Z"`, `"window": "11:15:00 to 11:30:00"`, `"loopback": "::1"`, `"any": "::"`,
		`"frame": "std::add at tvt::scan::bad"`, `"pipelines": ["system.events:default"]`, `"null": "00:00:00:00:00:00"`,
		`"broadcast": "ff:ff:ff:ff:ff:ff"`, `"schema": "builtin:host.monitoring.mode"`, `"version": "1.329.73.20261201"`,
	} {
		if !strings.Contains(got, kept) {
			t.Errorf("missing %q in:\n%s", kept, got)
		}
	}
	if leaks := Check([]byte(got), "qrs98765", ""); len(leaks) != 0 {
		t.Errorf("Check on scrubbed output: %v", leaks)
	}
	if twice := string(New("qrs98765", "").Scrub([]byte(got))); twice != got {
		t.Errorf("scrubbing the output changed it:\n%s", twice)
	}
}

// Fake IPv6 addresses stay addresses of the documentation range however
// many a capture holds.
func TestFakeIPv6(t *testing.T) {
	for n, want := range map[int]string{1: "2001:db8::1", 26: "2001:db8::1a", 0xffff: "2001:db8::ffff", 0x10000: "2001:db8::1:0", 0x12345678: "2001:db8::1234:5678"} {
		got := fakeIPv6(n)
		a, err := netip.ParseAddr(got)
		if got != want || err != nil || !fakeIPv6Net.Contains(a) {
			t.Errorf("fakeIPv6(%d) = %q (%v), want %q", n, got, err, want)
		}
	}
}

// Check names every kind of host value a scrub could have missed, and
// passes the fakes and the values that only look like one.
func TestCheckHostData(t *testing.T) {
	leaks := strings.Join(Check([]byte(hostRaw), "", ""), "\n")
	for _, want := range []string{
		"host name: host.name = shop-vm-07",
		"entity ID: HOST-A1B2C3D4E5F60718", "entity ID: DISK-0F1E2D3C4B5A6978", "entity ID: NETWORK_INTERFACE-99AA88BB77CC66DD",
		"IP address: 10.20.30.1", "IP address: fe80::a1b2:c3ff:fed4:e5f6", "IP address: FE80:0:0:0:A1B2:C3FF:FED4:E5F6",
		"IP address: fe80::7", "IP address: ::ffff:192.0.2.7", "IP address: fe80::2:3",
		"IP address: fe80::9", "IP address: fe80::a", "IP address: fe80::b",
		"MAC address: 0A:1B:2C:3D:4E:5F", "MAC address: 0a-1b-2c-3d-4e-5f", "MAC address: 0a1b.2c3d.4e5f",
	} {
		if !strings.Contains(leaks, want) {
			t.Errorf("Check missed %q in:\n%s", want, leaks)
		}
	}
	for _, not := range []string{"std::add", "tvt::scan", "::1", "11:15", "23:05", "00:00:00:00:00:00", "ff:ff:ff", "1.329"} {
		if strings.Contains(leaks, not) {
			t.Errorf("Check reported %q, which is no address:\n%s", not, leaks)
		}
	}
	// One leak of each kind is enough to fail, wherever it sits.
	for _, tc := range []struct{ what, text string }{
		{"IP address", `{"content":"connect to 172.16.4.9:8443 refused"}`},
		{"IP address", `{"content":"peer fe80::80a:200e closed"}`},
		{"IP address", `{"content":"ipv6:fe80::80a:200e"}`},
		{"IP address", `{"content":"eth0:fe80::80a:200e"}`},
		{"IP address", `{"content":"x86:fe80::80a:200e"}`},
		{"MAC address", `{"content":"learned 5254.00ab.cdef on port 3"}`},
		{"IP address", `{"ip":"203.0.114.7"}`},
		{"MAC address", `{"content":"link up on 52:54:00:ab:cd:ef"}`},
		{"entity ID", `{"query":"filter dt.entity.host == \"HOST-00000001A2B3C4D5\""}`},
		{"host name", `{"hostname":"build-runner-3"}`},
		{"host name", `{"k8s.node.name":"ip-10-0-3-17"}`},
	} {
		if got := Check([]byte(tc.text), "", ""); len(got) != 1 || !strings.HasPrefix(got[0], tc.what+": ") {
			t.Errorf("Check(%s) = %v, want one %s", tc.text, got, tc.what)
		}
	}
	fakes := `{"host.name":"host-12","hostname":"","dt.entity.host":"HOST-000000000000000C","dt.smartscape.disk":"DISK-00000000000000FF",` +
		`"a":"192.0.2.254","b":"198.51.100.1","c":"203.0.113.9","d":"127.0.0.1","e":"0.0.0.0","f":"2001:db8::ab","g":"2001:DB8:1::1","h":"::1",` +
		`"mac":"00:00:5E:00:53:0a","mac2":"0000.5e00.530a","i":"ipv6:2001:db8::5","j":"eth0:2001:db8::6","host":"SCRUBBED","user.id":"system"}`
	if got := Check([]byte(fakes), "", ""); len(got) != 0 {
		t.Errorf("fakes reported: %v", got)
	}
}

// Nothing committed under testdata/dynatrace may hold a token, a real
// environment ID, an email outside example.com, an IP or MAC address
// outside the documentation ranges, an entity ID the scrubber did not
// number, or a host name that is not a fake. Raw captures live in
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

var (
	hostNameField  = regexp.MustCompile(`^(?:host\.name|dt\.host\.name|hostName|hostname|host|computerName|dt\.host_group\.id|k8s\.node\.name|k8s\.cluster\.name)$`)
	fakeHostName   = regexp.MustCompile(`^(?:host-[0-9]+|SCRUBBED)$`)
	entityShaped   = regexp.MustCompile(`[A-Z][A-Z_]{2,40}-[0-9A-F]{16}`)
	fakeEntityForm = regexp.MustCompile(`^[A-Z][A-Z_]{2,40}-00000000[0-9A-F]{8}$`)
)

// The same promise as TestCommittedFixturesAreScrubbed, checked a second
// way that shares no pattern with Check: every fixture that is JSON is
// decoded, and each string in it is judged by what it is. A value that is
// an IP address must be a kept or documentation one, a value under a host
// name field must be a fake, and anything shaped like an entity ID must
// be one the scrubber numbered.
func TestCommittedFixtureValues(t *testing.T) {
	root := filepath.Join("..", "..", "testdata", "dynatrace")
	var files, hostNames, entities, addresses int
	var walk func(p, key string, v any)
	walk = func(p, key string, v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, c := range x {
				walk(p, k, c)
			}
		case []any:
			for _, c := range x {
				walk(p, key, c)
			}
		case string:
			if hostNameField.MatchString(key) && x != "" {
				hostNames++
				if !fakeHostName.MatchString(x) {
					t.Errorf("%s: %s holds a host name that is not a fake: %q", p, key, x)
				}
			}
			for _, id := range entityShaped.FindAllString(x, -1) {
				entities++
				if !fakeEntityForm.MatchString(id) {
					t.Errorf("%s: %s holds an entity ID the scrubber did not number: %s", p, key, id)
				}
			}
			if a, err := netip.ParseAddr(x); err == nil {
				addresses++
				ok := a.IsUnspecified() || a.IsLoopback() || fakeIPv6Net.Contains(a) || a.Is4() && docIPv4(a)
				if !ok {
					t.Errorf("%s: %s holds an IP address outside the documentation ranges: %s", p, key, x)
				}
			}
		}
	}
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
		if filepath.Ext(p) != ".json" {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		var v any
		if err := json.Unmarshal(b, &v); err != nil {
			return nil // a kept error answer that is not JSON: Check reads it as text
		}
		files++
		walk(p, "", v)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// The OneAgent captures (S26) hold a host's name, its entity IDs and
	// two addresses: a run that finds none is not reading them.
	if files == 0 || hostNames == 0 || entities == 0 || addresses < 2 {
		t.Errorf("read %d JSON fixtures with %d host names, %d entity IDs and %d addresses: the host fixtures were not read", files, hostNames, entities, addresses)
	}
}
