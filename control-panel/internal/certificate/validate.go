package certificate

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"time"
)

func VerifyTrustedBundle(bundle []byte, host string, root []byte) (time.Time, error) {
	pair, err := tls.X509KeyPair(bundle, bundle)
	if err != nil {
		return time.Time{}, err
	}
	var roots *x509.CertPool
	if len(root) > 0 {
		roots = x509.NewCertPool()
		if !roots.AppendCertsFromPEM(root) {
			return time.Time{}, fmt.Errorf("invalid issuing roots")
		}
	}
	intermediates := x509.NewCertPool()
	for _, der := range pair.Certificate[1:] {
		cert, err := x509.ParseCertificate(der)
		if err != nil {
			return time.Time{}, err
		}
		intermediates.AddCert(cert)
	}
	if _, err := pair.Leaf.Verify(x509.VerifyOptions{DNSName: host, Roots: roots, Intermediates: intermediates}); err != nil {
		return time.Time{}, err
	}
	return pair.Leaf.NotAfter.UTC(), nil
}

func VerifyBundle(bundle []byte, host string, root []byte) (tls.Certificate, error) {
	pair, err := tls.X509KeyPair(bundle, bundle)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("validate certificate and key: %w", err)
	}
	if len(root) == 0 {
		return pair, pair.Leaf.VerifyHostname(host)
	}
	roots, intermediates := x509.NewCertPool(), x509.NewCertPool()
	if !roots.AppendCertsFromPEM(root) {
		return tls.Certificate{}, fmt.Errorf("certificate trust bundle contains no PEM certificates")
	}
	for _, der := range pair.Certificate[1:] {
		cert, err := x509.ParseCertificate(der)
		if err != nil {
			return tls.Certificate{}, err
		}
		intermediates.AddCert(cert)
	}
	if _, err := pair.Leaf.Verify(x509.VerifyOptions{DNSName: host, Roots: roots, Intermediates: intermediates}); err != nil {
		return tls.Certificate{}, fmt.Errorf("verify certificate chain: %w", err)
	}
	return pair, nil
}
