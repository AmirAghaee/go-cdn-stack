package domain

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	cdndomain "github.com/AmirAghaee/go-cdn-stack/control-panel/internal/cdn/domain"
)

var ErrInvalid = errors.New("invalid DNS configuration")

const (
	MinTTL = 30
	MaxTTL = 86400
)

type RecordSet struct {
	Owner  string
	Type   string
	TTL    uint32
	Values []string
	Route  string
	Proxy  *ProxyConfig
}

type ProxyConfig struct {
	Origin      string
	CacheTTL    uint
	CacheMode   cdndomain.CacheMode
	CachePolicy *cdndomain.CachePolicy
}

// WithLegacyCacheDefaults resolves a historical configuration before restoring it.
func (p ProxyConfig) WithLegacyCacheDefaults() ProxyConfig {
	if p.CacheMode == "" {
		p.CacheMode = cdndomain.LegacyCacheMode(p.CacheTTL, p.CachePolicy)
	}
	if p.CachePolicy == nil {
		p.CachePolicy = &cdndomain.CachePolicy{}
	}
	return p
}

type Answer struct {
	Owner  string
	Type   string
	TTL    uint32
	Values []string
}

type Challenge struct {
	Owner string
	Value string
}

type Zone struct {
	Name                  string
	Nameserver            string
	Hostmaster            string
	NameserverAddress     netip.Addr
	AdditionalNameservers []string
}

func ZoneName(name string) (string, error) {
	name, ok := canonicalName(name, false)
	if !ok || strings.Count(name, ".") < 2 {
		return "", fmt.Errorf("%w: invalid zone name", ErrInvalid)
	}
	return name, nil
}

func ManagedZone(name string, nameservers []string) (Zone, error) {
	name, err := ZoneName(name)
	if err != nil {
		return Zone{}, err
	}
	zone := Zone{Name: name, Hostmaster: "hostmaster." + name}
	var servers []string
	for _, ns := range nameservers {
		ns, err := ZoneName(ns)
		if err != nil || zone.contains(ns) {
			return Zone{}, fmt.Errorf("%w: shared nameservers must be outside the managed zone", ErrInvalid)
		}
		if !slices.Contains(servers, ns) {
			servers = append(servers, ns)
		}
	}
	if len(servers) == 0 {
		return Zone{}, fmt.Errorf("%w: a shared nameserver is required", ErrInvalid)
	}
	zone.Nameserver, zone.AdditionalNameservers = servers[0], servers[1:]
	return zone, nil
}

func (z Zone) Nameservers() []string {
	return append([]string{z.Nameserver}, z.AdditionalNameservers...)
}

func LocalZone() Zone {
	return Zone{
		Name: "cdn.test.", Nameserver: "ns1.cdn.test.", Hostmaster: "hostmaster.cdn.test.",
		NameserverAddress: netip.MustParseAddr("127.0.0.1"),
	}
}

func ConfiguredZone(name, ns, hostmaster, nsIP string) (Zone, error) {
	zone := LocalZone()
	var err error
	zone.Name, err = ZoneName(name)
	if err != nil {
		return Zone{}, err
	}
	var ok bool
	zone.Nameserver, ok = canonicalName(ns, false)
	if !ok || !strings.HasSuffix(zone.Nameserver, "."+zone.Name) {
		return Zone{}, fmt.Errorf("%w: nameserver must be in the managed zone", ErrInvalid)
	}
	zone.Hostmaster, ok = canonicalName(hostmaster, false)
	if !ok {
		return Zone{}, fmt.Errorf("%w: invalid SOA hostmaster", ErrInvalid)
	}
	zone.NameserverAddress, err = netip.ParseAddr(nsIP)
	if err != nil || !zone.NameserverAddress.Is4() {
		return Zone{}, fmt.Errorf("%w: invalid nameserver IPv4", ErrInvalid)
	}
	return zone, nil
}

func (z Zone) OwnsHost(host string) bool {
	name, ok := canonicalName(host, false)
	return ok && z.contains(name)
}

func (z Zone) SOA(serial uint32) Answer {
	return Answer{Owner: z.Name, Type: "SOA", TTL: 60,
		Values: []string{fmt.Sprintf("%s %s %d 3600 600 86400 60", z.Nameserver, z.Hostmaster, serial)}}
}

func (z Zone) Fixture() []RecordSet {
	if z.Name != "cdn.test." {
		return nil
	}
	return []RecordSet{{Owner: "sample." + z.Name, Type: "A", TTL: 60, Values: []string{"192.0.2.10"}}}
}

func (z Zone) Normalize(records []RecordSet) ([]RecordSet, error) {
	if len(records) > 256 {
		return nil, fmt.Errorf("%w: at most 256 record sets are supported", ErrInvalid)
	}
	result := make([]RecordSet, 0, len(records))
	types := make(map[string]map[string]bool)
	proxied := make(map[string]bool)
	for _, record := range records {
		item, err := z.normalizeRecord(record)
		if err != nil {
			return nil, err
		}
		ownerTypes := types[item.Owner]
		if ownerTypes == nil {
			ownerTypes = make(map[string]bool)
			types[item.Owner] = ownerTypes
		}
		if ownerTypes[item.Type] {
			return nil, fmt.Errorf("%w: duplicate %s record set at %s", ErrInvalid, item.Type, item.Owner)
		}
		if ownerTypes["CNAME"] || (item.Type == "CNAME" && len(ownerTypes) > 0) {
			return nil, fmt.Errorf("%w: CNAME cannot coexist with other types at %s", ErrInvalid, item.Owner)
		}
		ownerTypes[item.Type] = true
		proxied[item.Owner] = proxied[item.Owner] || item.Route != ""
		if ownerTypes["AAAA"] && proxied[item.Owner] {
			return nil, fmt.Errorf("%w: remove the AAAA record at %s before proxying its A record", ErrInvalid, item.Owner)
		}
		result = append(result, item)
	}
	return result, nil
}

func (z Zone) normalizeRecord(record RecordSet) (RecordSet, error) {
	owner := strings.TrimSpace(record.Owner)
	switch {
	case owner == "@":
		owner = z.Name
	case owner != "" && !strings.Contains(owner, "."):
		owner += "." + z.Name
	}
	owner, valid := canonicalName(owner, true)
	if !valid || !z.contains(owner) || owner == z.Nameserver {
		return RecordSet{}, fmt.Errorf("%w: invalid, reserved, or out-of-zone owner %q", ErrInvalid, record.Owner)
	}
	record.Owner = owner
	record.Type = strings.ToUpper(strings.TrimSpace(record.Type))
	if record.Type != "A" && record.Type != "AAAA" && record.Type != "CNAME" && record.Type != "TXT" && record.Type != "MX" {
		return RecordSet{}, fmt.Errorf("%w: unsupported record type %q", ErrInvalid, record.Type)
	}
	if record.TTL < MinTTL || record.TTL > MaxTTL {
		return RecordSet{}, fmt.Errorf("%w: TTL must be between %d and %d seconds", ErrInvalid, MinTTL, MaxTTL)
	}
	if record.Proxy != nil {
		config := *record.Proxy
		record.Proxy = &config
		if record.Route == "" {
			record.Route = owner
		}
	}
	if record.Route != "" {
		route, ok := canonicalName(record.Route, false)
		if !ok || route != owner || record.Type != "A" || (record.Proxy == nil && len(record.Values) != 0) {
			return RecordSet{}, fmt.Errorf("%w: a proxied A record needs a matching CDN hostname and no destination values", ErrInvalid)
		}
		record.Route = strings.TrimSuffix(route, ".")
		if len(record.Values) == 0 {
			return record, nil
		}
	}
	if len(record.Values) == 0 || len(record.Values) > 16 {
		return RecordSet{}, fmt.Errorf("%w: each DNS-only set needs 1 to 16 values", ErrInvalid)
	}
	if record.Type == "CNAME" && (owner == z.Name || len(record.Values) != 1) {
		return RecordSet{}, fmt.Errorf("%w: CNAME requires one value and is forbidden at the apex", ErrInvalid)
	}
	values := make([]string, 0, len(record.Values))
	for _, value := range record.Values {
		canonical, ok := recordValue(record.Type, owner, value)
		if !ok {
			return RecordSet{}, fmt.Errorf("%w: invalid %s value at %s", ErrInvalid, record.Type, owner)
		}
		values = append(values, canonical)
	}
	slices.Sort(values)
	record.Values = slices.Compact(values)
	return record, nil
}

func recordValue(kind, owner, value string) (string, bool) {
	switch kind {
	case "A", "AAAA":
		addr, err := netip.ParseAddr(strings.TrimSpace(value))
		return addr.String(), err == nil && addr.Zone() == "" && !addr.Is4In6() && ((kind == "A") == addr.Is4())
	case "CNAME":
		name, ok := canonicalName(value, true)
		return name, ok && name != owner && strings.Count(name, ".") >= 2
	case "TXT":
		return value, len(value) <= 255
	case "MX":
		fields := strings.Fields(value)
		if len(fields) != 2 {
			return "", false
		}
		priority, err := strconv.ParseUint(fields[0], 10, 16)
		target, ok := canonicalName(fields[1], false)
		if fields[1] == "." && priority == 0 {
			target, ok = ".", true
		}
		return fmt.Sprintf("%d %s", priority, target), err == nil && ok
	}
	return "", false
}

func (z Zone) Render(records []RecordSet, challenges []Challenge, targets map[string][]string) ([]Answer, error) {
	answers := []Answer{
		{Owner: z.Name, Type: "NS", TTL: 60, Values: z.Nameservers()},
	}
	if z.NameserverAddress.IsValid() {
		answers = append(answers, Answer{Owner: z.Nameserver, Type: "A", TTL: 60, Values: []string{z.NameserverAddress.String()}})
	}
	for _, item := range records {
		values := slices.Clone(item.Values)
		if item.Route != "" {
			values = slices.Clone(targets[item.Route])
			if len(values) == 0 {
				continue
			}
		}
		if item.Type == "TXT" {
			for i, value := range values {
				values[i] = quoteTXT(value)
			}
		}
		answers = append(answers, Answer{Owner: item.Owner, Type: item.Type, TTL: item.TTL, Values: values})
	}
	for _, challenge := range challenges {
		idx := slices.IndexFunc(answers, func(a Answer) bool { return a.Owner == challenge.Owner && a.Type == "CNAME" })
		if idx >= 0 {
			return nil, fmt.Errorf("%w: CNAME conflicts with an active ACME challenge at %s", ErrInvalid, challenge.Owner)
		}
		idx = slices.IndexFunc(answers, func(a Answer) bool { return a.Owner == challenge.Owner && a.Type == "TXT" })
		value := quoteTXT(challenge.Value)
		if idx == -1 {
			answers = append(answers, Answer{Owner: challenge.Owner, Type: "TXT", TTL: 60, Values: []string{value}})
		} else if !slices.Contains(answers[idx].Values, value) {
			answers[idx].Values = append(answers[idx].Values, value)
		}
	}
	return answers, nil
}

func (z Zone) Challenge(host, value string) (Challenge, error) {
	name, ok := canonicalName(host, false)
	if !ok || !z.contains(name) || len(name)+len("_acme-challenge.") > 254 || !isChallengeValue(value) {
		return Challenge{}, fmt.Errorf("%w: invalid ACME challenge", ErrInvalid)
	}
	return Challenge{Owner: "_acme-challenge." + name, Value: value}, nil
}

func (z Zone) contains(name string) bool {
	return name == z.Name || strings.HasSuffix(name, "."+z.Name)
}

func canonicalName(raw string, underscores bool) (string, bool) {
	name := strings.ToLower(strings.TrimSpace(raw))
	name = strings.TrimSuffix(name, ".")
	if len(name) == 0 || len(name) > 253 {
		return "", false
	}
	for _, label := range strings.Split(name, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "", false
		}
		for i := 0; i < len(label); i++ {
			ch := label[i]
			if !(ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || ch == '-' || underscores && ch == '_') {
				return "", false
			}
		}
	}
	return name + ".", true
}

func isChallengeValue(value string) bool {
	if len(value) != 43 {
		return false
	}
	for _, c := range value {
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func quoteTXT(value string) string {
	var result strings.Builder
	result.WriteByte('"')
	for i := 0; i < len(value); i++ {
		b := value[i]
		switch {
		case b == '\\' || b == '"':
			result.WriteByte('\\')
			result.WriteByte(b)
		case b < 32 || b > 126:
			fmt.Fprintf(&result, "\\%03d", b)
		default:
			result.WriteByte(b)
		}
	}
	result.WriteByte('"')
	return result.String()
}
