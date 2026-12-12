package cdn

import (
	"fmt"
	"strings"

	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/cdn/domain"
)

var ErrInvalid = domain.ErrInvalid

func newRoute(origin, hostname string, active bool, ttl uint) (*CDN, error) {
	hostname, err := domain.NormalizeHostname(hostname)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid hostname", ErrInvalid)
	}
	origin = strings.TrimSpace(origin)
	if err := domain.ValidateOrigin(hostname, origin, ttl); err != nil {
		return nil, err
	}
	return &CDN{Domain: hostname, Origin: origin, IsActive: active, CacheTTL: ttl}, nil
}
