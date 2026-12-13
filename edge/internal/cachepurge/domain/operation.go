package domain

import (
	"encoding/hex"
	"net/url"
	"regexp"
	"strings"
)

const Subject = "edge.cache.purge.v1"

var hostnamePattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)*$`)

type Operation struct {
	ID, Hostname, URI string
}

func (op Operation) Valid() bool {
	if _, err := hex.DecodeString(op.ID); len(op.ID) != 32 || err != nil {
		return false
	}
	if len(op.Hostname) > 253 || !hostnamePattern.MatchString(op.Hostname) {
		return false
	}
	if op.URI == "" {
		return true
	}
	u, err := url.ParseRequestURI(op.URI)
	return err == nil && len(op.URI) <= 8192 && strings.HasPrefix(op.URI, "/") && !strings.Contains(op.URI, "#") && u.RequestURI() == op.URI
}
