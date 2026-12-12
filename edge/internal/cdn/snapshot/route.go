package snapshot

import "github.com/AmirAghaee/go-cdn-stack/edge/internal/cdn"

type Route struct {
	ID                 string        `json:"id"`
	Domain             string        `json:"domain"`
	Origin             string        `json:"origin"`
	IsActive           bool          `json:"is_active"`
	CacheTTL           uint          `json:"cache_ttl"`
	CachePolicy        *cachePolicy  `json:"cache_policy,omitempty"`
	CacheMode          cdn.CacheMode `json:"cache_mode,omitempty"`
	CachePolicyVersion string        `json:"cache_policy_version,omitempty"`
}

type cachePolicy struct {
	Path        string   `json:"path,omitempty"`
	ContentType string   `json:"content_type,omitempty"`
	Extensions  []string `json:"extensions,omitempty"`
}

func (r Route) CDN() (cdn.CDN, error) {
	item, err := cdn.New(r.ID, r.Domain, r.Origin, r.IsActive, r.CacheTTL)
	if err != nil {
		return cdn.CDN{}, err
	}
	var policy cdn.CachePolicy
	if r.CachePolicy != nil {
		policy = cdn.CachePolicy(*r.CachePolicy)
	}
	item, err = item.WithCachePolicy(policy, r.CachePolicyVersion)
	if err != nil {
		return cdn.CDN{}, err
	}
	return item.WithCacheMode(r.CacheMode)
}

func FromCDN(item cdn.CDN) Route {
	route := Route{
		ID: item.ID(), Domain: item.Domain(), Origin: item.Origin(),
		IsActive: item.IsActive(), CacheTTL: item.CacheTTL(),
		CacheMode: item.CacheMode(), CachePolicyVersion: item.CachePolicyVersion(),
	}
	policy := item.CachePolicy()
	if policy.Path != "" || policy.ContentType != "" || len(policy.Extensions) != 0 {
		route.CachePolicy = (*cachePolicy)(&policy)
	}
	return route
}
