// Package dtfixture turns raw Dynatrace API captures into fixtures that
// are safe to commit, and checks that a fixture holds nothing from a real
// tenant.
//
// A capture names the tenant, its users and its hosts. Scrub replaces
// each with a stable fake value: the same input always maps to the same
// output, across files, so references between fixtures still line up.
// A host is named in more ways than its name: by entity IDs, and by the
// IPv4, IPv6 and MAC addresses of its interfaces and of what it talks to.
// Each gets a fake from a range reserved for documentation.
//
// The package is importable, so a tool that keeps its own Dynatrace
// fixtures can run the same Scrub and Check in its tests.
package dtfixture

import (
	"encoding/binary"
	"fmt"
	"net/netip"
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

// The ranges fake addresses come from, each reserved for documentation:
// RFC 5737 (IPv4), RFC 3849 (IPv6) and RFC 7042 (MAC).
const (
	fakeIPv4Prefix = "192.0.2."
	fakeMACPrefix  = "00:00:5e:00:53:"
)

var (
	fakeIPv6Net = netip.MustParsePrefix("2001:db8::/32")
	// docIPv4Nets are the IPv4 documentation ranges. The scrubber writes
	// the first, and Check accepts all three.
	docIPv4Nets = []netip.Prefix{
		netip.MustParsePrefix("192.0.2.0/24"),
		netip.MustParsePrefix("198.51.100.0/24"),
		netip.MustParsePrefix("203.0.113.0/24"),
	}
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
	// ip6RunRE matches a run of hex digits, colons and dots with two
	// colons at least: what an IPv6 address is written with. Most runs are
	// times of day. ip6Spans keeps the ones that parse as an address.
	ip6RunRE = regexp.MustCompile(`[0-9A-Fa-f:.]*:[0-9A-Fa-f.]*:[0-9A-Fa-f:.]*`)
	// macRE matches a MAC address written with colons, with dashes, or
	// as three groups of four digits with full stops (aabb.ccdd.eeff).
	macRE = regexp.MustCompile(`(?i)\b[0-9a-f]{2}(?::[0-9a-f]{2}){5}\b|\b[0-9a-f]{2}(?:-[0-9a-f]{2}){5}\b|\b[0-9a-f]{4}(?:\.[0-9a-f]{4}){2}\b`)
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
	// IPv6 before IPv4 and MAC: an IPv6 address can end in an IPv4 one,
	// and six of its groups can look like a MAC address.
	t = replaceIP6(t, func(a netip.Addr, m string) string {
		if keptIPv6(a) {
			return m
		}
		return s.fake("ip6", a.String(), fakeIPv6)
	})
	t = ipRE.ReplaceAllStringFunc(t, func(m string) string {
		if keptIPv4(m) {
			return m
		}
		return s.fake("ip", m, func(n int) string { return fmt.Sprintf("%s%d", fakeIPv4Prefix, (n-1)%254+1) })
	})
	t = macRE.ReplaceAllStringFunc(t, func(m string) string {
		if keptMAC(m) {
			return m
		}
		f := s.fake("mac", normalMAC(m), func(n int) string { return fmt.Sprintf("%s%02x", fakeMACPrefix, (n-1)%256) })
		switch {
		case strings.Contains(m, "-"):
			f = strings.ReplaceAll(f, ":", "-")
		case strings.Contains(m, "."):
			h := strings.ReplaceAll(f, ":", "")
			f = h[:4] + "." + h[4:8] + "." + h[8:]
		}
		return f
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

// keptIPv4 reports whether the scrubber leaves an IPv4 address as it is:
// the unspecified address, the loopback address, and its own fakes.
func keptIPv4(m string) bool {
	return m == "0.0.0.0" || m == "127.0.0.1" || strings.HasPrefix(m, fakeIPv4Prefix)
}

// fakeIPv6 is the nth fake IPv6 address: 2001:db8::1, 2001:db8::2 and so
// on, with n in the address's last four bytes.
func fakeIPv6(n int) string {
	b := fakeIPv6Net.Addr().As16()
	binary.BigEndian.PutUint32(b[12:], uint32(n))
	return netip.AddrFrom16(b).String()
}

// keptIPv6 is keptIPv4 for IPv6.
func keptIPv6(a netip.Addr) bool {
	return a.IsUnspecified() || a.IsLoopback() || fakeIPv6Net.Contains(a)
}

// normalMAC is a MAC address in lower case with colons, however it was
// written.
func normalMAC(m string) string {
	h := strings.NewReplacer("-", "", ":", "", ".", "").Replace(strings.ToLower(m))
	if len(h) != 12 {
		return strings.ToLower(m)
	}
	return h[0:2] + ":" + h[2:4] + ":" + h[4:6] + ":" + h[6:8] + ":" + h[8:10] + ":" + h[10:12]
}

// keptMAC reports whether the scrubber leaves a MAC address as it is: all
// zeros, the broadcast address, and its own fakes.
func keptMAC(m string) bool {
	n := normalMAC(m)
	return n == "00:00:00:00:00:00" || n == "ff:ff:ff:ff:ff:ff" || strings.HasPrefix(n, fakeMACPrefix)
}

// fakeEntity reports whether an entity ID is one the scrubber numbered:
// its digits start with eight zeros. A real ID is a hash, and does not.
func fakeEntity(id string) bool {
	return strings.HasPrefix(id[strings.LastIndexByte(id, '-')+1:], "00000000")
}

func isWordByte(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// ip6Spans returns where the IPv6 addresses in t are, with each address.
// A candidate run may carry a separator before the address ("addr:fe80::1")
// or a colon or full stop after it. A label before the address can end in
// hex digits that the run takes in ("ipv6:fe80::1", "eth0:fe80::1",
// "x86:fe80::1"): the run then starts inside a word, and the address is
// what follows the label's colon. A run next to a letter is otherwise a
// word that happens to end in hex digits ("std::add"), not an address.
func ip6Spans(t string) (spans [][2]int, addrs []netip.Addr) {
	for _, loc := range ip6RunRE.FindAllStringIndex(t, -1) {
		lo, hi := loc[0], loc[1]
		for hi > lo && t[hi-1] == '.' {
			hi--
		}
		if hi-lo > 2 && t[hi-1] == ':' && t[hi-2] != ':' {
			hi--
		}
		if hi-lo > 2 && t[lo] == ':' && t[lo+1] != ':' {
			lo++
		}
		if lo > 0 && isWordByte(t[lo-1]) {
			// The run starts inside a word: skip the rest of that word
			// and the single colon that ends it.
			i := strings.IndexByte(t[lo:hi], ':')
			if i < 0 || lo+i+1 >= hi || t[lo+i+1] == ':' {
				continue
			}
			lo += i + 1
		}
		if hi < len(t) && isWordByte(t[hi]) {
			continue
		}
		a, err := netip.ParseAddr(t[lo:hi])
		if err != nil || !a.Is6() {
			continue
		}
		spans = append(spans, [2]int{lo, hi})
		addrs = append(addrs, a)
	}
	return spans, addrs
}

// replaceIP6 returns t with every IPv6 address replaced by what f gives.
func replaceIP6(t string, f func(a netip.Addr, text string) string) string {
	spans, addrs := ip6Spans(t)
	if len(spans) == 0 {
		return t
	}
	var b strings.Builder
	last := 0
	for i, sp := range spans {
		b.WriteString(t[last:sp[0]])
		b.WriteString(f(addrs[i], t[sp[0]:sp[1]]))
		last = sp[1]
	}
	b.WriteString(t[last:])
	return b.String()
}

// Check returns what in b still looks like it came from a real tenant:
// a token, an email outside example.com, an environment ID other than the
// fake one, env and account themselves, an IP or MAC address outside the
// documentation ranges, an entity ID the scrubber did not number, or a
// host name under one of the fields that hold one. An empty result means
// b is safe to commit as far as this package can tell.
//
// Check cannot know a name in free text. A host name in a log line or a
// title is found only where the same file names it under its field.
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
	spans, addrs := ip6Spans(t)
	for i, a := range addrs {
		if !keptIPv6(a) {
			add("IP address", t[spans[i][0]:spans[i][1]])
		}
	}
	// An IPv4 address inside an IPv6 one was judged with it.
	for _, loc := range ipRE.FindAllStringIndex(t, -1) {
		m := t[loc[0]:loc[1]]
		if keptIPv4(m) || within(loc, spans) {
			continue
		}
		if a, err := netip.ParseAddr(m); err == nil && docIPv4(a) {
			continue
		}
		add("IP address", m)
	}
	for _, loc := range macRE.FindAllStringIndex(t, -1) {
		if m := t[loc[0]:loc[1]]; !keptMAC(m) && !within(loc, spans) {
			add("MAC address", m)
		}
	}
	for _, m := range entityRE.FindAllString(t, -1) {
		if !fakeEntity(m) {
			add("entity ID", m)
		}
	}
	for _, m := range hostKeyRE.FindAllStringSubmatch(t, -1) {
		if v := m[3]; v != "" && !isFake(v) && !notAName[strings.ToLower(v)] {
			add("host name", m[1]+" = "+v)
		}
	}
	sort.Strings(out)
	return dedupe(out)
}

// docIPv4 reports whether a is in a range reserved for documentation.
func docIPv4(a netip.Addr) bool {
	for _, n := range docIPv4Nets {
		if n.Contains(a) {
			return true
		}
	}
	return false
}

// within reports whether loc lies inside one of spans.
func within(loc []int, spans [][2]int) bool {
	for _, s := range spans {
		if loc[0] >= s[0] && loc[1] <= s[1] {
			return true
		}
	}
	return false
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
