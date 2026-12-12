package httpserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

const CertificateChangeSubject = "edge.certificates.changed.v1"

type managedPair struct {
	version     string
	certificate *tls.Certificate
}
type certificateNotice struct {
	Hostname string `json:"hostname"`
	Version  string `json:"version"`
}

type CertificateFleet struct {
	base, node, token, dir string
	bootstrap              string
	publicIP, region       string
	routes                 AppliedRoutes
	client                 *http.Client
	roots                  *x509.CertPool
	current                atomic.Pointer[map[string]managedPair]
	wake                   chan struct{}
}

func NewCertificateFleet(base, node, token, dir, caFile string, client *http.Client) (*CertificateFleet, *tls.Config, error) {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || !validEdgeID(node) || len(token) < 32 || dir == "" {
		return nil, nil, errors.New("certificate delivery requires an HTTP or HTTPS control-panel URL, edge ID, strong edge credential and cache directory")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, nil, err
	}
	if err := os.Chmod(dir, 0700); err != nil {
		return nil, nil, err
	}
	s := &CertificateFleet{base: strings.TrimRight(base, "/") + "/edge/v1/certificates", node: node, token: token, dir: dir, client: client, wake: make(chan struct{}, 1)}
	if caFile != "" {
		data, err := os.ReadFile(caFile)
		if err != nil {
			return nil, nil, err
		}
		s.roots = x509.NewCertPool()
		if !s.roots.AppendCertsFromPEM(data) {
			return nil, nil, errors.New("invalid certificate delivery issuing roots")
		}
	}
	initial := map[string]managedPair{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, err
	}
	for _, entry := range entries {
		host, ok := strings.CutSuffix(entry.Name(), ".pem")
		if !ok || !deliveryHost(host) || !entry.Type().IsRegular() {
			continue
		}
		if data, err := os.ReadFile(filepath.Join(dir, entry.Name())); err == nil {
			if pair, err := s.verify(host, data); err == nil {
				initial[host] = pair
			}
		}
	}
	s.current.Store(&initial)
	config := &tls.Config{MinVersion: tls.VersionTLS12}
	config.GetCertificate = func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
		if pair, ok := (*s.current.Load())[strings.ToLower(hello.ServerName)]; ok {
			return pair.certificate, nil
		}
		return nil, errors.New("no certificate for requested hostname")
	}
	return s, config, nil
}

// ConfigureEnrollment wires the enrollment settings before the sync worker starts.
func (s *CertificateFleet) ConfigureEnrollment(bootstrap, publicIP, region string, routes AppliedRoutes) error {
	if len(bootstrap) < 32 || strings.ContainsAny(bootstrap, " \t\r\n") {
		return errors.New("certificate enrollment requires a bootstrap token of at least 32 characters")
	}
	if publicIP != "" {
		addr, err := netip.ParseAddr(publicIP)
		if err != nil || !addr.Is4() || !addr.IsGlobalUnicast() || addr.IsPrivate() {
			return errors.New("EDGE_PUBLIC_IP must be a public IPv4 address")
		}
	}
	if region != "" && !validEdgeID(region) {
		return errors.New("EDGE_REGION must use at most 63 letters, digits, underscores or hyphens")
	}
	s.bootstrap, s.routes, s.publicIP, s.region = bootstrap, routes, publicIP, region
	return nil
}

func (s *CertificateFleet) ID() string { return s.node }

var errDeliveryUnauthorized = errors.New("certificate service returned HTTP 401")

func (s *CertificateFleet) enroll(ctx context.Context) error {
	data, err := json.Marshal(struct {
		Credential string `json:"credential"`
		PublicIP   string `json:"public_ip,omitempty"`
		Region     string `json:"region,omitempty"`
	}{s.token, s.publicIP, s.region})
	if err != nil {
		return err
	}
	_, err = s.request(ctx, http.MethodPost, "/enroll", "", data)
	if errors.Is(err, errDeliveryUnauthorized) {
		_, err = s.request(ctx, http.MethodPost, "/enroll", s.bootstrap, data)
	}
	return err
}

func validEdgeID(id string) bool {
	if len(id) == 0 || len(id) > 63 {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func deliveryHost(host string) bool {
	if len(host) > 253 || !strings.Contains(host, ".") {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

func validNotice(n certificateNotice) bool {
	_, err := hex.DecodeString(n.Version)
	return len(n.Version) == 64 && err == nil && deliveryHost(n.Hostname)
}

func (s *CertificateFleet) Notice(message string) {
	if len(message) > 1024 {
		return
	}
	var n certificateNotice
	if json.Unmarshal([]byte(message), &n) != nil || !validNotice(n) {
		return
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *CertificateFleet) ObserveReadiness(routes AppliedRoutes, token string) http.HandlerFunc {
	return requireServiceToken(token, func(w http.ResponseWriter, r *http.Request) {
		host := strings.ToLower(strings.TrimSuffix(r.URL.Query().Get("hostname"), "."))
		route, found := routes.FindByDomain(host)
		pair, installed := (*s.current.Load())[host]
		now := time.Now()
		if !found || !route.IsActive() || !installed || now.Before(pair.certificate.Leaf.NotBefore) || !now.Before(pair.certificate.Leaf.NotAfter) {
			http.Error(w, "hostname is not ready", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
	})
}

func (s *CertificateFleet) Run(ctx context.Context, onError func(error)) {
	const normalInterval = 30 * time.Second
	const initialRetry = time.Second
	retry := initialRetry
	for ctx.Err() == nil {
		attempt, cancel := context.WithTimeout(ctx, 25*time.Second)
		err := s.sync(attempt)
		cancel()
		if ctx.Err() != nil {
			return
		}
		delay := normalInterval
		if err != nil {
			onError(err)
			delay = retry + rand.N(retry/4)
			retry = min(retry*2, normalInterval/2)
		} else {
			retry = initialRetry
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
		case <-timer.C:
		case <-s.wake:
		}
		timer.Stop()
	}
}

func (s *CertificateFleet) sync(ctx context.Context) error {
	if s.bootstrap != "" {
		if err := s.enroll(ctx); err != nil {
			return fmt.Errorf("enroll edge: %w", err)
		}
	}
	data, err := s.call(ctx, http.MethodGet, "", nil)
	if err != nil {
		return err
	}
	var items []certificateNotice
	if err := json.Unmarshal(data, &items); err != nil {
		return fmt.Errorf("decode certificate manifest: %w", err)
	}
	var failure error
	for _, n := range items {
		if !validNotice(n) {
			return errors.New("invalid certificate manifest entry")
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		suffix := "/" + n.Hostname + "/" + n.Version
		err := s.install(ctx, n, suffix)
		ack := struct {
			Failure   bool   `json:"failure"`
			RouteHash string `json:"route_hash,omitempty"`
		}{Failure: err != nil}
		if err != nil {
			failure = err
		} else if s.routes != nil {
			pair := (*s.current.Load())[n.Hostname]
			if time.Now().Before(pair.certificate.Leaf.NotAfter) {
				ack.RouteHash = appliedRouteHash(s.routes, n.Hostname)
			}
		}
		data, err := json.Marshal(ack)
		if err != nil {
			return err
		}
		if _, err := s.call(ctx, http.MethodPut, suffix, data); err != nil {
			failure = err
		}
	}
	return failure
}

func (s *CertificateFleet) install(ctx context.Context, n certificateNotice, suffix string) error {
	current := s.current.Load()
	if (*current)[n.Hostname].version == n.Version {
		return nil
	}
	data, err := s.call(ctx, http.MethodGet, suffix, nil)
	if err != nil {
		return err
	}
	pair, err := s.verify(n.Hostname, data)
	if err != nil {
		return err
	}
	if pair.version != n.Version {
		return errors.New("certificate delivery version mismatch")
	}
	if err := s.persist(n.Hostname, data); err != nil {
		return err
	}
	next := make(map[string]managedPair, len(*current)+1)
	for host, previous := range *current {
		next[host] = previous
	}
	next[n.Hostname] = pair
	s.current.Store(&next)
	return nil
}

func (s *CertificateFleet) verify(host string, data []byte) (managedPair, error) {
	pair, err := tls.X509KeyPair(data, data)
	if err != nil {
		return managedPair{}, err
	}
	intermediates := x509.NewCertPool()
	for _, der := range pair.Certificate[1:] {
		cert, err := x509.ParseCertificate(der)
		if err != nil {
			return managedPair{}, err
		}
		intermediates.AddCert(cert)
	}
	if _, err := pair.Leaf.Verify(x509.VerifyOptions{DNSName: host, Roots: s.roots, Intermediates: intermediates}); err != nil {
		return managedPair{}, err
	}
	return managedPair{version: fmt.Sprintf("%x", sha256.Sum256(data)), certificate: &pair}, nil
}

func (s *CertificateFleet) persist(host string, data []byte) error {
	f, err := os.CreateTemp(s.dir, ".certificate-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(data)
	if err := errors.Join(writeErr, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(s.dir, host+".pem"))
}

func (s *CertificateFleet) call(ctx context.Context, method, suffix string, body []byte) ([]byte, error) {
	return s.request(ctx, method, suffix, s.token, body)
}

func (s *CertificateFleet) request(ctx context.Context, method, suffix, credential string, body []byte) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, s.base+suffix, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	if credential != "" {
		req.Header.Set("Authorization", "Bearer "+credential)
	}
	req.Header.Set("X-Edge-ID", s.node)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		return nil, errDeliveryUnauthorized
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("certificate service returned HTTP %d", resp.StatusCode)
	}
	const limit = 1 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if len(data) > limit {
		return nil, errors.New("certificate response exceeds limit")
	}
	return data, nil
}
