package httpserver

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AmirAghaee/go-cdn-stack/edge/internal/cache"
	cachehttp "github.com/AmirAghaee/go-cdn-stack/edge/internal/cache/httpapi"
)

func TestPublicTLSRoutesProxyRequests(t *testing.T) {
	certFile, keyFile := writeTestTLSFiles(t)
	volume := t.TempDir()
	writeFixture(t, filepath.Join(volume, "app.cdn.test.pem"), certFile, keyFile)
	_, cfg, err := NewCertificateFleet("http://panel:9001", "test-edge", strings.Repeat("x", 32), volume, certFile, nil)
	if err != nil {
		t.Fatal(err)
	}
	server := NewPublic("", cachehttp.New(schemeService{}), testLimits())
	fixture := httptest.NewUnstartedServer(server.Handler)
	fixture.Config = server
	fixture.TLS = cfg
	fixture.StartTLS()
	t.Cleanup(fixture.Close)

	transport := fixture.Client().Transport.(*http.Transport)
	pemData, err := os.ReadFile(certFile)
	if err != nil {
		t.Fatal(err)
	}
	transport.TLSClientConfig.RootCAs = x509.NewCertPool()
	if !transport.TLSClientConfig.RootCAs.AppendCertsFromPEM(pemData) {
		t.Fatal("could not trust the test certificate")
	}
	transport.TLSClientConfig.ServerName = "app.cdn.test"
	transport.TLSClientConfig.MinVersion = tls.VersionTLS12
	transport.TLSClientConfig.MaxVersion = tls.VersionTLS12
	request, err := http.NewRequest(http.MethodGet, fixture.URL+"/image.jpg", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("X-Forwarded-Proto", "http")
	response, err := fixture.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK || string(body) != "https" || response.TLS.Version != tls.VersionTLS12 {
		t.Fatalf("HTTPS proxy status = %d, scheme = %q, TLS version = %x", response.StatusCode, body, response.TLS.Version)
	}

	legacyTransport := transport.Clone()
	legacyTransport.TLSClientConfig.MinVersion = tls.VersionTLS11
	legacyTransport.TLSClientConfig.MaxVersion = tls.VersionTLS11
	legacyClient := &http.Client{Transport: legacyTransport, Timeout: time.Second}
	defer legacyClient.CloseIdleConnections()
	if response, err := legacyClient.Get(fixture.URL); err == nil {
		_ = response.Body.Close()
		t.Fatal("server accepted TLS 1.1")
	}
}

type schemeService struct{}

func (schemeService) Handle(_ context.Context, request cache.Request) cache.Response {
	return cache.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(request.Scheme))}
}

func writeTestTLSFiles(t *testing.T) (string, string) {
	t.Helper()
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	cert := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(time.Hour),
		DNSNames:     []string{"app.cdn.test"},
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	certDER, err := x509.CreateCertificate(rand.Reader, cert, cert, publicKey, privateKey)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(privateKey)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	certFile := filepath.Join(dir, "test.pem")
	keyFile := filepath.Join(dir, "test.key")
	if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	return certFile, keyFile
}
