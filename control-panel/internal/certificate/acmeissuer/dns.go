package acmeissuer

import (
	"context"
	"fmt"
	"net"
	"slices"
	"strings"
	"time"
)

type TXTLookup struct{ resolver *net.Resolver }

func NewTXTLookup(address string) TXTLookup {
	dialer := &net.Dialer{Timeout: 3 * time.Second}
	return TXTLookup{resolver: &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return dialer.DialContext(ctx, network, address)
	}}}
}

func (t TXTLookup) WaitTXT(ctx context.Context, host, value string) error {
	name := "_acme-challenge." + strings.TrimSuffix(host, ".") + "."
	for {
		attempt, cancel := context.WithTimeout(ctx, 3*time.Second)
		values, err := t.resolver.LookupTXT(attempt, name)
		cancel()
		if err == nil && slices.Contains(values, value) {
			return nil
		}
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("TXT value not visible at %s: %w", name, ctx.Err())
		case <-timer.C:
		}
	}
}
