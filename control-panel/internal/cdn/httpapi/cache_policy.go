package httpapi

import "github.com/AmirAghaee/go-cdn-stack/control-panel/internal/cdn/domain"

type cachePolicyDTO struct {
	Path        string   `json:"path,omitempty"`
	ContentType string   `json:"content_type,omitempty"`
	Extensions  []string `json:"extensions,omitempty"`
}

func (dto *cachePolicyDTO) policy() *domain.CachePolicy {
	if dto == nil {
		return nil
	}
	return &domain.CachePolicy{Path: dto.Path, ContentType: dto.ContentType, Extensions: dto.Extensions}
}

func cachePolicyResponse(policy *domain.CachePolicy) *cachePolicyDTO {
	if policy == nil {
		return nil
	}
	return &cachePolicyDTO{Path: policy.Path, ContentType: policy.ContentType, Extensions: policy.Extensions}
}
