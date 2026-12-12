package domain

import (
	"errors"
	"fmt"
	"math"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
)

var ErrInvalid = errors.New("invalid CDN route")

func NormalizeHostname(host string) (string, error) {
	host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if len(host) == 0 || len(host) > 253 {
		return "", ErrInvalid
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "", ErrInvalid
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return "", ErrInvalid
			}
		}
	}
	return host, nil
}

func ValidateOrigin(hostname, origin string, ttl uint) error {
	upstream, err := url.Parse(origin)
	if err != nil || upstream.Hostname() == "" || upstream.User != nil ||
		(upstream.Scheme != "https" && upstream.Scheme != "http") ||
		upstream.ForceQuery || upstream.RawQuery != "" || strings.Contains(origin, "#") {
		return fmt.Errorf("%w: origin must be an HTTP or HTTPS URL with no credentials, query, or fragment", ErrInvalid)
	}
	address := upstream.Hostname()
	if strings.Contains(address, "%") {
		return fmt.Errorf("%w: an origin cannot include an IP zone identifier", ErrInvalid)
	}
	if net.ParseIP(address) == nil {
		if _, err := NormalizeHostname(address); err != nil {
			return fmt.Errorf("%w: invalid origin host", ErrInvalid)
		}
	}
	if port := upstream.Port(); port != "" {
		number, err := strconv.ParseUint(port, 10, 16)
		if err != nil || number == 0 {
			return fmt.Errorf("%w: invalid origin port", ErrInvalid)
		}
	}
	if strings.EqualFold(hostname, strings.TrimSuffix(address, ".")) {
		return fmt.Errorf("%w: origin must differ from the public hostname", ErrInvalid)
	}
	if uint64(ttl) > uint64(math.MaxInt64/int64(time.Second)) {
		return fmt.Errorf("%w: cache TTL is too large", ErrInvalid)
	}
	return nil
}
