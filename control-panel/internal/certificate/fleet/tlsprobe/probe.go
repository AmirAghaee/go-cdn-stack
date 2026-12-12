package tlsprobe

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/netip"
)

type Probe struct {
	roots *x509.CertPool
}

func New() (*Probe, error) {
	roots, err := x509.SystemCertPool()
	if err != nil {
		return nil, err
	}
	return &Probe{roots: roots}, nil
}

func (p *Probe) Check(ctx context.Context, hostname string, address netip.Addr, issuedLeaf []byte) error {
	roots := p.roots
	if len(issuedLeaf) != 0 {
		leaf, err := x509.ParseCertificate(issuedLeaf)
		if err != nil {
			return err
		}
		// Trust the certificate already validated at issuance for a private test CA.
		roots = roots.Clone()
		roots.AddCert(leaf)
	}
	dialer := tls.Dialer{
		NetDialer: &net.Dialer{},
		Config: &tls.Config{
			MinVersion: tls.VersionTLS12,
			ServerName: hostname,
			RootCAs:    roots,
		},
	}
	conn, err := dialer.DialContext(ctx, "tcp4", netip.AddrPortFrom(address, 443).String())
	if err != nil {
		return err
	}
	_ = conn.Close()
	return nil
}
