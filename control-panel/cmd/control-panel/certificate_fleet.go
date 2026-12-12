package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/cdn"
	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/certificate/acmeissuer"
	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/certificate/fleet"
	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/certificate/fleet/mongostore"
	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/certificate/fleet/tlsprobe"
	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/dnszone/application"
	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/platform/config"
	"go.mongodb.org/mongo-driver/mongo"
)

type cdnRoutes interface {
	List(context.Context) ([]*cdn.CDN, error)
}

type fleetRoutes struct {
	routes cdnRoutes
	dns    *application.Service
}

func (r fleetRoutes) Hash(ctx context.Context, hostname string) (string, error) {
	if !r.dns.OwnsHost(hostname) {
		return "", nil
	}
	items, err := r.routes.List(ctx)
	if err != nil {
		return "", err
	}
	var matched *cdn.CDN
	for _, item := range items {
		if strings.EqualFold(strings.TrimSuffix(strings.TrimSpace(item.Domain), "."), hostname) {
			if matched != nil {
				return "", nil
			}
			matched = item
		}
	}
	if matched == nil || !matched.IsActive {
		return "", nil
	}
	tuple := fmt.Sprintf("%q\n%q\n%q\n%t\n%d", matched.ID, hostname, strings.TrimRight(matched.Origin, "/"), matched.IsActive, matched.CacheTTL)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(tuple))), nil
}

type fleetPublisher interface{ Publish(string, string) error }

func configureFleet(ctx context.Context, cfg *config.Config, db *mongo.Database, dns *application.Service, routes cdnRoutes, bus fleetPublisher) (*fleet.Service, error) {
	if !cfg.CertificateManagementEnabled {
		return nil, nil
	}
	if dns == nil {
		return nil, errors.New("certificate fleet requires DNS management")
	}
	token := cfg.EdgeServiceToken
	if len(token) < 32 || strings.ContainsAny(token, " \t\r\n") ||
		len(cfg.JWTSecret) < 32 || token == cfg.JWTSecret {
		return nil, errors.New("certificate management requires distinct JWT_SECRET and EDGE_SERVICE_TOKEN values of at least 32 characters")
	}
	key, err := base64.StdEncoding.Strict().DecodeString(strings.TrimSpace(cfg.CertificateEncryptionKey))
	if err != nil || len(key) != 32 {
		return nil, errors.New("CERTIFICATE_ENCRYPTION_KEY must contain 32 bytes encoded in standard Base64")
	}
	for _, endpoint := range []string{cfg.CertificateDirectory, cfg.CertificateRootURL} {
		if endpoint == "" && cfg.CertificateDirectory != "" {
			continue
		}
		u, err := url.Parse(endpoint)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
			return nil, errors.New("certificate authority endpoints must use HTTPS")
		}
	}
	store, err := mongostore.New(db, key)
	if err != nil {
		return nil, err
	}
	client, err := newACMEHTTPClient(cfg.CertificateTransportCA)
	if err != nil {
		return nil, err
	}
	issuer, err := acmeissuer.New(ctx, cfg.CertificateDirectory, cfg.CertificateRootURL, store, client, dns, acmeissuer.NewTXTLookup(cfg.PowerDNSAddress))
	if err != nil {
		return nil, err
	}
	notify := func(host, version string, edges []string) error {
		data, err := json.Marshal(map[string]string{"hostname": host, "version": version})
		if err != nil {
			return err
		}
		var result error
		for _, id := range edges {
			result = errors.Join(result, bus.Publish(fleet.Subject+"."+id, string(data)))
		}
		return result
	}
	service := fleet.New(store, issuer, fleetRoutes{routes: routes, dns: dns}, store, token, notify)
	probe, err := tlsprobe.New()
	if err != nil {
		return nil, fmt.Errorf("load system roots for public edge checks: %w", err)
	}
	service.SetPublicTLS(probe)
	return service, nil
}

func newACMEHTTPClient(caFile string) (*http.Client, error) {
	var roots *x509.CertPool
	if caFile != "" {
		data, err := os.ReadFile(caFile)
		if err != nil {
			return nil, fmt.Errorf("read ACME transport trust: %w", err)
		}
		roots = x509.NewCertPool()
		if !roots.AppendCertsFromPEM(data) {
			return nil, fmt.Errorf("ACME transport trust contains no PEM certificates")
		}
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	return &http.Client{Transport: transport, Timeout: 12 * time.Second}, nil
}
