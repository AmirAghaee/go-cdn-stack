package httpapi

import (
	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/cdn"
	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/cdn/domain"
)

type cdnRequest struct {
	Origin      string           `json:"origin" binding:"required,url"`
	Domain      string           `json:"domain" binding:"required"`
	IsActive    bool             `json:"is_active"`
	CacheTTL    uint             `json:"cache_ttl"`
	CacheMode   domain.CacheMode `json:"cache_mode,omitempty"`
	CachePolicy *cachePolicyDTO  `json:"cache_policy,omitempty"`
}

func (r cdnRequest) cacheSettings() domain.CacheSettings {
	return domain.CacheSettings{Mode: r.CacheMode, Policy: r.CachePolicy.policy()}
}

type cdnResponse struct {
	CacheMode          domain.CacheMode `json:"cache_mode,omitempty"`
	CachePolicyVersion string           `json:"cache_policy_version,omitempty"`
	ID                 string           `json:"id"`
	Origin             string           `json:"origin"`
	Domain             string           `json:"domain"`
	IsActive           bool             `json:"is_active"`
	CacheTTL           uint             `json:"cache_ttl"`
	CachePolicy        *cachePolicyDTO  `json:"cache_policy,omitempty"`
}

func newCDNResponse(item *cdn.CDN) cdnResponse {
	return cdnResponse{
		ID:                 item.ID,
		Origin:             item.Origin,
		Domain:             item.Domain,
		IsActive:           item.IsActive,
		CacheTTL:           item.CacheTTL,
		CacheMode:          item.CacheMode,
		CachePolicy:        cachePolicyResponse(item.CachePolicy),
		CachePolicyVersion: item.CachePolicyVersion,
	}
}
