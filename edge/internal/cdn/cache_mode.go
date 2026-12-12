package cdn

import "fmt"

type CacheMode string

const (
	CacheModeProxyOnly CacheMode = "proxy_only"
	CacheModeStandard  CacheMode = "standard"
	CacheModeSelective CacheMode = "selective"
)

func (c CDN) WithCacheMode(mode CacheMode) (CDN, error) {
	switch mode {
	case "":
	case CacheModeProxyOnly, CacheModeStandard, CacheModeSelective:
		if c.cachePolicyVersion == "" {
			return CDN{}, fmt.Errorf("explicit cache mode is missing a policy version")
		}
	default:
		return CDN{}, fmt.Errorf("invalid cache mode %q", mode)
	}
	c.cacheMode = mode
	return c, nil
}

func (c CDN) CacheMode() CacheMode { return c.cacheMode }

func (c CDN) ProxyOnly() bool {
	return c.cacheMode == CacheModeProxyOnly || c.cacheTTL == 0
}
