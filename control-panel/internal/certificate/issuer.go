package certificate

import (
	"context"
	"time"
)

type Material struct {
	Bundle []byte
	Root   []byte
	Expiry time.Time
}

type Issuer interface {
	Cleanup(context.Context) error
	Issue(context.Context, string) (Material, error)
}

// ACMEChallenge is the DNS change to undo if issuance stops before cleanup.
type ACMEChallenge struct {
	Hostname string
	Value    string
}
