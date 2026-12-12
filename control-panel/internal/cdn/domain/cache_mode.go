package domain

import "fmt"

type CacheMode string

const (
	CacheModeProxyOnly CacheMode = "proxy_only"
	CacheModeStandard  CacheMode = "standard"
	CacheModeSelective CacheMode = "selective"
)

// CacheSettings carries explicitly submitted mode and filters. Zero values
// preserve the corresponding setting on an update.
type CacheSettings struct {
	Mode   CacheMode
	Policy *CachePolicy
}

func (m CacheMode) Validate() error {
	switch m {
	case "", CacheModeProxyOnly, CacheModeStandard, CacheModeSelective:
		return nil
	default:
		return fmt.Errorf("%w: cache_mode must be proxy_only, standard, or selective", ErrInvalid)
	}
}

// LegacyCacheMode retains the behavior of routes saved before modes existed,
// including routes that already have selective filters.
func LegacyCacheMode(ttl uint, policy *CachePolicy) CacheMode {
	if ttl == 0 {
		return CacheModeProxyOnly
	}
	if policy != nil && !policy.Equal(CachePolicy{}) {
		return CacheModeSelective
	}
	return CacheModeStandard
}
