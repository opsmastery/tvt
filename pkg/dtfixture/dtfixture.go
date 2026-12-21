// Package dtfixture turns raw Dynatrace API captures into fixtures that
// are safe to commit, and checks that a fixture holds nothing from a real
// tenant.
//
// A capture names the tenant, its users and its hosts. Scrub replaces
// each with a stable fake value: the same input always maps to the same
// output, across files, so references between fixtures still line up.
//
// The package is importable, so a tool that keeps its own Dynatrace
// fixtures can run the same Scrub and Check in its tests.
package dtfixture

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// The fake values every fixture uses.
const (
	FakeEnvironment = "abc12345"
	FakeAccount     = "00000000-0000-4000-8000-000000000000"
	FakeEmailDomain = "example.com"
	FakeToken       = "dt0x00.SCRUBBED"
)

var (
	// tokenRE matches a Dynatrace token: dt0c01 (API), dt0s16 (platform),
	// dt0s02 (OAuth client) and the rest, with its public and secret parts.
	tokenRE = regexp.MustCompile(`dt0[a-z][0-9]{2}\.[A-Za-z0-9]{4,}(?:\.[A-Za-z0-9]{4,})?`)
	// bearerRE matches a JWT, as the SSO token endpoint returns.
	bearerRE = regexp.MustCompile(`eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`)
	emailRE  = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)+`)
	uuidRE   = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	// entityRE matches a classic entity ID: HOST-0123456789ABCDEF.
	entityRE = regexp.MustCompile(`\b([A-Z][A-Z_]{2,40})-([0-9A-F]{16})\b`)
	ipRE     = regexp.MustCompile(`\b(?:25[0-5]|2[0-4][0-9]|1?[0-9]?[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1?[0-9]?[0-9])){3}\b`)
	// envHostRE matches an environment's host names, whatever the ID.
	envHostRE = regexp.MustCompile(`\b([a-z]{3}[0-9]{5})\.((?:apps|live|sprint|dev)\.dynatrace(?:labs)?\.com)\b`)
	// hostKeyRE matches the JSON fields that hold a host or user name.
	hostKeyRE = regexp.MustCompile(`"(host\.name|dt\.host\.name|hostName|hostname|host|computerName|dt\.host_group\.id|k8s\.node\.name|k8s\.cluster\.name|aws\.account\.id)"(\s*:\s*)"((?:[^"\\]|\\.)*)"`)
	userKeyRE = regexp.MustCompile(`"(user\.name|user\.id|userName|username|owner|lastModifiedBy|createdBy|modifiedBy|givenName|familyName|name\.given|name\.family)"(\s*:\s*)"((?:[^"\\]|\\.)*)"`)
)

// Scrubber replaces tenant values with fakes. Use one Scrubber for a whole
// capture, and feed it the files in a fixed order: fakes are numbered by
// first appearance.
type Scrubber struct {
	env, account string
	extra        []string
	seen         map[string]map[string]string // kind -> real -> fake
	order        map[string]int
	names        []string // host and user names seen under their keys
}

// New returns a scrubber for a capture of environment env in account
// account (either may be empty). extra are more literal strings to hide,
// such as a company or a person's name.
func New(env, account string, extra ...string) *Scrubber {
	s := &Scrubber{env: env, account: strings.ToLower(account), seen: map[string]map[string]string{}, order: map[string]int{}}
	for _, e := range extra {
		if strings.TrimSpace(e) != "" {
			s.extra = append(s.extra, e)
		}
	}
	sort.Slice(s.extra, func(i, j int) bool { return len(s.extra[i]) > len(s.extra[j]) })
	return s
}

// fake returns the stable fake for real within kind, made by mk from its
// 1-based number.
func (s *Scrubber) fake(kind, real string, mk func(n int) string) string {
	m := s.seen[kind]
	if m == nil {
		m = map[string]string{}
		s.seen[kind] = m
	}
	if f, ok := m[real]; ok {
		return f
	}
	s.order[kind]++
	f := mk(s.order[kind])
	m[real] = f
	return f
}

// Scrub returns b with every tenant value replaced.
func (s *Scrubber) Scrub(b []byte) []byte {
	t := string(b)
	t = tokenRE.ReplaceAllString(t, FakeToken)
	t = bearerRE.ReplaceAllString(t, "eyJSCRUBBED.eyJSCRUBBED.SCRUBBED")
	t = envHostRE.ReplaceAllString(t, FakeEnvironment+".$2")
	if s.env != "" {
		t = strings.ReplaceAll(t, s.env, FakeEnvironment)
	}
	t = emailRE.ReplaceAllStringFunc(t, func(m string) string {
		return s.fake("email", strings.ToLower(m), func(n int) string { return fmt.Sprintf("user-%d@%s", n, FakeEmailDomain) })
	})
	t = uuidRE.ReplaceAllStringFunc(t, func(m string) string {
		l := strings.ToLower(m)
		if l == s.account || l == FakeAccount {
			return FakeAccount
		}
		return s.fake("uuid", l, func(n int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", n) })
	})
	t = entityRE.ReplaceAllStringFunc(t, func(m string) string {
		typ := m[:strings.LastIndexByte(m, '-')]
		return s.fake("entity:"+typ, m, func(n int) string { return fmt.Sprintf("%s-%016X", typ, n) })
	})
	t = ipRE.ReplaceAllStringFunc(t, func(m string) string {
		if m == "0.0.0.0" || m == "127.0.0.1" || strings.HasPrefix(m, "192.0.2.") {
			return m
		}
		return s.fake("ip", m, func(n int) string { return fmt.Sprintf("192.0.2.%d", (n-1)%254+1) })
	})
	t = s.keyed(t, hostKeyRE, "host", func(n int) string { return fmt.Sprintf("host-%d", n) })
	t = s.keyed(t, userKeyRE, "user", func(n int) string { return fmt.Sprintf("user-%d", n) })
	// A name seen under its key is also hidden where it appears in free
	// text: a log line or a dashboard title that repeats the host name.
	names := append([]string(nil), s.names...)
	sort.Slice(names, func(i, j int) bool {
		if len(names[i]) != len(names[j]) {
			return len(names[i]) > len(names[j])
		}
		return names[i] < names[j]
	})
	for _, n := range names {
		kind := "host"
		if _, ok := s.seen["user"][n]; ok {
			kind = "user"
		}
		t = strings.ReplaceAll(t, n, s.seen[kind][n])
	}
	for _, e := range s.extra {
		t = strings.ReplaceAll(t, e, "SCRUBBED")
	}
	return []byte(t)
}

// keyed replaces the string value of every field re matches.
func (s *Scrubber) keyed(t string, re *regexp.Regexp, kind string, mk func(int) string) string {
	return re.ReplaceAllStringFunc(t, func(m string) string {
		p := re.FindStringSubmatch(m)
		v := p[3]
		if v == "" || isFake(v) || notAName[strings.ToLower(v)] {
			return m
		}
		f := s.fake(kind, v, mk)
		if len(v) >= 4 {
			s.names = append(s.names, v)
		}
		return `"` + p[1] + `"` + p[2] + `"` + f + `"`
	})
}

// notAName holds values Dynatrace puts in a user field that name no
// person. A settings change made by one of its own jobs carries the user
// "system". Treated as a name, the word would then be hidden everywhere,
// and dt.system.events would become dt.user-1.events in every later file.
var notAName = map[string]bool{"system": true}

var fakeNameRE = regexp.MustCompile(`^(?:host|user)-[0-9]+$|^user-[0-9]+@example\.com$|^SCRUBBED$|^00000000-0000-4000-8000-[0-9]{12}$`)

func isFake(v string) bool { return fakeNameRE.MatchString(v) }

// Check returns what in b still looks like it came from a real tenant:
// a token, an email outside example.com, an environment ID other than the
// fake one, or env and account themselves. An empty result means b is
// safe to commit as far as this package can tell.
func Check(b []byte, env, account string) []string {
	t := string(b)
	var out []string
	add := func(what, v string) { out = append(out, what+": "+v) }
	for _, m := range tokenRE.FindAllString(t, -1) {
		if m != FakeToken {
			add("token", m[:6]+"...")
		}
	}
	if bearerRE.MatchString(t) && !strings.Contains(t, "eyJSCRUBBED.eyJSCRUBBED.SCRUBBED") {
		add("token", "a JWT")
	}
	for _, m := range bearerRE.FindAllString(t, -1) {
		if m != "eyJSCRUBBED.eyJSCRUBBED.SCRUBBED" {
			add("token", "a JWT")
			break
		}
	}
	for _, m := range emailRE.FindAllString(t, -1) {
		if !strings.HasSuffix(strings.ToLower(m), "@"+FakeEmailDomain) {
			add("email", m)
		}
	}
	for _, m := range envHostRE.FindAllStringSubmatch(t, -1) {
		if m[1] != FakeEnvironment {
			add("environment", m[1])
		}
	}
	if env != "" && env != FakeEnvironment && strings.Contains(t, env) {
		add("environment", env)
	}
	if account != "" && !strings.EqualFold(account, FakeAccount) && strings.Contains(strings.ToLower(t), strings.ToLower(account)) {
		add("account", account)
	}
	sort.Strings(out)
	return dedupe(out)
}

func dedupe(in []string) []string {
	var out []string
	for i, v := range in {
		if i == 0 || v != in[i-1] {
			out = append(out, v)
		}
	}
	return out
}
