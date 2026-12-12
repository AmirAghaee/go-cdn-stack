package cdn

import (
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
)

// CachePolicy narrows the responses eligible under the edge's default rules.
type CachePolicy struct {
	Path        string
	ContentType string
	Extensions  []string
}

var (
	mediaPattern     = regexp.MustCompile(`^[a-z0-9!#$%&'+.^_\x60|~-]+/([a-z0-9!#$%&'+.^_\x60|~-]+|\*)$`)
	extensionPattern = regexp.MustCompile(`^\.[a-z0-9]{1,32}$`)
)

func (p CachePolicy) normalize() (CachePolicy, error) {
	p.Path = strings.TrimSpace(p.Path)
	if p.Path != "" && (!strings.HasPrefix(p.Path, "/") ||
		strings.ContainsAny(strings.TrimSuffix(p.Path, "/*"), "*") ||
		strings.ContainsAny(p.Path, "?#\\ \t\r\n") || len(p.Path) > 1024) {
		return CachePolicy{}, fmt.Errorf("cache path must be an absolute path or end in /*")
	}
	p.ContentType = strings.ToLower(strings.TrimSpace(p.ContentType))
	if p.ContentType != "" && (len(p.ContentType) > 127 || !mediaPattern.MatchString(p.ContentType)) {
		return CachePolicy{}, fmt.Errorf("cache Content-Type must use type/subtype or type/*")
	}
	if len(p.Extensions) > 64 {
		return CachePolicy{}, fmt.Errorf("cache policy supports up to 64 extensions")
	}
	extensions := make([]string, 0, len(p.Extensions))
	for _, extension := range p.Extensions {
		extension = strings.ToLower(strings.TrimSpace(extension))
		if !extensionPattern.MatchString(extension) {
			return CachePolicy{}, fmt.Errorf("cache extensions must start with a dot followed by letters or digits")
		}
		extensions = append(extensions, extension)
	}
	if len(extensions) != 0 {
		slices.Sort(extensions)
		p.Extensions = slices.Compact(extensions)
	} else {
		p.Extensions = nil
	}
	return p, nil
}

func (p CachePolicy) empty() bool {
	return p.Path == "" && p.ContentType == "" && len(p.Extensions) == 0
}

func (c CDN) WithCachePolicy(policy CachePolicy, version string) (CDN, error) {
	normalized, err := policy.normalize()
	if err != nil {
		return CDN{}, err
	}
	if !normalized.empty() && version == "" {
		return CDN{}, fmt.Errorf("selective cache policy is missing a version")
	}
	c.cachePolicy = normalized
	c.cachePolicyVersion = version
	return c, nil
}

func (c CDN) CachePolicy() CachePolicy {
	policy := c.cachePolicy
	policy.Extensions = slices.Clone(policy.Extensions)
	return policy
}

func (c CDN) CachePolicyVersion() string { return c.cachePolicyVersion }

func (c CDN) HasCacheFilters() bool {
	return c.cacheMode != CacheModeStandard && !c.ProxyOnly() && !c.cachePolicy.empty()
}

func (c CDN) MatchesContentType(mediaType string) bool {
	filter := c.cachePolicy.ContentType
	if prefix, wildcard := strings.CutSuffix(filter, "*"); wildcard {
		return strings.HasPrefix(mediaType, prefix)
	}
	return filter == "" || mediaType == filter
}

func (c CDN) MatchesCachePath(uri string) bool {
	filter := c.cachePolicy.Path
	extensions := c.cachePolicy.Extensions
	if !c.HasCacheFilters() || (filter == "" && len(extensions) == 0) {
		return true
	}

	requestURL, err := url.ParseRequestURI(uri)
	if err != nil || !strings.HasPrefix(requestURL.Path, "/") {
		return false
	}
	requestPath := requestURL.Path
	if filter != "" {
		for segment := range strings.SplitSeq(requestPath, "/") {
			if segment == "." || segment == ".." {
				return false
			}
		}
		if prefix, wildcard := strings.CutSuffix(filter, "*"); wildcard {
			if !strings.HasPrefix(requestPath, prefix) {
				return false
			}
		} else if requestPath != filter {
			return false
		}
	}
	return len(extensions) == 0 || slices.Contains(extensions, strings.ToLower(path.Ext(requestPath)))
}
