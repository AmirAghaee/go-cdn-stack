package cdn

import (
	"fmt"
	"strings"

	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/cdn/domain"
)

var ErrInvalid = domain.ErrInvalid

func newRoute(origin, hostname string, active bool, ttl uint, settings domain.CacheSettings) (*CDN, error) {
	hostname, err := domain.NormalizeHostname(hostname)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid hostname", ErrInvalid)
	}
	origin = strings.TrimSpace(origin)
	if err := domain.ValidateOrigin(hostname, origin, ttl); err != nil {
		return nil, err
	}
	item := &CDN{Domain: hostname, Origin: origin, IsActive: active, CacheTTL: ttl, CacheMode: settings.Mode}
	if err := settings.Mode.Validate(); err != nil {
		return nil, err
	}
	if settings.Policy != nil {
		policy, err := settings.Policy.Normalize()
		if err != nil {
			return nil, err
		}
		item.CachePolicy = &policy
	}
	return item, nil
}
