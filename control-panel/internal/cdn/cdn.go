package cdn

import "github.com/AmirAghaee/go-cdn-stack/control-panel/internal/cdn/domain"

type CDN struct {
	ID                 string
	Origin             string
	Domain             string
	IsActive           bool
	CacheTTL           uint
	CacheMode          domain.CacheMode
	CachePolicy        *domain.CachePolicy
	CachePolicyVersion string
}
