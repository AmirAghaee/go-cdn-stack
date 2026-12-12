package domain

import (
	"fmt"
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

func (p CachePolicy) Normalize() (CachePolicy, error) {
	p.Path = strings.TrimSpace(p.Path)
	if p.Path != "" && (!strings.HasPrefix(p.Path, "/") ||
		strings.ContainsAny(strings.TrimSuffix(p.Path, "/*"), "*") ||
		strings.ContainsAny(p.Path, "?#\\ \t\r\n") || len(p.Path) > 1024) {
		return CachePolicy{}, fmt.Errorf("%w: cache path must be an absolute path or end in /*", ErrInvalid)
	}
	p.ContentType = strings.ToLower(strings.TrimSpace(p.ContentType))
	if p.ContentType != "" && (len(p.ContentType) > 127 || !mediaPattern.MatchString(p.ContentType)) {
		return CachePolicy{}, fmt.Errorf("%w: cache Content-Type must use type/subtype or type/*", ErrInvalid)
	}
	if len(p.Extensions) > 64 {
		return CachePolicy{}, fmt.Errorf("%w: cache policy supports up to 64 extensions", ErrInvalid)
	}
	extensions := make([]string, 0, len(p.Extensions))
	for _, extension := range p.Extensions {
		extension = strings.ToLower(strings.TrimSpace(extension))
		if !extensionPattern.MatchString(extension) {
			return CachePolicy{}, fmt.Errorf("%w: cache extensions must start with a dot followed by letters or digits", ErrInvalid)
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

func (p CachePolicy) Equal(other CachePolicy) bool {
	return p.Path == other.Path && p.ContentType == other.ContentType && slices.Equal(p.Extensions, other.Extensions)
}
