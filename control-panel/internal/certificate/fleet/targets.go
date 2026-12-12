package fleet

import (
	"context"
	"encoding/pem"
	"errors"
	"net/netip"
	"slices"
	"sync"
	"time"
)

type Location struct {
	PublicIP string
	Region   string
}

// PublicTLS checks the public TLS endpoint for the requested hostname.
type PublicTLS interface {
	Check(context.Context, string, netip.Addr, []byte) error
}

func (s *Service) SetPublicTLS(probe PublicTLS) { s.probe = probe }

var nonPublicIPv4 = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("240.0.0.0/4"),
}

func publicIPv4(value string) bool {
	addr, err := netip.ParseAddr(value)
	return err == nil && addr.Is4() && addr.IsGlobalUnicast() && !addr.IsPrivate() &&
		!slices.ContainsFunc(nonPublicIPv4, func(prefix netip.Prefix) bool { return prefix.Contains(addr) })
}

func (s *Service) ReadyAddresses(ctx context.Context, hosts []string) (map[string][]string, error) {
	nodes, err := s.registry.Nodes(ctx)
	if err != nil {
		return nil, err
	}
	results := make(map[string][]string)
	now := s.now()
	for _, host := range hosts {
		job, err := s.store.Get(ctx, host)
		if errors.Is(err, ErrMissing) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if job.Version == "" || !now.Before(job.Expiry) {
			continue
		}
		hash, err := s.routes.Hash(ctx, host)
		if err != nil {
			return nil, err
		}
		if hash == "" {
			continue
		}
		candidates := make(map[string]bool)
		for _, node := range nodes {
			ack := job.Applied[node.ID]
			if node.Online(now) && now.Before(ack.ReportedAt.Add(ReportTTL)) &&
				ack.Version != "" && !ack.Failure && ack.RouteHash == hash && publicIPv4(node.PublicIP) {
				candidates[node.PublicIP] = true
			}
		}
		if ready := s.reachable(ctx, host, job.Bundle, candidates); len(ready) > 0 {
			results[host] = ready
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	return results, nil
}

func (s *Service) reachable(ctx context.Context, host string, bundle []byte, candidates map[string]bool) []string {
	if s.probe == nil || len(candidates) == 0 {
		return nil
	}
	var issuedLeaf []byte
	if block, _ := pem.Decode(bundle); block != nil && block.Type == "CERTIFICATE" {
		issuedLeaf = block.Bytes
	}
	var ready []string
	var lock sync.Mutex
	var workers sync.WaitGroup
	queue := make(chan string, len(candidates))
	for ip := range candidates {
		queue <- ip
	}
	close(queue)
	for range min(len(candidates), 8) {
		workers.Go(func() {
			for ip := range queue {
				if ctx.Err() != nil {
					return
				}
				probe, cancel := context.WithTimeout(ctx, 2*time.Second)
				err := s.probe.Check(probe, host, netip.MustParseAddr(ip), issuedLeaf)
				cancel()
				if err == nil {
					lock.Lock()
					ready = append(ready, ip)
					lock.Unlock()
				}
			}
		})
	}
	workers.Wait()
	slices.Sort(ready)
	return ready
}
